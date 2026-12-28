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
	s.session.item = "episode"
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
	short, e := historyRange(c, 0, 7)
	if e != nil || short.Count != 1 || len(short.Daily) != 7 || short.Daily[6].WatchedMs != 10020 || short.Rows[0].Item != "episode" {
		t.Fatal(short, e)
	}
	if _, err = db.Exec("UPDATE plays SET started=?", time.Now().AddDate(0, 0, -8).Unix()); err != nil {
		t.Fatal(err)
	}
	short, e = historyRange(c, 20, 7)
	if e != nil || short.Count != 0 || short.Offset != 0 || len(short.Rows)+len(short.Routes) != 0 || short.Received != 0 {
		t.Fatal(short, e)
	}
	long, e := historyRange(c, 0, 30)
	if e != nil || long.Count != 1 || len(long.Daily) != 30 || long.Daily[21].WatchedMs != long.WatchedMs || long.Proxied != 500000 {
		t.Fatal(long, e)
	}
	if _, err = db.Exec("UPDATE plays SET updated=?", time.Now().Add(-8*24*time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	pruneHistory(7)
	for _, table := range []string{"plays", "traffic", "play_art"} {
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

func TestUnsentPositionIsScopedAndNeverOverridesServer(t *testing.T) {
	isolate(t)
	c, err := newClient("https://demo.invalid/sub")
	if err != nil {
		t.Fatal(err)
	}
	c.user = "alice"
	c.loginID = 11
	defer c.cancel()
	start := func(pos int64) *stream {
		q := command{ID: "episode", Title: "demo", Duration: 2000000000, Position: pos, Event: "Start"}
		s := &stream{c: c, prefs: defaults(), log: newPlayLog(c, q, "v1"), session: playback{item: q.ID}}
		if err := s.saveHistory(q); err != nil {
			t.Fatal(err)
		}
		return s
	}
	prior := start(300000000)
	if err := prior.setSyncResult(true); err != nil {
		t.Fatal(err)
	}
	check := func(want int64) {
		t.Helper()
		rows := []item{{Id: "episode", MediaSources: []source{{Id: "v2"}, {Id: "v1"}}}, {Id: "episode2"}}
		rows[0].UserData.PlaybackPositionTicks = 950000000
		c.localPositions(rows)
		if (c.user == "alice" && rows[0].ResumeSourceId != "v1") || (c.user != "alice" && rows[0].ResumeSourceId != "") {
			t.Fatal("wrong edition or account", rows[0].ResumeSourceId)
		}
		if rows[0].LocalPositionTicks != want || rows[0].UserData.PlaybackPositionTicks != 950000000 || rows[1].LocalPositionTicks != 0 {
			t.Fatal(rows)
		}
	}
	check(300000000)
	c.user = "bob"
	check(0)
	c.user = "alice"
	newer := start(500000000)
	if err := newer.setSyncResult(false); err != nil {
		t.Fatal(err)
	}
	if err := prior.setSyncResult(true); err != nil {
		t.Fatal(err)
	}
	check(0)
	if err := newer.setSyncResult(true); err != nil {
		t.Fatal(err)
	}
	check(500000000)
	c.clearPending("episode")
	check(0)
}
