package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func stagedSeries(id string, ts int64) *followed {
	return &followed{Show: item{Id: id, Type: "Series", Name: "夜班经理", MediaSources: []source{{DirectStreamUrl: "secret-media"}}}, Added: ts, Checked: ts, Read: true, Episodes: []episodeState{{ID: "e1", Season: 2, Number: 1, Length: 10000, Notified: true}}}
}

func TestFollowMergeOffline(t *testing.T) {
	a, b := stagedSeries("s", 10), stagedSeries("s", 12)
	a.Pinned, a.PinnedAt = true, 20
	b.Muted, b.MutedAt = true, 22
	a.Watched, a.Last, a.Episodes[0].Local, a.Episodes[0].Position = 32, "e1", 32, 90
	b.Checked = 29
	left := followFile{System: true, Shows: map[string]*followed{"s": a}}
	right := followFile{Shows: map[string]*followed{"s": b}, Sort: 3}
	v := sharedState(left)
	raw, _ := json.Marshal(v)
	if bytes.Contains(raw, []byte("secret-media")) || bytes.Contains(raw, []byte("Notified")) || bytes.Contains(raw, []byte("System")) {
		t.Fatal("non-shareable data")
	}
	if !mergeShared(&left, sharedState(right)) || !mergeShared(&right, v) {
		t.Fatal("expected independent edits")
	}
	for _, f := range []*followFile{&left, &right} {
		x := f.Shows["s"]
		if !x.Pinned || !x.Muted || x.Episodes[0].Position != 90 || x.Last != "e1" {
			t.Fatal(x)
		}
	}
	if !left.System || right.System || left.Sort != 0 || right.Sort != 3 || mergeShared(&left, sharedState(right)) {
		t.Fatal("settings escaped or sync repeated")
	}
	delete(left.Shows, "s")
	left.Removed = map[string]int64{"s": 100}
	if mergeShared(&left, sharedState(right)) || len(left.Shows) != 0 {
		t.Fatal("offline copy resurrected")
	}
	if !mergeShared(&right, sharedState(left)) || len(right.Shows) != 0 {
		t.Fatal("removal not replicated")
	}
	right.Shows["s"] = stagedSeries("s", 110)
	if !mergeShared(&left, sharedState(right)) || left.Shows["s"].Pinned {
		t.Fatal("explicit re-add lost")
	}
	bad := sharedState(left)
	bad.Shows["s"].Episodes[0].ID = "lp~other"
	if bad.valid() {
		t.Error("accepted nonlocal item id")
	}
	if validShareAddr("8.8.8.8:4400") || validShareAddr("somehost:9999") || !validShareAddr("192.168.0.10:49999") {
		t.Error("address check")
	}
}

func syncUntil(t *testing.T, s *followShare, fn func(shareView) bool) shareView {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for {
		res, err := s.command(command{Kind: "status"})
		if err != nil {
			t.Fatal(err)
		}
		view := res.(shareView)
		if fn(view) {
			return view
		}
		if time.Now().After(deadline) {
			t.Fatalf("sync timeout %+v", view)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
func syncOpen(t *testing.T, title string) (*followShare, *net.TCPListener) {
	t.Helper()
	c := discoveryClient(t, "http://127.0.0.1:1")
	if title == "another account" {
		c.user = "2"
	}
	s := newFollowShare(c, title)
	s.store.crypt = func(b []byte, _ bool) ([]byte, error) { return b, nil }
	l, e := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if e != nil {
		t.Fatal(e)
	}
	s.listener = l
	s.port = l.Addr().(*net.TCPAddr).AddrPort().Port()
	s.identity, s.trust, e = s.store.identity(title)
	if e != nil {
		t.Fatal(e)
	}
	s.invite = time.Now().Add(20 * time.Second)
	c.sharing.Store(s)
	t.Cleanup(c.stopSharing)
	return s, l
}
func syncRows(t *testing.T, s *followShare) followFile {
	t.Helper()
	followMu.Lock()
	defer followMu.Unlock()
	f, e := readFollowing(s.c)
	if e != nil {
		t.Fatal(e)
	}
	return f
}

// Two independent config directories and key pairs. Use loopback TCP for the
// test transport so this still exercises TLS and framing without a LAN or UDP.
func TestFollowTwoProcesses(t *testing.T) {
	isolate(t)
	other := os.Getenv("LP_FOLLOW_FIXTURE")
	if other != "" {
		s, l := syncOpen(t, "tablet")
		raw, e := net.DialTimeout("tcp4", other, 3*time.Second)
		if e != nil {
			t.Fatal(e)
		}
		go s.connection(l, raw, true, "", true)
		v := syncUntil(t, s, func(v shareView) bool { return v.Code != "" })
		if _, e = s.command(command{Kind: "approve", Text: v.Code}); e != nil {
			t.Fatal(e)
		}
		syncUntil(t, s, func(v shareView) bool { return v.Revision > 0 })
		f := syncRows(t, s)
		if len(f.Shows) != 80 || !f.Shows["s0"].Pinned {
			t.Fatal("missing series")
		}
		if _, e := s.c.follow(command{Kind: "remove", ID: "s0"}); e != nil {
			t.Fatal(e)
		}
		if _, e := s.c.follow(command{Kind: "mute", ID: "s1"}); e != nil {
			t.Fatal(e)
		}
		s.mu.Lock()
		for _, link := range s.links {
			select {
			case link.send <- struct{}{}:
			default:
			}
		}
		s.mu.Unlock()
		syncUntil(t, s, func(v shareView) bool { return len(v.Items) == 1 && !v.Items[0].Online })
		return
	}
	s, l := syncOpen(t, "desktop")
	f := followFile{Shows: map[string]*followed{}}
	for i := range 80 {
		id := fmt.Sprintf("s%d", i)
		f.Shows[id] = stagedSeries(id, 10)
	}
	f.Shows["s0"].Pinned = true
	if e := writeFollowing(s.c, f); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFollowTwoProcesses$", "-test.v")
	cmd.Env = append(os.Environ(), "LP_FOLLOW_FIXTURE="+l.Addr().String())
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	defer func() {
		if !waited {
			cancel()
			cmd.Wait()
			t.Log(output.String())
		}
	}()
	l.SetDeadline(time.Now().Add(5 * time.Second))
	raw, e := l.AcceptTCP()
	if e != nil {
		t.Fatal(e)
	}
	go s.connection(l, raw, false, "", false)
	v := syncUntil(t, s, func(v shareView) bool { return len(v.Code) == 6 })
	if len(v.Items) != 0 || v.Revision != 0 || v.Request != "tablet" {
		t.Fatal("unapproved pairing")
	}
	if _, e := s.command(command{Kind: "approve", Text: "wrong"}); e == nil {
		t.Fatal("wrong approval accepted")
	}
	if _, e := s.command(command{Kind: "approve", Text: v.Code}); e != nil {
		t.Fatal(e)
	}
	v = syncUntil(t, s, func(v shareView) bool {
		if v.Revision <= 0 {
			return false
		}
		f := syncRows(t, s)
		return f.Shows["s0"] == nil && f.Shows["s1"].Muted
	})
	if len(v.Items) != 1 || !v.Items[0].Online {
		t.Fatal(v)
	}
	if _, e = s.command(command{Kind: "forget", Via: v.Items[0].Pin}); e != nil {
		t.Fatal(e)
	}
	if e = s.apply(v.Items[0].Pin, []byte(`{"Shows":{}}`)); e == nil {
		t.Fatal("forgotten peer changed list")
	}
	e = cmd.Wait()
	waited = true
	if e != nil {
		t.Fatal(e, output.String())
	}
	data, e := os.ReadFile(filepath.Clean(sharePath(s.c)))
	if e != nil || strings.Contains(string(data), v.Items[0].Pin) {
		t.Fatal("removal not durable")
	}
}

func TestFollowRejectOtherAccount(t *testing.T) {
	isolate(t)
	one, l := syncOpen(t, "desktop")
	two, remote := syncOpen(t, "another account")
	dial, e := net.Dial("tcp4", l.Addr().String())
	if e != nil {
		t.Fatal(e)
	}
	defer dial.Close()
	received, e := l.AcceptTCP()
	if e != nil {
		t.Fatal(e)
	}
	defer received.Close()
	done := make(chan bool, 2)
	go func() { one.connection(l, received, false, "", false); done <- true }()
	go func() { two.connection(remote, dial, true, "", true); done <- true }()
	for range 2 {
		select {
		case <-done:
		case <-time.After(4 * time.Second):
			t.Fatal("account fence stalled")
		}
	}
	for _, s := range []*followShare{one, two} {
		v, e := s.command(command{Kind: "status"})
		if e != nil {
			t.Fatal(e)
		}
		q := v.(shareView)
		if q.Request != "" || len(q.Items) > 0 || q.Code != "" || q.Revision != 0 || !strings.Contains(q.Notice, "账号") {
			t.Fatalf("paired across accounts: %+v", q)
		}
	}
}
func TestSyncNoOptInAndLegacy(t *testing.T) {
	isolate(t)
	c := discoveryClient(t, "http://127.0.0.1:1")
	result, e := c.shareCommand(command{Kind: "status"})
	if e != nil {
		t.Fatal(e)
	}
	defer c.stopSharing()
	state := result.(shareView)
	if state.Inviting || state.Address != "" || len(state.Items) > 0 {
		t.Fatal(state)
	}
	if _, e = os.Stat(sharePath(c)); !os.IsNotExist(e) {
		t.Fatal("created pairing without consent")
	}
	var f followFile
	if e = json.Unmarshal([]byte(`{"Shows":{"x":{"Show":{"Id":"x","Name":"剧集","Type":"Series"},"Episodes":[{"ID":"e1","Season":1,"Number":2}],"Pinned":true,"Added":50,"Checked":60}}}`), &f); e != nil {
		t.Fatal(e)
	}
	raw := sharedState(f)
	if !raw.valid() || !raw.Shows["x"].Pinned {
		t.Fatal("legacy records rejected")
	}
}
