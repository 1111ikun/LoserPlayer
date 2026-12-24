package main

import (
	"crypto/tls"
	"net"
	"net/netip"
	"path/filepath"
	"testing"
	"time"
)

func testDevice(dir string) *lanDevice {
	return &lanDevice{account: func() *client { return nil }, store: lanStore{path: filepath.Join(dir, "remote.dat"), crypt: func(b []byte, _ bool) ([]byte, error) { return b, nil }}}
}

func TestTrustedTLS(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	tv, phone := testDevice(a), testDevice(b)
	screen, _, err := tv.store.identity("客厅")
	if err != nil {
		t.Fatal(err)
	}
	controller, _, err := phone.store.identity("手机")
	if err != nil {
		t.Fatal(err)
	}
	first := lanPeer{Cert: controller.Certificate[0]}
	if err = tv.store.savePeer(first, 33518, false); err != nil {
		t.Fatal(err)
	}
	screenPeer := lanPeer{Cert: screen.Certificate[0], Address: "192.168.1.10:33518"}
	if err = phone.store.savePeer(screenPeer, 0, false); err != nil {
		t.Fatal(err)
	}
	tv, phone = testDevice(a), testDevice(b)
	screen, state, err := tv.store.identity("改名")
	if err != nil || state.Port != 33518 || len(state.Peers) != 1 {
		t.Fatal(state.view(), err)
	}
	controller, prefs, err := phone.store.identity("改名")
	if err != nil || prefs.Selected != screenPeer.pin() || len(prefs.Peers) != 1 {
		t.Fatal(prefs.view(), err)
	}
	verify := func(screen, controller tls.Certificate, want bool) {
		t.Helper()
		a, e := trustedConfig(screen, state.Peers, true)
		if e != nil {
			t.Fatal(e)
		}
		b, e := trustedConfig(controller, prefs.Peers, false)
		if e != nil {
			t.Fatal(e)
		}
		l, r := net.Pipe()
		defer l.Close()
		defer r.Close()
		_ = l.SetDeadline(time.Now().Add(2 * time.Second))
		_ = r.SetDeadline(time.Now().Add(2 * time.Second))
		server := make(chan error, 1)
		go func() { server <- tls.Server(l, a).Handshake(); l.Close() }()
		err := tls.Client(r, b).Handshake()
		r.Close()
		peer := <-server
		if (peer == nil && err == nil) != want {
			t.Fatalf("server=%v client=%v expected=%v", peer, err, want)
		}
	}
	verify(screen, controller, true)
	other, _, _ := testDevice(t.TempDir()).store.identity("手机")
	verify(screen, other, false)
	verify(other, controller, false)
	if _, err = tv.devices(command{Kind: "forget", Via: first.pin()}); err != nil {
		t.Fatal(err)
	}
	if err = tv.store.savePeer(first, 33518, true); err == nil {
		t.Fatal("stale reconnect restored a removed phone")
	}
	revoked, err := testDevice(a).store.update(nil)
	if err != nil || len(revoked.Peers) != 0 {
		t.Fatal("revocation lost")
	}
}

func TestLANDeviceReopen(t *testing.T) {
	addrs, _ := net.InterfaceAddrs()
	var ip string
	for _, a := range addrs {
		if p, e := netip.ParsePrefix(a.String()); e == nil && lanIP(p.Addr()) {
			ip = p.Addr().String()
			break
		}
	}
	if ip == "" {
		t.Skip("No private IPv4 interface")
	}
	probe, e := net.Listen("tcp4", net.JoinHostPort(ip, "0"))
	if e != nil {
		t.Fatal(e)
	}
	defer probe.Close()
	clientProbe, e := net.DialTimeout("tcp4", probe.Addr().String(), time.Second)
	if e != nil {
		t.Fatal(e)
	}
	defer clientProbe.Close()
	peer, e := probe.Accept()
	if e != nil {
		t.Fatal(e)
	}
	defer peer.Close()
	if !lanIP(peer.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap()) {
		t.Skip("Requires private local routing")
	}
	a, b := t.TempDir(), t.TempDir()
	tv, phone := testDevice(a), testDevice(b)
	call := func(c *lanDevice, q command) lanInfo {
		t.Helper()
		v, e := c.lanCommand(q)
		if e != nil {
			t.Fatal(q.Kind, e)
		}
		info, _ := v.(lanInfo)
		return info
	}
	invitation := call(tv, command{Kind: "listen", Save: true, Title: "客厅", Server: ip})
	pending := call(phone, command{Kind: "dial", Save: true, Title: "手机", Server: invitation.Address, Via: invitation.Pin, Source: ip})
	if x, _ := tv.store.update(nil); len(x.Peers) != 0 {
		t.Fatal("paired without approval")
	}
	if !call(tv, command{Kind: "accept", ID: invitation.ID, Text: pending.Code}).Remembered {
		t.Fatal("not remembered")
	}
	if !call(phone, command{Kind: "status", ID: pending.ID}).Remembered {
		t.Fatal("no trusted TV")
	}
	call(phone, command{Kind: "leave", ID: pending.ID})
	for i := 0; i < 80 && tv.lan.Load() != nil; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	tv, phone = testDevice(a), testDevice(b)
	host := call(tv, command{Kind: "host", Server: ip})
	if host.Address != invitation.Address {
		t.Fatal("port changed")
	}
	state, e := phone.store.update(nil)
	if e != nil || state.Selected != host.Pin {
		t.Fatal("saved TV changed")
	}
	resumed := call(phone, command{Kind: "resume", Server: host.Address, Via: host.Pin, Source: ip})
	if !call(phone, command{Kind: "status", ID: resumed.ID}).Active || !call(tv, command{Kind: "status", ID: host.ID}).Active {
		t.Fatal("no resume")
	}
	call(phone, command{Kind: "send", ID: resumed.ID, Event: "enter"})
	if got, _ := tv.lanCommand(command{Kind: "receive", ID: host.ID}); got != (tvEvent{Action: "enter"}) {
		t.Fatal(got)
	}
	if _, e := tv.devices(command{Kind: "forget", ID: host.ID, Via: call(tv, command{Kind: "status", ID: host.ID}).Pin}); e != nil {
		t.Fatal(e)
	}
	if _, e := tv.lanCommand(command{Kind: "host", Server: ip}); e == nil {
		t.Fatal("listened with no trusted phones")
	}
}
