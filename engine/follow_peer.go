package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"
)

var followGroup = &net.UDPAddr{IP: net.IPv4(239, 255, 78, 49), Port: 49819}

const shareALPN = "loser-follow/1"
const pairALPN = "loser-follow-pair/1"

type presence struct {
	Follow, Name string
	Port         uint16
}

// Beacons are hints only. Account, title and progress data never go over UDP.
func (s *followShare) announce(inviting bool) {
	if !inviting && len(s.links) == len(s.trust.Peers) {
		return
	}
	hello := presence{Follow: lanPin(s.trust.Cert), Port: s.port}
	if inviting {
		hello.Name = s.name
	}
	raw, _ := json.Marshal(hello)
	var local *net.UDPAddr
	if s.source != "" {
		local = &net.UDPAddr{IP: net.ParseIP(s.source)}
	}
	udp, e := net.DialUDP("udp4", local, followGroup)
	if e == nil {
		_ = udp.SetWriteDeadline(time.Now().Add(300 * time.Millisecond))
		_, _ = udp.Write(raw)
		udp.Close()
	}
}
func (s *followShare) discover(udp *net.UDPConn) {
	var buf [512]byte
	for {
		n, addr, e := udp.ReadFromUDPAddrPort(buf[:])
		if e != nil {
			return
		}
		var h presence
		if !lanIP(addr.Addr().Unmap()) || json.Unmarshal(buf[:n], &h) != nil || len(h.Follow) != 43 || h.Port < 1024 {
			continue
		}
		if _, e := base64.RawURLEncoding.DecodeString(h.Follow); e != nil {
			continue
		}
		address := netip.AddrPortFrom(addr.Addr().Unmap(), h.Port).String()
		s.mu.Lock()
		if udp == s.udp && h.Follow != lanPin(s.trust.Cert) {
			if h.Name != "" && time.Now().Before(s.invite) {
				for id, v := range s.nearby {
					if time.Now().After(v.until) {
						delete(s.nearby, id)
					}
				}
				if len(s.nearby) < 32 {
					s.nearby[h.Follow] = followNeighbor{knownPeer{h.Follow, deviceName(h.Name), address}, time.Now().Add(10 * time.Second)}
				}
			}
			if s.trust.find(h.Follow) != nil {
				s.reconnect(h.Follow, address)
			}
		}
		s.mu.Unlock()
	}
}
func (s *followShare) reconnect(pin, addr string) {
	if s.links[pin] != nil || !validShareAddr(addr) || time.Since(s.dialing[pin]) < 3*time.Second {
		return
	}
	s.dialing[pin] = time.Now()
	go s.dial(addr, pin, false)
}
func (s *followShare) dial(addr, pin string, pair bool) {
	s.mu.Lock()
	src, l := s.source, s.listener
	s.mu.Unlock()
	if l == nil {
		return
	}
	d := net.Dialer{Timeout: 3500 * time.Millisecond}
	if src != "" {
		d.LocalAddr = &net.TCPAddr{IP: net.ParseIP(src)}
	}
	conn, e := d.DialContext(s.ctx, "tcp4", addr)
	if e != nil {
		if pair {
			s.message("连接失败，请检查对方地址、局域网和防火墙")
		}
		return
	}
	s.connection(l, conn, true, pin, pair)
}
func (s *followShare) message(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.notice = text
}
func (s *followShare) accept(l *net.TCPListener) {
	for {
		raw, e := l.AcceptTCP()
		if e != nil {
			return
		}
		if !lanIP(raw.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap()) {
			raw.Close()
			continue
		}
		select {
		case s.slots <- struct{}{}:
			go func() { defer func() { <-s.slots }(); s.connection(l, raw, false, "", false) }()
		default:
			raw.Close()
		}
	}
}

type followHello struct {
	Scope string
	Port  uint16
}

func (s *followShare) connection(l *net.TCPListener, raw net.Conn, outgoing bool, pin string, pair bool) {
	defer raw.Close()
	stop := context.AfterFunc(s.ctx, func() { raw.Close() })
	defer stop()
	s.mu.Lock()
	cert, port, own := s.identity, s.port, lanPin(s.trust.Cert)
	s.mu.Unlock()
	_ = raw.SetDeadline(time.Now().Add(6 * time.Second))
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}, SessionTicketsDisabled: true, NextProtos: []string{shareALPN, pairALPN}}
	// Normal connections require the exact saved peer certificate. A new,
	// self-issued identity can enter only the two-sided code approval flow.
	cfg.VerifyConnection = func(st tls.ConnectionState) error {
		if len(st.PeerCertificates) != 1 || (st.NegotiatedProtocol != shareALPN && st.NegotiatedProtocol != pairALPN) {
			return errLAN
		}
		leaf := st.PeerCertificates[0]
		fp := lanPin(leaf.Raw)
		if fp == own || pin != "" && fp != pin {
			return errLAN
		}
		pool := x509.NewCertPool()
		pool.AddCert(leaf)
		if _, e := leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: deviceDNS}); e != nil {
			return e
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.listener != l || s.trust.Paused || s.ctx.Err() != nil {
			return errLAN
		}
		if st.NegotiatedProtocol == pairALPN {
			if time.Now().After(s.invite) {
				return errLAN
			}
		} else if s.trust.find(fp) == nil {
			return errLAN
		}
		return nil
	}
	var conn *tls.Conn
	if outgoing {
		cfg.NextProtos = []string{shareALPN}
		if pair {
			cfg.NextProtos = []string{pairALPN}
		}
		cfg.InsecureSkipVerify = true // Self-issued certs checked and pinned above.
		conn = tls.Client(raw, cfg)
	} else {
		cfg.ClientAuth = tls.RequireAnyClientCert
		conn = tls.Server(raw, cfg)
	}
	if conn.HandshakeContext(s.ctx) != nil {
		if pair {
			s.message("连接未通过验证，请在对方设备上重新开启添加")
		}
		return
	}
	st := conn.ConnectionState()
	pairing := st.NegotiatedProtocol == pairALPN
	peer := lanPeer{Cert: st.PeerCertificates[0].Raw}
	fp := peer.pin()
	binding, e := st.ExportKeyingMaterial("EXPORTER-LoserPlayer-follow-account", []byte(ownerID(s.c)), 32)
	if e != nil {
		return
	}
	hello := followHello{base64.RawStdEncoding.EncodeToString(binding), port}
	scan := bufio.NewScanner(conn)
	limit := 4096
	scan.Buffer(make([]byte, 4096), shareLimit+1)
	scan.Split(func(b []byte, eof bool) (int, []byte, error) {
		n, part, e := bufio.ScanLines(b, eof)
		if n > limit || n == 0 && len(b) > limit {
			return 0, nil, errFollowData
		}
		return n, part, e
	})
	var other followHello
	if json.NewEncoder(conn).Encode(hello) != nil || !scan.Scan() || json.Unmarshal(scan.Bytes(), &other) != nil || other.Port < 1024 {
		if pairing {
			s.message("配对中断，请重新添加设备")
		}
		return
	}
	if hello.Scope != other.Scope {
		if pairing {
			s.message("两端需使用相同服务器地址和账号")
		}
		return
	}
	ip := raw.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap()
	peer.Address = netip.AddrPortFrom(ip, other.Port).String()
	if pairing {
		code, _, err := lanBinding(conn)
		if err != nil || !s.approve(l, peer, code, conn, scan) {
			return
		}
	}
	s.mu.Lock()
	if s.listener != l || s.trust.Paused || s.ctx.Err() != nil || (pairing && time.Now().After(s.invite)) || (!pairing && s.trust.find(fp) == nil) {
		s.mu.Unlock()
		return
	}
	// Simultaneous reopens converge on the same TCP stream on both ends.
	if old := s.links[fp]; old != nil {
		if !pairing && (old.outgoing == (own < fp) || old.outgoing == outgoing) {
			s.mu.Unlock()
			return
		}
		old.conn.NetConn().Close()
	}
	if p := s.trust.find(fp); p == nil || p.Address != peer.Address || port != s.trust.Port {
		if err := s.store.savePeer(peer, port, !pairing); err != nil {
			s.notice = err.Error()
			s.mu.Unlock()
			return
		}
		d, err := s.store.update(nil)
		if err != nil {
			s.notice = err.Error()
			s.mu.Unlock()
			return
		}
		s.trust = d
	}
	link := &followLink{conn: conn, outgoing: outgoing, send: make(chan struct{}, 1)}
	s.links[fp] = link
	if pairing {
		s.invite = time.Time{}
		s.notice = "配对完成，正在同步"
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.links[fp] == link {
			delete(s.links, fp)
			s.wake()
		}
		s.mu.Unlock()
	}()
	_ = conn.SetDeadline(time.Time{})
	limit = shareLimit + 1
	s.exchange(fp, link, scan)
}

func (s *followShare) approve(l *net.TCPListener, p lanPeer, code string, conn *tls.Conn, scan *bufio.Scanner) bool {
	s.mu.Lock()
	if s.listener != l || s.pending != nil || time.Now().After(s.invite) {
		s.mu.Unlock()
		return false
	}
	a := &followApproval{code: code, name: p.name(), answer: make(chan bool, 1), cancel: make(chan struct{})}
	s.pending = a
	until := s.invite
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.pending == a {
			s.pending = nil
		}
		s.mu.Unlock()
	}()
	_ = conn.SetDeadline(until)
	remote := make(chan bool, 1)
	go func() { remote <- scan.Scan() && scan.Text() == "confirm" }()
	var localOK, remoteOK bool
	for !localOK || !remoteOK {
		select {
		case <-a.cancel:
			return false
		case ok := <-a.answer:
			if !ok {
				return false
			}
			localOK = true
			if _, e := fmt.Fprintln(conn, "confirm"); e != nil {
				return false
			}
		case ok := <-remote:
			if !ok {
				s.message("对方已取消或配对超时")
				return false
			}
			remoteOK = true
		case <-s.ctx.Done():
			return false
		case <-time.After(time.Until(until)):
			return false
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pending == a && time.Now().Before(s.invite)
}

func (s *followShare) exchange(pin string, link *followLink, scan *bufio.Scanner) {
	conn := link.conn
	done := make(chan struct{})
	defer close(done)
	go func() {
		defer conn.NetConn().Close()
		tick := time.NewTicker(25 * time.Second)
		defer tick.Stop()
		var sent [32]byte
		select {
		case link.send <- struct{}{}:
		default:
		}
		for {
			var raw []byte
			select {
			case <-done:
				return
			case <-tick.C:
				raw = []byte("alive")
			case <-link.send:
				b, e := s.snapshot()
				if e != nil {
					s.message("无法读取本机追剧数据")
					return
				}
				sum := sha256.Sum256(b)
				if sum == sent {
					continue
				}
				raw = b
				sent = sum
			}
			_ = conn.SetWriteDeadline(time.Now().Add(12 * time.Second))
			if _, e := conn.Write(append(raw, '\n')); e != nil {
				return
			}
		}
	}()
	for {
		_ = conn.SetReadDeadline(time.Now().Add(80 * time.Second))
		if !scan.Scan() {
			return
		}
		if len(scan.Bytes()) == 5 && scan.Text() == "alive" {
			continue
		}
		if err := s.apply(pin, scan.Bytes()); err != nil {
			if !errors.Is(err, errLAN) {
				s.message(err.Error())
			}
			return
		}
		s.message("已同步 · " + time.Now().Format("15:04"))
	}
}
