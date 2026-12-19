package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Exercise the real current-user DPAPI API. Inspect only this test's private
// profile, including any sidecars that SQLite left beside the database.
func TestProfileAndHistoryFiles(t *testing.T) {
	isolate(t)
	c, err := newClient("https://profile.example.invalid/emby")
	if err != nil {
		t.Fatal(err)
	}
	c.user, c.token, c.device = "test-profile-user", "test-private-login-token-71", deviceID()
	if _, e := remember(c, command{User: "profile-user-71", Password: "not-retained-password-71"}); e != nil {
		t.Fatal(e)
	}
	v, e := loadVault()
	if e != nil || len(v.Accounts) != 1 || v.Accounts[0].Token != c.token {
		t.Fatal("vault round trip", e)
	}
	node := proxyNode{ID: "id", Name: "Test node 71", Type: "socks5", Data: []byte("{\"password\":\"test-proxy-pass-71\"}")}
	db := networkDB{Version: 1, Servers: map[string]routeRules{}, Sources: []proxySource{{ID: "sample", Link: "https://subscription.example.invalid/test-feed-secret-71", Nodes: []proxyNode{node}}}}
	if e := db.save(); e != nil {
		t.Fatal(e)
	}
	networkMemory = nil
	again, e := loadNetwork()
	if e != nil || len(again.Sources) != 1 || again.Sources[0].Link != db.Sources[0].Link {
		t.Fatal("network round trip", e)
	}
	s := stream{c: c, start: time.Now(), prefs: defaults(), log: newPlayLog(c, command{ID: "sample", Title: "test-visible-film-71"}, "v")}
	s.accountDownload(videoRoute{ID: node.ID, Name: node.Name, Proxy: true}, 1024, 1024, 0)
	if e := s.saveHistory(command{Event: "Stopped"}); e != nil {
		t.Fatal(e)
	}
	root := filepath.Join(os.Getenv("APPDATA"), "LoserPlayer")
	entries, e := os.ReadDir(root)
	if e != nil {
		t.Fatal(e)
	}
	found := map[string]bool{}
	for _, f := range entries {
		if f.IsDir() {
			continue
		}
		b, e := os.ReadFile(filepath.Join(root, f.Name()))
		if e != nil {
			t.Fatal(e)
		}
		for _, needle := range []string{c.token, "test-proxy-pass-71", "test-feed-secret-71", "not-retained-password-71", "profile.example.invalid", "profile-user-71"} {
			if bytes.Contains(b, []byte(needle)) {
				t.Errorf("unexpected plaintext in %s", f.Name())
			}
		}
		found[f.Name()] = true
		if f.Name() == "playback.sqlite3" && (!bytes.Contains(b, []byte(node.Name)) || !bytes.Contains(b, []byte("test-visible-film-71"))) {
			t.Error("unexpected history format")
		}
	}
	for _, name := range []string{"playback.sqlite3", "accounts.dat", "network.dat"} {
		if !found[name] {
			t.Error(name)
		}
	}
}
