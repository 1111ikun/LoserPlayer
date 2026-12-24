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

// Only listen while the TV's pairing page is open. The pin is advertised
// over NSD/QR. Approval on the TV also binds the displayed number to this
// specific TLS session, since multicast discovery is not trusted.
type lanDevice struct {
	lan     atomic.Pointer[lanSession]
	account func() *client
}

// Device authorization is independent of the current media account. No media
// client, proxy transport or server connection owns the lifetime of the link.
var localDevice = lanDevice{account: current.Load}

type lanMessage struct {
	tvEvent
	Scope string `json:",omitempty"`
	Title string `json:",omitempty"`
}

type lanSession struct {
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
	ID, Address, Pin, Code string
	Active                 bool
}

var errLAN = errors.New("局域网遥控已结束，请重新配对")

func (c *lanDevice) lanCommand(q command) (any, error) {
	if q.Kind == "listen" || q.Kind == "dial" {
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
		if s.tv {
			ch = s.pending
		}
		select {
		case <-s.ctx.Done():
			return nil, errLAN
		case <-ch:
			if s.tv {
				return lanInfo{Code: s.code}, nil
			}
			return lanInfo{Active: true}, nil
		case <-time.After(time.Second):
			return lanInfo{}, nil
		}
	case "watch":
		select {
		case <-s.ctx.Done():
			return nil, errLAN
		case <-time.After(15 * time.Second):
			return true, nil
		}
	case "accept":
		if s.tv {
			select {
			case <-s.pending:
				if q.Text != s.code || !s.pairTimeout.Stop() {
					return nil, errLAN
				}
				_ = s.conn.SetReadDeadline(time.Now().Add(45 * time.Second))
				close(s.active)
				if !s.send(tvEvent{Action: "ready"}) {
					return nil, errLAN
				}
				return true, nil
			default:
			}
		}
	case "send":
		select {
		case <-s.active:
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
				if s.writeFrame(lanMessage{ev, scope, shortTitle(q.Title)}) {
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
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	s := &lanSession{account: c.account, id: rand.Text(), tv: q.Kind == "listen", ctx: ctx, cancel: cancel, events: make(chan timedTVEvent, 4), pending: make(chan struct{}), active: make(chan struct{})}
	s.pairTimeout = time.AfterFunc(120*time.Second, cancel)
	if old := c.lan.Swap(s); old != nil {
		old.cancel()
	}
	context.AfterFunc(ctx, func() { s.pairTimeout.Stop(); c.lan.CompareAndSwap(s, nil) })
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
		cert, err := lanCertificate(ip)
		if err != nil {
			return lanInfo{}, errLAN
		}
		l, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(netip.AddrPortFrom(ip, 0)))
		if err != nil {
			return lanInfo{}, errors.New("无法开启局域网配对，请检查网络权限")
		}
		context.AfterFunc(ctx, func() { l.Close() })
		info.Address = l.Addr().String()
		info.Pin = lanPin(cert.Certificate[0])
		ready = true
		go s.accept(l, cert)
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
	network := &net.Dialer{Timeout: 4 * time.Second}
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
	sc.Buffer(make([]byte, 4096), 4096)
	return sc
}
func (s *lanSession) accept(l *net.TCPListener, cert tls.Certificate) {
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
		conn := tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13})
		_ = conn.SetDeadline(time.Now().Add(4 * time.Second))
		scan := lanFrames(conn)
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
		if json.Unmarshal(scan.Bytes(), &msg) != nil || msg.Action != "ready" || !s.pairTimeout.Stop() {
			return
		}
		close(s.active)
		go func() {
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
		if !s.tv {
			if ev.Action != "pong" {
				return
			}
			continue
		}
		if ev.Action == "ping" {
			if !s.send(tvEvent{Action: "pong"}) {
				return
			}
			continue
		}
		if !validLANEvent(ev) {
			return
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
