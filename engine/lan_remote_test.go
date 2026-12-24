package main

import (
	"net"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestLANRemote(t *testing.T) {
	addrs, _ := net.InterfaceAddrs()
	ip := ""
	for _, a := range addrs {
		if p, e := netip.ParsePrefix(a.String()); e == nil && lanIP(p.Addr()) {
			ip = p.Addr().String()
			break
		}
	}
	if ip == "" {
		t.Skip("No private IPv4 interface")
	}
	// A container bridge can SNAT even a connection back to this machine
	// to a public source. The receiver must reject such a peer.
	probe, err := net.Listen("tcp4", net.JoinHostPort(ip, "0"))
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	dialer := net.Dialer{Timeout: time.Second, LocalAddr: &net.TCPAddr{IP: net.ParseIP(ip)}}
	local, err := dialer.Dial("tcp4", probe.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	peer, err := probe.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if !lanIP(peer.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap()) {
		t.Skip("Local addresses masked by public SNAT")
	}
	root, _ := url.Parse("https://example.invalid")
	var tvAccount, phoneAccount *client
	tv := &lanDevice{account: func() *client { return tvAccount }}
	phone := &lanDevice{account: func() *client { return phoneAccount }}
	call := func(c *lanDevice, q command) any {
		t.Helper()
		if c.account() != nil {
			q.LoginID = c.account().loginID
		}
		v, err := c.lanCommand(q)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	l := call(tv, command{Kind: "listen", Server: ip}).(lanInfo)
	dial := command{LoginID: 1, Kind: "dial", Server: l.Address, Source: ip, Via: strings.Repeat("a", 43)}
	if _, e := phone.lanCommand(dial); e == nil {
		t.Fatal("bad pin accepted")
	}
	dial.Via = l.Pin
	conn := call(phone, dial).(lanInfo)
	if code := call(tv, command{Kind: "status", ID: l.ID}).(lanInfo).Code; code != conn.Code || len(code) != 6 {
		t.Fatal("pairing code mismatch")
	}
	move := command{Kind: "send", LoginID: 1, ID: conn.ID, Event: "right"}
	if _, e := phone.lanCommand(move); e == nil {
		t.Fatal("unapproved")
	}
	if _, e := tv.lanCommand(command{Kind: "accept", LoginID: 1, ID: l.ID, Text: "wrong"}); e == nil {
		t.Fatal("incorrect code accepted")
	}
	call(tv, command{Kind: "accept", ID: l.ID, Text: conn.Code})
	if !call(phone, command{Kind: "status", ID: conn.ID}).(lanInfo).Active {
		t.Fatal("no ack")
	}
	for _, ev := range []tvEvent{{"right", "", 0}, {"enter", "", 0}, {"search", "街头霸王", 0}, {"seek", "", -10000}, {"toggle", "", 0}} {
		call(phone, command{Kind: "send", ID: conn.ID, Event: ev.Action, Text: ev.Value, Position: ev.Position})
		if got := call(tv, command{Kind: "receive", ID: l.ID}); got != ev {
			t.Fatalf("%v != %v", got, ev)
		}
	}
	// Both ends began with no configured server. Login and switch each
	// independently without replacing the accepted TLS connection.
	tvAccount = &client{loginID: 5, user: "a", root: root}
	phoneAccount = &client{loginID: 7, user: "b", root: root}
	play := command{Kind: "send", ID: conn.ID, Event: "play", Text: "123", Title: "影片甲", Position: 1000}
	read := command{Kind: "receive", ID: l.ID}
	call(phone, play)
	if got := call(tv, read); got != (tvEvent{Action: "search", Value: "影片甲"}) {
		t.Fatalf("cross-account play %v", got)
	}
	phoneAccount = &client{loginID: 8, user: "a", root: root}
	call(phone, play)
	got := call(tv, read)
	if x, ok := got.(struct {
		tvEvent
		LoginID int64
	}); !ok || x.LoginID != 5 || x.Value != "123" || x.Position != 1000 {
		t.Fatal(got)
	}
	other, _ := url.Parse("https://other.invalid")
	call(phone, play)
	tvAccount = &client{loginID: 9, user: "a", root: other}
	if got := call(tv, read); got != (tvEvent{Action: "search", Value: "影片甲"}) {
		t.Fatalf("stale owner %v", got)
	}
	call(phone, move)
	if got := call(tv, read); got != (tvEvent{Action: "right"}) {
		t.Fatal(got)
	}
	phoneAccount = nil
	call(phone, command{Kind: "send", ID: conn.ID, Event: "toggle"})
	if got := call(tv, read); got != (tvEvent{Action: "toggle"}) {
		t.Fatal(got)
	}
	call(phone, command{Kind: "leave", ID: conn.ID})
	if _, e := tv.lanCommand(command{Kind: "receive", LoginID: 1, ID: l.ID}); e == nil {
		t.Fatal("stale grant")
	}
}
func TestTVEventExpiry(t *testing.T) {
	q := make(chan timedTVEvent, 2)
	q <- timedTVEvent{tvEvent{Action: "enter"}, time.Now().Add(-time.Second)}
	q <- timedTVEvent{tvEvent{Action: "left"}, time.Now()}
	if got, _ := receiveTV(t.Context(), q); got.(tvEvent).Action != "left" {
		t.Fatal(got)
	}
	for _, e := range []tvEvent{{"play", "https://example.org", 0}, {"search", " ", 0}, {"seek", "", 3600001}, {"invalid", "", 0}} {
		if validLANEvent(e) {
			t.Fatal(e)
		}
	}
}
