package main

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Only accept NEW devices on the pairing page. Its invitation pin is advertised
// over NSD/QR. Approval on the TV also binds the displayed number to this
// specific TLS session, since multicast discovery is not trusted.
type lanDevice struct {
	lan     atomic.Pointer[lanSession]
	store   lanStore
	account func() *client
}

// Device authorization is independent of the current media account. No media
// client, proxy transport or server connection owns the lifetime of the link.
var localDevice = lanDevice{account: current.Load, store: lanStore{crypt: localCrypt}}

type lanMessage struct {
	tvEvent
	Login *lanLogin `json:",omitempty"`
	Scope string    `json:",omitempty"`
	Title string    `json:",omitempty"`
}

type lanSession struct {
	tools           lanTools
	store           *lanStore
	auto            bool
	identity        tls.Certificate
	peer            lanPeer
	addr            string
	port            uint16
	account         func() *client
	id              string
	tv              bool
	ctx             context.Context
	cancel          context.CancelFunc
	events          chan timedTVEvent
	pending, active chan struct{}
	code            string
	conn            *tls.Conn
	write           sync.Mutex
	pairTimeout     *time.Timer
}
type lanInfo struct {
	ID, Address, Pin, Code, Name string
	Remembered                   bool
	Active                       bool
}

var errLAN = errors.New("局域网遥控已结束，请重新配对")

func (c *lanDevice) lanCommand(q command) (any, error) {
	switch q.Kind {
	case "devices", "forget", "select":
		return c.devices(q)
	case "listen", "dial", "host", "resume":
		return c.openLAN(q)
	}
	s := c.lan.Load()
	if s == nil || s.id != q.ID || s.ctx.Err() != nil {
		return nil, errLAN
	}
	switch q.Kind {
	case "leave":
		s.cancel()
		return true, nil
	case "status":
		ch := s.active
		if s.tv && !s.auto {
			ch = s.pending
		}
		select {
		case <-s.ctx.Done():
			return nil, errLAN
		case <-ch:
			if s.tv && !s.auto {
				return lanInfo{Code: s.code, Name: s.peer.name(), Remembered: len(s.peer.Cert) > 0}, nil
			}
			return s.info(), nil
		case <-time.After(time.Second):
			return lanInfo{}, nil
		}
	case "tools", "input-open", "input-close", "input-send", "input-cancel", "login-info", "login-offer", "login-decline", "login-accept":
		return s.toolCommand(q)
	case "watch":
		select {
		case <-s.ctx.Done():
			return nil, errLAN
		case <-time.After(15 * time.Second):
			return true, nil
		}
	case "accept":
		if s.tv && !s.auto {
			select {
			case <-s.pending:
				if q.Text != s.code || !s.pairTimeout.Stop() {
					return nil, errLAN
				}
				var cert string
				if len(s.peer.Cert) > 0 {
					if err := s.store.savePeer(s.peer, s.port, false); err != nil {
						s.cancel()
						return nil, err
					}
					cert = base64.RawStdEncoding.EncodeToString(s.identity.Certificate[0])
				}
				_ = s.conn.SetReadDeadline(time.Now().Add(45 * time.Second))
				close(s.active)
				if !s.send(tvEvent{Action: "ready", Value: cert}) {
					return nil, errLAN
				}
				return s.info(), nil
			default:
			}
		}
	case "send":
		select {
		case <-s.active:
			// Do not queue presses on the phone while the TV owns the decision.
			if !s.tv && s.tools.confirming() {
				return true, nil
			}
			ev := tvEvent{q.Event, q.Text, q.Position}
			if !s.tv && validLANEvent(ev) && ev.Action == "play" {
				user := c.account()
				if user == nil || user.loginID != q.LoginID {
					return nil, errTVClosed
				}
				scope := mediaScope(s.conn, user)
				if scope == "" {
					return nil, errLAN
				}
				if s.writeFrame(lanMessage{tvEvent: ev, Scope: scope, Title: shortTitle(q.Title)}) {
					return true, nil
				}
			} else if !s.tv && validLANEvent(ev) && s.send(ev) {
				return true, nil
			}
		default:
		}
	case "receive":
		if s.tv {
			v, err := receiveTV(s.ctx, s.events)
			if err != nil {
				return nil, err
			}
			ev := v.(tvEvent)
			if ev.Action != "play" {
				return ev, nil
			}
			var m lanMessage
			if json.Unmarshal([]byte(ev.Value), &m) != nil {
				return nil, errLAN
			}
			user := s.account()
			if user == nil || m.Scope == "" || m.Scope != mediaScope(s.conn, user) {
				if m.Title != "" {
					return tvEvent{Action: "search", Value: m.Title}, nil
				}
				return tvEvent{}, nil
			}
			return struct {
				tvEvent
				LoginID int64
			}{m.tvEvent, user.loginID}, nil
		}
	}
	return nil, errLAN
}

func lanIP(addr netip.Addr) bool { return addr.Is4() && addr.IsPrivate() }
func lanPin(der []byte) string {
	sum := sha256.Sum256(der)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func lanCertificate(ip netip.Addr) (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(3 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPAddresses: []net.IP{ip.AsSlice()}}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}
func (c *lanDevice) openLAN(q command) (lanInfo, error) {
	auto := q.Kind == "host" || q.Kind == "resume"
	var identity tls.Certificate
	var stored lanTrustData
	if q.Save || auto {
		var err error
		identity, stored, err = c.store.identity(q.Title)
		if err != nil {
			return lanInfo{}, err
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &lanSession{store: &c.store, auto: auto, identity: identity, addr: q.Server, account: c.account, id: rand.Text(), tv: q.Kind == "listen" || q.Kind == "host", ctx: ctx, cancel: cancel, events: make(chan timedTVEvent, 4), pending: make(chan struct{}), active: make(chan struct{})}
	if auto {
		old := c.lan.Load()
		if (old != nil && old.ctx.Err() == nil) || !c.lan.CompareAndSwap(old, s) {
			cancel()
			return lanInfo{}, errLAN
		}
	} else {
		s.pairTimeout = time.AfterFunc(120*time.Second, cancel)
		if old := c.lan.Swap(s); old != nil {
			old.cancel()
		}
	}
	context.AfterFunc(ctx, func() {
		if s.pairTimeout != nil {
			s.pairTimeout.Stop()
		}
		c.lan.CompareAndSwap(s, nil)
	})
	ready := false
	defer func() {
		if !ready {
			cancel()
		}
	}()
	info := lanInfo{ID: s.id}
	if s.tv {
		ip, err := netip.ParseAddr(q.Server)
		if err != nil || !lanIP(ip) {
			return lanInfo{}, errors.New("请连接 Wi-Fi 或有线局域网")
		}
		var cfg *tls.Config
		if auto {
			cfg, err = trustedConfig(identity, stored.Peers, true)
		} else {
			var cert tls.Certificate
			cert, err = lanCertificate(ip)
			cfg = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13}
			if q.Save {
				cfg.ClientAuth = tls.RequestClientCert
			}
		}
		if err != nil {
			return lanInfo{}, errLAN
		}
		port := stored.Port
		if port < 1024 {
			port = 0
		}
		l, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(netip.AddrPortFrom(ip, port)))
		if err != nil && port != 0 {
			l, err = net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(netip.AddrPortFrom(ip, 0)))
		}
		if err != nil {
			return lanInfo{}, errors.New("无法开启局域网配对，请检查网络权限")
		}
		context.AfterFunc(ctx, func() { l.Close() })
		info.Address = l.Addr().String()
		s.port = l.Addr().(*net.TCPAddr).AddrPort().Port()
		info.Pin = lanPin(cfg.Certificates[0].Certificate[0])
		if auto && s.port != stored.Port {
			_, err = c.store.update(func(d *lanTrustData) error { d.Port = s.port; return nil })
			if err != nil {
				return lanInfo{}, err
			}
		}
		ready = true
		go s.accept(l, cfg)
		return info, nil
	}
	address, err := netip.ParseAddrPort(q.Server)
	if err != nil || !lanIP(address.Addr()) || address.Port() < 1024 || len(q.Via) != 43 {
		return lanInfo{}, errors.New("请扫描本地电视上的配对码")
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS13,
		// The TV creates a fresh self-signed leaf for each invitation. Require
		// the exact pinned DER certificate instead of public PKI trust.
		InsecureSkipVerify: true, VerifyConnection: func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) != 1 || lanPin(state.PeerCertificates[0].Raw) != q.Via || state.PeerCertificates[0].VerifyHostname(address.Addr().String()) != nil {
				return errLAN
			}
			return nil
		}}
	if auto {
		cfg, err = s.resumeClient(q, stored)
		if err != nil {
			return lanInfo{}, err
		}
	} else if q.Save {
		cfg.Certificates = []tls.Certificate{identity}
	}
	network := &net.Dialer{Timeout: 4 * time.Second}
	if auto {
		network.Timeout = 1800 * time.Millisecond
	}
	if q.Source != "" {
		local, e := netip.ParseAddr(q.Source)
		if e != nil || !lanIP(local) {
			return lanInfo{}, errLAN
		}
		network.LocalAddr = net.TCPAddrFromAddrPort(netip.AddrPortFrom(local, 0))
	}
	dialer := &tls.Dialer{Config: cfg, NetDialer: network}
	raw, err := dialer.DialContext(ctx, "tcp4", address.String())
	if err != nil {
		return lanInfo{}, errors.New("无法连接电视，请确认两端在同一局域网并刷新配对码")
	}
	conn := raw.(*tls.Conn)
	context.AfterFunc(ctx, func() { conn.NetConn().Close() })
	scan := lanFrames(conn)
	if auto {
		s.conn = conn
		_ = conn.SetReadDeadline(time.Now().Add(4 * time.Second))
		ready = true
		go s.read(scan)
		return info, nil
	}
	code, proof, err := lanBinding(conn)
	if err != nil {
		return lanInfo{}, errLAN
	}
	_ = conn.SetDeadline(time.Now().Add(4 * time.Second))
	if _, err := fmt.Fprintln(conn, proof); err != nil || !scan.Scan() {
		return lanInfo{}, errLAN
	}
	if scan.Text() != "pending" {
		return lanInfo{}, errors.New("请将手机和电视都升级到支持独立直连的版本")
	}
	_ = conn.SetDeadline(time.Time{})
	s.conn = conn
	info.Code = code
	ready = true
	go s.read(scan)
	return info, nil
}

func lanBinding(conn *tls.Conn) (string, string, error) {
	st := conn.ConnectionState()
	code, err := st.ExportKeyingMaterial("EXPORTER-LoserPlayer-pair", nil, 8)
	if err != nil {
		return "", "", err
	}
	proof, err := st.ExportKeyingMaterial("EXPORTER-LoserPlayer-device-v2", nil, 32)
	return fmt.Sprintf("%06d", binary.BigEndian.Uint64(code)%1000000), base64.RawURLEncoding.EncodeToString(proof), err
}

// An item ID is meaningful only in its own library. Bind direct playback
// to the current account without transmitting credentials or an address.
func mediaScope(conn *tls.Conn, c *client) string {
	if c == nil || c.root == nil || c.user == "" || c.loginID == 0 {
		return ""
	}
	st := conn.ConnectionState()
	scope, err := st.ExportKeyingMaterial("EXPORTER-LoserPlayer-scope", []byte(serverKey(c.root)+"\x00"+c.user), 32)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(scope)
}
func shortTitle(s string) string {
	r := []rune(strings.TrimSpace(s))
	return string(r[:min(120, len(r))])
}
func lanFrames(conn *tls.Conn) *bufio.Scanner {
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 4096), 256<<10)
	return sc
}
func (s *lanSession) info() lanInfo {
	i := lanInfo{ID: s.id, Active: true, Remembered: len(s.peer.Cert) > 0}
	if i.Remembered {
		i.Name = s.peer.name()
		i.Pin = s.peer.pin()
	}
	return i
}

func (s *lanSession) accept(l *net.TCPListener, cfg *tls.Config) {
	defer l.Close()
	for {
		raw, err := l.AcceptTCP()
		if err != nil {
			s.cancel()
			return
		}
		if !lanIP(raw.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap()) {
			raw.Close()
			continue
		}
		conn := tls.Server(raw, cfg)
		_ = conn.SetDeadline(time.Now().Add(4 * time.Second))
		if conn.HandshakeContext(s.ctx) != nil {
			raw.Close()
			continue
		}
		scan := lanFrames(conn)
		var peer lanPeer
		if certs := conn.ConnectionState().PeerCertificates; len(certs) == 1 && len(s.identity.Certificate) > 0 {
			peer.Cert = certs[0].Raw
		}
		if s.auto {
			d, e := s.store.update(nil)
			if e != nil || d.find(peer.pin()) == nil {
				raw.Close()
				continue
			}
			s.conn = conn
			s.peer = peer
			context.AfterFunc(s.ctx, func() { raw.Close() })
			_ = conn.SetDeadline(time.Time{})
			if !s.send(tvEvent{Action: "ready"}) {
				return
			}
			close(s.active)
			go s.read(scan)
			return
		}
		if !scan.Scan() {
			raw.Close()
			continue
		}
		code, proof, err := lanBinding(conn)
		if err != nil || scan.Text() != proof {
			fmt.Fprintln(conn, "mismatch")
			raw.Close()
			continue
		}
		if _, err := fmt.Fprintln(conn, "pending"); err != nil {
			raw.Close()
			continue
		}
		_ = conn.SetDeadline(time.Time{})
		s.conn = conn
		s.peer = peer
		s.code = code
		context.AfterFunc(s.ctx, func() { raw.Close() })
		close(s.pending)
		go s.read(scan)
		return
	}
}
func (s *lanSession) send(ev tvEvent) bool {
	return s.writeFrame(lanMessage{tvEvent: ev})
}
func (s *lanSession) writeFrame(ev lanMessage) bool {
	s.write.Lock()
	defer s.write.Unlock()
	if s.ctx.Err() != nil {
		return false
	}
	_ = s.conn.SetWriteDeadline(time.Now().Add(900 * time.Millisecond))
	if json.NewEncoder(s.conn).Encode(ev) != nil {
		s.cancel()
		return false
	}
	return true
}
func (s *lanSession) read(scan *bufio.Scanner) {
	defer s.cancel()
	if !s.tv {
		if !scan.Scan() {
			return
		}
		var msg tvEvent
		if json.Unmarshal(scan.Bytes(), &msg) != nil || msg.Action != "ready" {
			return
		}
		if !s.auto {
			if !s.pairTimeout.Stop() {
				return
			}
			if msg.Value != "" && len(s.identity.Certificate) > 0 {
				der, err := base64.RawStdEncoding.DecodeString(msg.Value)
				if err != nil {
					return
				}
				s.peer = lanPeer{Cert: der, Address: s.addr}
				if s.store.savePeer(s.peer, 0, false) != nil {
					return
				}
			}
		} else if s.peer.Address != s.addr {
			s.peer.Address = s.addr
			if s.store.savePeer(s.peer, 0, true) != nil {
				return
			}
		}
		close(s.active)
		go func() {
			s.send(tvEvent{Action: "ping", Position: 1})
			ticker := time.NewTicker(15 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-s.ctx.Done():
					return
				case <-ticker.C:
					if !s.send(tvEvent{Action: "ping"}) {
						return
					}
				}
			}
		}()
	}
	for {
		select {
		case <-s.active:
			_ = s.conn.SetReadDeadline(time.Now().Add(45 * time.Second))
		default:
		}
		if !scan.Scan() {
			return
		}
		var packet lanMessage
		if json.Unmarshal(scan.Bytes(), &packet) != nil {
			return
		}
		ev := packet.tvEvent
		select {
		case <-s.active:
		default:
			return
		}
		if s.tv && ev.Action == "ping" || !s.tv && ev.Action == "pong" {
			// An old peer ignores Position and replies with a plain pong.
			// Write the acknowledgement before advertising tools to the TV UI.
			if s.tv && !s.send(tvEvent{Action: "pong", Position: ev.Position}) {
				return
			}
			if ev.Position == 1 && len(s.peer.Cert) > 0 {
				s.tools.enable()
			}
			continue
		}
		if s.handleTool(packet) {
			continue
		}
		if !s.tv || !validLANEvent(ev) {
			return
		}
		if s.tools.confirming() {
			continue
		}
		if ev.Action == "play" {
			// Validate against the active TV library at dequeue time.
			packet.Title = shortTitle(packet.Title)
			raw, _ := json.Marshal(packet)
			ev.Value = string(raw)
		}
		select {
		case s.events <- timedTVEvent{ev, time.Now()}:
		default:
		}
	}
}
func validLANEvent(ev tvEvent) bool {
	switch ev.Action {
	case "play":
		return len(ev.Value) > 0 && len(ev.Value) <= 128 && strings.Trim(ev.Value, "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ-_") == "" && ev.Position >= 0
	case "search":
		return len(ev.Value) <= 512 && strings.TrimSpace(ev.Value) != ""
	case "seek":
		return ev.Position >= -3600000 && ev.Position <= 3600000
	case "back", "left", "right", "up", "down", "enter", "stop", "toggle", "pause", "resume":
		return true
	}
	return false
}
