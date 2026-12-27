package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Exercise both readers and the real pinned TLS channel even on builders
// without a private LAN interface, including the first capability exchange.
func linkedDevices(t *testing.T, user func() *client) (*lanDevice, *lanDevice) {
	t.Helper()
	tv, phone := testDevice(t.TempDir()), testDevice(t.TempDir())
	tv.account = current.Load
	phone.account = user
	screen, _, err := tv.store.identity("TV")
	if err != nil {
		t.Fatal(err)
	}
	remote, _, err := phone.store.identity("Phone")
	if err != nil {
		t.Fatal(err)
	}
	l, r := net.Pipe()
	t.Cleanup(func() { l.Close(); r.Close() })
	for _, d := range []*lanDevice{tv, phone} {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		s := &lanSession{tv: d == tv, account: d.account, auto: true, ctx: ctx, cancel: cancel, id: "test", active: make(chan struct{}), events: make(chan timedTVEvent, 4)}
		if s.tv {
			s.peer = lanPeer{Cert: remote.Certificate[0]}
			cfg, e := trustedConfig(screen, []lanPeer{s.peer}, true)
			if e != nil {
				t.Fatal(e)
			}
			s.conn = tls.Server(l, cfg)
			close(s.active)
			go func() {
				if s.send(tvEvent{Action: "ready"}) {
					s.read(lanFrames(s.conn))
				}
			}()
		} else {
			s.peer = lanPeer{Cert: screen.Certificate[0]}
			cfg, e := trustedConfig(remote, []lanPeer{s.peer}, false)
			if e != nil {
				t.Fatal(e)
			}
			s.conn = tls.Client(r, cfg)
			go s.read(lanFrames(s.conn))
		}
		d.lan.Store(s)
	}
	awaitState(t, phone, func(s toolState) bool { return s.Supported })
	awaitState(t, tv, func(s toolState) bool { return s.Supported })
	return tv, phone
}
func awaitState(t *testing.T, d *lanDevice, ok func(toolState) bool) toolState {
	t.Helper()
	end := time.Now().Add(3 * time.Second)
	for time.Now().Before(end) {
		result, e := d.lanCommand(command{ID: "test", Kind: "tools", Position: -1})
		if e == nil && ok(result.(toolState)) {
			return result.(toolState)
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("timeout waiting for LAN tool state")
	return toolState{}
}
func lanRequest(t *testing.T, d *lanDevice, q command) any {
	t.Helper()
	q.ID = "test"
	v, err := d.lanCommand(q)
	if err != nil {
		t.Fatal(q.Kind, err)
	}
	return v
}
func TestLANInput(t *testing.T) {
	tv, phone := linkedDevices(t, func() *client { return nil })
	if _, err := phone.lanCommand(command{ID: "test", Kind: "input-send", Text: "oops"}); err == nil {
		t.Fatal("input without editor")
	}
	for i, kind := range []string{"edit-secret", "edit", "edit-number"} {
		id := int64(i + 1)
		lanRequest(t, tv, command{Kind: "input-open", Event: kind, Text: "输入框", Position: id})
		editor := awaitState(t, phone, func(s toolState) bool { return s.Editor.Position == id }).Editor
		if editor.Action != kind || editor.Value != "输入框" {
			t.Fatal(editor)
		}
		for _, bad := range []command{{Kind: "input-send", Position: id - 1}, {Kind: "input-send", Position: id, Text: "\n"}, {Kind: "input-send", Position: id, Text: strings.Repeat("x", 4097)}, {Kind: "send", Event: "input", Position: id}} {
			bad.ID = "test"
			if _, err := phone.lanCommand(bad); err == nil {
				t.Fatal("unscoped or malformed input accepted")
			}
		}
		text := []string{"密码🪐", strings.Repeat("剧", 4096), ""}[i]
		lanRequest(t, phone, command{Kind: "input-send", Position: id, Text: text})
		ev := lanRequest(t, tv, command{Kind: "receive"}).(tvEvent)
		if ev.Position != id || ev.Value != text || ev.Action != "input" {
			t.Fatal("input mismatch")
		}
		lanRequest(t, tv, command{Kind: "input-close", Position: id})
		awaitState(t, phone, func(s toolState) bool { return s.Editor.Position == 0 })
	}
	lanRequest(t, phone, command{Kind: "send", Event: "left"})
	if lanRequest(t, tv, command{Kind: "receive"}).(tvEvent).Action != "left" {
		t.Fatal("dpad")
	}
}
func TestLANLogin(t *testing.T) {
	isolate(t)
	var requests atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != "/prefix/emby/Users/user1" || r.Header.Get("X-Emby-Token") != "phone-secret" {
			t.Error("unexpected server call", r.URL.Path)
			http.Error(w, "", 401)
			return
		}
		fmt.Fprint(w, `{"Id":"user1","Name":"测试"}`)
	}))
	defer endpoint.Close()
	root, _ := serverURL(endpoint.URL + "/prefix")
	var active atomic.Pointer[client]
	c := &client{loginID: 42, user: "user1", userName: "测试", token: "phone-secret", root: root}
	active.Store(c)
	if current.Load() != nil {
		t.Fatal("expected signed-out tv")
	}
	defer func() {
		if u := current.Swap(nil); u != nil {
			u.cancel()
		}
	}()
	tv, phone := linkedDevices(t, active.Load)
	checkSafe := func(v any) {
		data, _ := json.Marshal(v)
		if strings.Contains(string(data), c.token) || strings.Contains(string(data), c.user) {
			t.Error("credential in UI data")
		}
	}
	checkSafe(lanRequest(t, phone, command{Kind: "login-info", LoginID: 42}))
	propose := func() string {
		lanRequest(t, phone, command{Kind: "login-offer", LoginID: 42})
		state := awaitState(t, tv, func(s toolState) bool { return s.Offer != "" })
		checkSafe(state)
		if state.Name != "测试" || state.Server != root.String() {
			t.Fatal("wrong proposed identity")
		}
		return state.Offer
	}
	result := func(value string) {
		awaitState(t, phone, func(s toolState) bool { return s.Offer == "" && s.Result == value })
	}
	id := propose()
	if _, err := phone.lanCommand(command{ID: "test", Kind: "login-accept", Text: id}); err == nil {
		t.Fatal("phone approved its own offer")
	}
	lanRequest(t, phone, command{Kind: "send", Event: "enter"})
	// Also bypass the phone UI. A second net.Pipe write cannot complete
	// before the TV has consumed the preceding press and read another frame.
	wire := phone.lan.Load()
	if !wire.send(tvEvent{Action: "enter"}) || !wire.send(tvEvent{Action: "ping"}) {
		t.Fatal("disconnected")
	}
	lanRequest(t, tv, command{Kind: "login-decline", Text: id})
	result("denied")
	if len(tv.lan.Load().events) != 0 {
		t.Error("remote could operate approval")
	}
	next := propose()
	if _, err := tv.lanCommand(command{ID: "test", Kind: "login-accept", Text: id}); err == nil {
		t.Fatal("stale approval")
	}
	active.Store(nil)
	if _, err := tv.lanCommand(command{ID: "test", Kind: "login-accept", Text: next}); err == nil {
		t.Fatal("signed-out phone supplied credentials")
	}
	result("failed")
	if requests.Load() != 0 || current.Load() != nil {
		t.Fatal("used session before consent")
	}
	active.Store(c)
	view := lanRequest(t, tv, command{Kind: "login-accept", Text: propose()}).(accountView)
	result("success")
	checkSafe(view)
	u := current.Load()
	if u == nil || !u.shared || u.loginID != view.LoginID || u.token != c.token || u.user != c.user || u.device == "" {
		t.Fatal("TV account not active")
	}
	lanRequest(t, phone, command{Kind: "login-offer", LoginID: 42})
	result("busy")
	if _, err := u.invoke(command{Op: "logout"}); err != nil {
		t.Fatal(err)
	}
	if current.Load() != nil || requests.Load() != 1 {
		t.Fatal("shared logout affected phone")
	}
}

func TestLANToolBoundaries(t *testing.T) {
	// A temporary pairing or a peer without the new capability stays on
	// the original D-pad protocol.
	s := &lanSession{tv: true, active: make(chan struct{}), ctx: context.Background()}
	close(s.active)
	q := command{Kind: "input-open", Event: "edit", Position: 10}
	s.peer.Cert = []byte("known")
	if _, err := s.toolCommand(q); err == nil {
		t.Fatal("old peer offered editor")
	}
	s.tools.enable()
	s.peer = lanPeer{}
	if _, err := s.toolCommand(q); err == nil {
		t.Fatal("temporary pairing offered editor")
	}
	s.peer.Cert = []byte("known")
	s.tools.state.Offer = "old"
	s.tools.expires = time.Now().Add(-time.Second)
	if _, err := s.toolCommand(command{Kind: "login-accept", Text: "old"}); err == nil || s.tools.state.Result != "expired" {
		t.Fatal("expired proposal accepted")
	}
	for _, server := range []string{"http://guest:secret@media.local", "https://media.local?token=abc", "file:///tmp/test"} {
		if validProposal(server, "Account") {
			t.Fatal("invalid endpoint")
		}
	}
	if validProposal("https://media.local", "abc\u202edef") {
		t.Fatal("spoofed name")
	}
}

func TestSharedLoginRecord(t *testing.T) {
	const server = "https://server.invalid"
	a := accountRecord{accountLabel: accountLabel{ID: profileKey(server, "id"), Server: server, User: "account"},
		UID: "id", Token: "secret", Device: strings.Repeat("ab", 16)}
	for _, shared := range []bool{true, false} {
		a.Shared = shared
		raw, _ := json.Marshal(vault{Version: 1, Accounts: []accountRecord{a}})
		if !shared && strings.Contains(string(raw), "Shared") {
			t.Fatal("changed original account format")
		}
		v, e := parseVault(raw)
		if e != nil || v.Accounts[0].Shared != shared {
			t.Fatal("lost session ownership")
		}
		ui, _ := json.Marshal(v.view(""))
		if strings.Contains(string(ui), "Shared") || strings.Contains(string(ui), a.Token) {
			t.Fatal("private account data crossed bridge")
		}
	}
}
