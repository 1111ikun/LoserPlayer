package main

import (
	"context"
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
	local, err := net.DialTimeout("tcp4", probe.Addr().String(), time.Second)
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
	ctx, stop := context.WithTimeout(t.Context(), 12*time.Second)
	defer stop()
	root, _ := url.Parse("https://example.invalid")
	tv := &client{ctx: ctx, loginID: 1, user: "a", token: "one", root: root}
	phone := &client{ctx: ctx, loginID: 1, user: "a", token: "two", root: root}
	call := func(c *client, q command) any {
		t.Helper()
		q.LoginID = 1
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
	phone.user = "b"
	if _, e := phone.lanCommand(dial); e == nil {
		t.Fatal("wrong account accepted")
	}
	phone.user = "a"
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
	for _, ev := range []tvEvent{{"right", "", 0}, {"enter", "", 0}, {"search", "街头霸王", 0}, {"play", "123", 1000}, {"seek", "", -10000}, {"toggle", "", 0}} {
		call(phone, command{Kind: "send", ID: conn.ID, Event: ev.Action, Text: ev.Value, Position: ev.Position})
		if got := call(tv, command{Kind: "receive", ID: l.ID}); got != ev {
			t.Fatalf("%v != %v", got, ev)
		}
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
