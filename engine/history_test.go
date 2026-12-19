package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLocalPlaybackHistory(t *testing.T) {
	isolate(t)
	c, err := newClient("https://demo.invalid/sub")
	if err != nil {
		t.Fatal(err)
	}
	c.user = "userA"
	c.token = "secret-never-store"
	other, _ := newClient(c.root.String())
	other.user = "userB"
	otherHost, _ := newClient("https://demo.invalid/else")
	otherHost.user = c.user
	pref := defaults()
	if pref.HistoryDays != 30 || pref.CacheGiB != 20 || pref.Intro != 30 || pref.AutoNext {
		t.Fatal(pref)
	}
	for _, days := range []int{6, 7, 180, 181} {
		v := pref
		v.HistoryDays = days
		if (v.validate() == nil) != (days >= 7 && days <= 180) {
			t.Fatal(days)
		}
	}
	s := stream{c: c, start: time.Now(), prefs: pref, log: newPlayLog(c, command{Title: "回放 · S02E01", ID: "episode"}, "version1")}
	proxied := videoRoute{ID: "n", Name: "测试代理", Proxy: true}
	s.accountDownload(proxied, 500000, 400000, 0)
	if err = s.saveHistory(command{Event: "Start"}); err != nil {
		t.Fatal(err)
	}
	s.accountDownload(videoRoute{Name: "直连"}, 200000, 200000, 0)
	s.stats.Reused = 80000
	for range 2 {
		if err = s.saveHistory(command{Event: "Stopped", WatchedMs: 10020, Position: 500000000, Duration: 900000000}); err != nil {
			t.Fatal(err)
		}
	}
	h, err := history(c, 0)
	if err != nil || h.Count != 1 || len(h.Rows) != 1 || len(h.Routes) != 2 || h.Routes[0].Name != proxied.Name || h.Routes[0].Bytes != 500000 || h.Received != 700000 || h.Proxied != 500000 || h.Reused != 80000 || h.WatchedMs != 10020 || h.Rows[0].PositionMs != 50000 {
		t.Fatalf("%+v %v", h, err)
	}
	for _, other := range []*client{other, otherHost} {
		if h, e := history(other, 0); e != nil || h.Count != 0 || len(h.Routes) != 0 {
			t.Fatal("history visible across users", e)
		}
	}
	db, e := openHistory()
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if _, err = db.Exec("UPDATE plays SET updated=?", time.Now().Add(-8*24*time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	pruneHistory(7)
	for _, table := range []string{"plays", "traffic"} {
		var n int
		if err = db.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil || n != 0 {
			t.Fatal("expired data", n, err)
		}
	}
	if _, err = os.Stat(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "LoserPlayer", "playback.sqlite3")); err != nil {
		t.Fatal(err)
	}
}
func TestMigratePlayerSettings(t *testing.T) {
	isolate(t)
	file, _ := settingsPath()
	os.MkdirAll(filepath.Dir(file), 0700)
	os.WriteFile(file, []byte("{\"MiB\":300,\"Speed\":1.2,\"Jump\":15}"), 0600)
	v, e := readSettings()
	if e != nil || v.CacheGiB != 20 || v.HistoryDays != 30 || v.Intro != 30 || v.Percent != 0 || v.Jump != 15 || v.AutoNext {
		t.Fatal(v, e)
	}
}
