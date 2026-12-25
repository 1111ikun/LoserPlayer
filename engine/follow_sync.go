package main

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// One service per active account. Its credentials, listeners, approval and
// lifetime are separate from the remote-control service and its permissions.
type followShare struct {
	c            *client
	ctx          context.Context
	stop         context.CancelFunc
	mu           sync.Mutex
	store        lanStore
	trust        lanTrustData
	identity     tls.Certificate
	name, source string
	listener     *net.TCPListener
	udp          *net.UDPConn
	port         uint16
	invite       time.Time
	pending      *followApproval
	nearby       map[string]followNeighbor
	links        map[string]*followLink
	dialing      map[string]time.Time
	slots        chan struct{}
	kick         chan struct{}
	changed      chan struct{}
	revision     int64
	notice       string
}
type followApproval struct {
	code, name string
	approved   bool
	answer     chan bool
	cancel     chan struct{}
}
type followLink struct {
	conn     *tls.Conn
	outgoing bool
	send     chan struct{}
}
type followNeighbor struct {
	knownPeer
	until time.Time
}
type followPeer struct {
	knownPeer
	Online bool
}
type shareView struct {
	Name, Address, Notice, Code, Request string
	Items                                []followPeer
	Nearby                               []knownPeer
	Revision                             int64
	Inviting, Paused, Approved           bool
	Seconds                              int
}

func sharePath(c *client) string {
	return filepath.Join(filepath.Dir(followPath(c)), "follow-devices-"+ownerID(c)+".dat")
}

func newFollowShare(c *client, title string) *followShare {
	ctx, cancel := context.WithCancel(c.ctx)
	if title == "" {
		title, _ = os.Hostname()
	}
	return &followShare{c: c, ctx: ctx, stop: cancel, store: lanStore{crypt: localCrypt, path: sharePath(c)}, name: deviceName(title), kick: make(chan struct{}, 1), changed: make(chan struct{}), slots: make(chan struct{}, 12), links: map[string]*followLink{}, nearby: map[string]followNeighbor{}, dialing: map[string]time.Time{}}
}
func (c *client) stopSharing() {
	if s := c.sharing.Swap(nil); s != nil {
		s.stop()
		s.mu.Lock()
		s.shutdown()
		s.mu.Unlock()
	}
}
func (c *client) shareCommand(q command) (any, error) {
	s := c.sharing.Load()
	if s == nil {
		fresh := newFollowShare(c, q.Title)
		d, err := fresh.store.update(nil)
		if err != nil {
			fresh.stop()
			return nil, err
		}
		fresh.trust = d
		if q.Kind == "network" {
			fresh.source = q.Source
		}
		if c.sharing.CompareAndSwap(nil, fresh) {
			s = fresh
			go s.run()
		} else {
			fresh.stop()
			s = c.sharing.Load()
			if s == nil {
				return nil, errLAN
			}
		}
	}
	return s.command(q)
}

func (s *followShare) wake() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

func (s *followShare) command(q command) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return nil, errLAN
	}
	if q.Kind == "watch" {
		if q.Job == s.revision {
			changed := s.changed
			s.mu.Unlock()
			select {
			case <-changed:
			case <-s.ctx.Done():
			case <-time.After(25 * time.Second):
			}
			s.mu.Lock()
		}
		return map[string]int64{"Revision": s.revision}, nil
	}
	if q.Kind == "network" && s.source != q.Source {
		s.source = q.Source
		s.shutdown()
		s.dialing = map[string]time.Time{}
	}
	switch q.Kind {
	case "open":
		s.notice = ""
		if s.trust.Paused {
			return nil, errors.New("请先恢复同步")
		}
		s.invite = time.Now().Add(2 * time.Minute)
	case "close":
		s.invite = time.Time{}
		s.reject()
	case "connect":
		if time.Now().After(s.invite) || s.pending != nil || s.listener == nil {
			return nil, errors.New("请先开启两端的添加设备")
		}
		addr := strings.TrimSpace(q.Server)
		if !validShareAddr(addr) {
			return nil, errors.New("请输入对方页面显示的局域网 IP 和端口")
		}
		if q.Via != "" {
			n, ok := s.nearby[q.Via]
			if !ok || n.Address != addr || time.Now().After(n.until) {
				return nil, errors.New("设备已离线，请重新搜索")
			}
		}
		s.notice = "正在连接…"
		go s.dial(addr, q.Via, true)
	case "approve":
		a := s.pending
		if a == nil || a.code != q.Text || a.approved {
			return nil, errors.New("本次确认已失效")
		}
		a.approved = true
		a.answer <- true
	case "reject":
		s.reject()
	case "forget", "pause":
		d, e := s.store.update(func(d *lanTrustData) error {
			if q.Kind == "pause" {
				d.Paused = q.Save
				return nil
			}
			for i, p := range d.Peers {
				if p.pin() == q.Via {
					d.Peers = append(d.Peers[:i], d.Peers[i+1:]...)
					return nil
				}
			}
			return errors.New("此设备已移除")
		})
		if e != nil {
			return nil, e
		}
		s.trust = d
		s.invite = time.Time{}
		s.reject()
		s.notice = ""
		if link := s.links[q.Via]; link != nil {
			link.conn.NetConn().Close()
		}
		s.dialing = map[string]time.Time{}
	case "status", "network":
	default:
		return nil, errors.New("未知的同步操作")
	}
	if q.Kind != "status" {
		if err := s.ensure(); err != nil {
			s.notice = err.Error()
		}
		s.wake()
	}
	v := shareView{Name: s.name, Notice: s.notice, Revision: s.revision, Paused: s.trust.Paused, Inviting: time.Now().Before(s.invite), Seconds: max(0, int(time.Until(s.invite).Seconds())+1)}
	if s.listener != nil {
		v.Address = shareAddress(s.source, s.port)
		if v.Address == "" && v.Inviting {
			v.Address = "等待局域网连接"
		}
	}
	for _, p := range s.trust.view().Items {
		v.Items = append(v.Items, followPeer{p, s.links[p.Pin] != nil})
	}
	if v.Inviting {
		for _, n := range s.nearby {
			if time.Now().Before(n.until) && s.links[n.Pin] == nil {
				v.Nearby = append(v.Nearby, n.knownPeer)
			}
		}
	}
	if a := s.pending; a != nil {
		v.Code, v.Request, v.Approved = a.code, a.name, a.approved
	}
	return v, nil
}

func validShareAddr(addr string) bool {
	p, e := netip.ParseAddrPort(addr)
	return e == nil && p.Port() >= 1024 && lanIP(p.Addr())
}
func shareAddress(src string, port uint16) string {
	if a, err := netip.ParseAddr(src); err == nil && lanIP(a) {
		return netip.AddrPortFrom(a, port).String()
	}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if p, err := netip.ParsePrefix(a.String()); err == nil && lanIP(p.Addr()) {
			return netip.AddrPortFrom(p.Addr(), port).String()
		}
	}
	return ""
}
func (s *followShare) reject() {
	if a := s.pending; a != nil {
		close(a.cancel)
		s.pending = nil
	}
}
func (s *followShare) shutdown() {
	s.reject()
	if s.listener != nil {
		s.listener.Close()
		s.listener = nil
	}
	if s.udp != nil {
		s.udp.Close()
		s.udp = nil
	}
	for _, link := range s.links {
		link.conn.NetConn().Close()
	}
	clear(s.links)
	clear(s.nearby)
}
func (s *followShare) ensure() error {
	if s.ctx.Err() != nil || s.trust.Paused || s.source == "offline" || len(s.trust.Peers) == 0 && time.Now().After(s.invite) {
		s.shutdown()
		return nil
	}
	if s.listener != nil {
		return nil
	}
	id, d, e := s.store.identity(s.name)
	if e != nil {
		return e
	}
	addr := &net.TCPAddr{Port: int(d.Port)}
	if s.source != "" {
		ip, err := netip.ParseAddr(s.source)
		if err != nil || !lanIP(ip) {
			return errors.New("请连接局域网")
		}
		addr.IP = ip.AsSlice()
	}
	l, e := net.ListenTCP("tcp4", addr)
	if e != nil && addr.Port != 0 {
		addr.Port = 0
		l, e = net.ListenTCP("tcp4", addr)
	}
	if e != nil {
		return errors.New("无法开启同步，请检查局域网权限")
	}
	s.listener = l
	s.identity, s.trust = id, d
	s.port = l.Addr().(*net.TCPAddr).AddrPort().Port()
	s.udp, _ = net.ListenMulticastUDP("udp4", nil, followGroup)
	if s.udp != nil {
		go s.discover(s.udp)
	}
	go s.accept(l)
	return nil
}
func (s *followShare) run() {
	defer func() { s.mu.Lock(); s.shutdown(); s.mu.Unlock() }()
	for {
		s.mu.Lock()
		err := s.ensure()
		if err != nil {
			s.notice = err.Error()
		}
		waiting := time.Now().Before(s.invite)
		if !waiting {
			s.reject()
		}
		var next <-chan time.Time
		if s.listener != nil {
			if waiting {
				next = time.After(3 * time.Second)
			} else {
				next = time.After(40 * time.Second)
			}
			s.announce(waiting)
			for _, p := range s.trust.Peers {
				s.reconnect(p.pin(), p.Address)
			}
		} else if err != nil {
			next = time.After(30 * time.Second)
		}
		s.mu.Unlock()
		select {
		case <-s.ctx.Done():
			return
		case <-next:
		case <-s.kick:
			// Coalesce a batch of progress updates before waking linked devices.
			select {
			case <-time.After(350 * time.Millisecond):
			case <-s.ctx.Done():
				return
			}
			s.mu.Lock()
			for _, link := range s.links {
				select {
				case link.send <- struct{}{}:
				default:
				}
			}
			s.mu.Unlock()
		}
	}
}
