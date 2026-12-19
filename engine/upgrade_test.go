package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLargeReplayAndLeases(t *testing.T) {
	const size = 96 * mib
	const capBytes = 64 * mib
	root := t.TempDir()
	key := digest("large")
	d := openVideo(root, key, capBytes)
	defer d.close()
	other := openVideo(root, digest("in use"), capBytes)
	if e := other.put(0, size, []byte{1}); e != nil {
		t.Fatal(e)
	}
	for i := int64(0); i < size; i += page {
		if e := d.put(i, size, []byte{1}); e != nil {
			break
		}
	}
	_, total := scanVideo(filepath.Join(root, videoFolder))
	if total > capBytes {
		t.Fatal("overbooked", total)
	}
	other.close()
	d.close()
	d = openVideo(root, key, capBytes)
	defer d.close()
	for i := int64(0); i < size; i += page {
		if e := d.put(i+page-1, size, []byte{byte((i / page) % 251)}); e != nil {
			t.Fatal(e)
		}
		d.lookup(i/page, size).data.add(i, i+page-1)
	}
	d.persist(size, "v", "")
	if !d.store.saved {
		t.Fatal("commit")
	}
	d.close()
	d = openVideo(root, key, capBytes)
	defer d.close()
	if _, ok := d.loadIndex(); !ok {
		t.Fatal("index lost")
	}
	var hits int
	for i := int64(0); i < size; i += page {
		var b [1]byte
		n, e := d.get(i+page-1, size, b[:])
		if e != nil {
			t.Fatal(e)
		}
		if n == 1 {
			hits += page
			if b[0] != byte((i/page)%251) {
				t.Fatal("incorrect hit", i)
			}
			continue
		}
		if e := d.put(i, size, []byte{17}); e != nil {
			t.Fatal(e)
		}
		if n, _ := d.get(i, size, b[:]); n != 1 || b[0] != 17 {
			t.Fatal("unreadable stage")
		}
	}
	if hits != capBytes-indexLimit || d.stage == nil || len(d.stage.slots) > 24*mib/page {
		t.Fatal("lost useful bytes", hits)
	}
	d.persist(size, "v", "")
	if st, e := d.file.Stat(); e != nil || st.Size() > capBytes {
		t.Fatal(st, e)
	}
}
func TestDynamicEdgeAndDirectCF(t *testing.T) {
	a := addEdgeSamples(nil, map[netip.Addr]bool{})
	b := addEdgeSamples(nil, map[netip.Addr]bool{})
	if len(a) < 4 || fmt.Sprint(a) == fmt.Sprint(b) {
		t.Fatal("static edge list")
	}
	for _, ip := range a {
		if !cfAddress(netip.MustParseAddr(ip)) {
			t.Fatal("outside allowlist")
		}
	}
	u, _ := serverURL("https://panel.invalid")
	cdn, _ := serverURL("https://cdn.invalid")
	p, e := buildPair(u, routeRules{Video: "direct", PageIP: a[0]}, &networkDB{}, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer p.close()
	l := p.selectLane(u, true)
	if l.transport(u) != l.pinned || l.transport(cdn) != l.normal || l.ip != a[0] {
		t.Fatal("pin scoping")
	}
	r := l.route
	r.Edge = l.ip
	if !strings.HasPrefix(r.label(), "直连-CF优选") || r.Proxy {
		t.Fatal(r)
	}
}
func TestLiveRouteCancellation(t *testing.T) {
	isolate(t)
	var calls atomic.Int32
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
			<-r.Context().Done()
			return
		}
		if r.Header.Get("Range") != "bytes=0-536870911" {
			t.Error("wrong range")
		}
		send(w, 0, mib-1, mib)
	}))
	t.Cleanup(srv.Close)
	s := openTestStream(t, srv.URL)
	s.policy.direct = storageCloud
	s.choices()
	before := s.c.network.active.Load()
	done := make(chan error, 1)
	go func() { _, e := s.readAt(make([]byte, 1000), 0); done <- e }()
	select {
	case <-started:
	case <-time.After(time.Second * 3):
		t.Fatal("not started")
	}
	if _, e := s.switchLane(1); e != nil {
		t.Fatal(e)
	}
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second * 3):
		t.Fatal("did not interrupt")
	}
	if s.snapshot().Selected != 1 || s.c.network.active.Load() != before || calls.Load() != 2 {
		t.Fatal(s.snapshot())
	}
}
func TestRememberAndQuota(t *testing.T) {
	isolate(t)
	c, _ := newClient("https://media.invalid")
	c.user = "alice"
	id := seriesID(c, "tv")
	v := defaults()
	v.QuotaGiB = 1
	s := stream{c: c, prefs: v, log: newPlayLog(c, command{ID: "1"}, "s1"), session: playback{series: id, Tracks: []track{{Type: "Audio", Index: 1, Language: "eng", Channels: 6}, {Type: "Subtitle", Language: "chi", Index: 7, IsExternal: true, DeliveryUrl: "never-store"}}}}
	a, b := 1, 7
	s.accountDownload(videoRoute{Proxy: true, Name: "node"}, mib, 0, 0)
	for range 2 {
		if e := s.saveHistory(command{Event: "Stopped", Audio: &a, Subtitle: &b, SubDelay: -.3, AudioDelay: .1, PickedAudio: true, PickedSubtitle: true}); e != nil {
			t.Fatal(e)
		}
	}
	pref, used := preferences(c, id, 1)
	if used != mib || pref.SubDelay != -.3 || pref.AudioDelay != .1 {
		t.Fatal(pref, used)
	}
	tracks := []track{{Type: "Subtitle", Index: 4, Language: "chi"}, {Type: "Subtitle", Index: 5, Language: "chi", IsExternal: true}, {Type: "Audio", Index: 9, Language: "eng", Channels: 2}, {Type: "Audio", Index: 11, Language: "eng", Channels: 6}}
	if *pref.Audio.match(tracks, "audio") != 11 || *pref.Subtitle.match(tracks, "subtitle") != 5 {
		t.Fatal(pref)
	}
	c.user = "bob"
	if p, n := preferences(c, seriesID(c, "tv"), 1); p.Audio != nil || n != 0 {
		t.Fatal("crossed user")
	}
}
func TestDefaultUpgradeAndKeyboard(t *testing.T) {
	isolate(t)
	p, _ := settingsPath()
	os.MkdirAll(filepath.Dir(p), 0700)
	for _, v := range []struct {
		cfg  string
		want float64
	}{{"{\"Percent\":30}", 20}, {"{\"Percent\":30,\"MiB\":8}", 30}, {"{\"Percent\":30,\"Revision\":7}", 30}} {
		if e := os.WriteFile(p, []byte(v.cfg), 0600); e != nil {
			t.Fatal(e)
		}
		cfg, e := readSettings()
		if e != nil || cfg.Percent != v.want {
			t.Fatal(cfg, e)
		}
	}
	if checkKeys("space,left,right,F,o,e") != nil || checkKeys("space,left,right,F,f,e") == nil || checkKeys("q,left,right,f,o,e") == nil {
		t.Fatal("keyboard conflicts")
	}
}

// Use sparse markers only. Opt in on a volume that supports 20 GiB files.
func TestLargeMovieRing(t *testing.T) {
	const size int64 = 30 << 30
	const capBytes int64 = 20 << 30
	pref := defaults()
	if os.Getenv("LP_TEST_BIG_MOVIE") != "1" {
		t.Skip("optional sparse 30 GiB movie")
	}
	dir := t.TempDir()
	key := digest("sparse-test")
	d := openVideo(dir, key, capBytes)
	if d.file == nil {
		t.Fatal("temp dir unavailable")
	}
	defer d.close()
	p := d.fit(pref.plan(size, 7200*10000000, 0))
	t.Logf("plan=%d MiB limit=%d MiB slots=%d forwardCapMiB=%d", p.Bytes/mib, capBytes/mib, d.count, d.budget/mib)
	if p.Bytes != 6<<30 {
		t.Fatal(p)
	}
	for off := int64(0); off < size; off += page {
		// A sparse synthetic page has zeros up to the final byte. Use the
		// production allocator and slot selector, without downloading a movie.
		if err := d.put(off+page-1, size, []byte{byte((off / page) % 251)}); err != nil {
			t.Fatal(off, err)
		}
		d.slots[d.slot(off/page, size)].data.add(off, off+page-1)
	}
	d.persist(size, "etag", "")
	stat, e := d.file.Stat()
	if e != nil || !d.store.saved || stat.Size() > capBytes {
		t.Fatal(stat, e)
	}
	t.Logf("file length %d bytes", stat.Size())
	d.close()
	other := openVideo(dir, key, capBytes)
	defer other.close()
	idx, ok := other.loadIndex()
	if !ok {
		t.Fatal("cannot reopen")
	}
	for _, r := range idx.Runs {
		t.Logf("retained logical MiB=[%d,%d) physical MiB=%d", r[0]/mib, r[1]/mib, r[2]/mib)
	}
	var kept, skipped int64
	for off := int64(0); off < size; off += page {
		var b [1]byte
		n, e := other.get(off+page-1, size, b[:])
		if e != nil {
			t.Fatal(e)
		}
		if n > 0 {
			if b[0] != byte((off/page)%251) || (off >= 4*mib && off < 10248*mib) {
				t.Fatal(off, n, b[0])
			}
			kept += page
		} else {
			skipped += page
		}
	}
	t.Logf("kept=%d MiB missed=%d MiB", kept/mib, skipped/mib)
	if kept != 20476*mib {
		t.Fatal(kept)
	}

	var hits, misses int64
	for off := int64(0); off < size; off += page {
		var b [1]byte
		n, e := other.get(off+page-1, size, b[:])
		if e != nil {
			t.Fatal(e)
		}
		if n > 0 {
			if b[0] != byte((off/page)%251) {
				t.Fatal(off, n, b[0])
			}
			hits += page
		} else {
			misses += page
			if err := other.put(off+page-1, size, []byte{byte((off / page) % 251)}); err != nil {
				t.Fatal(off, err)
			}
			other.lookup(off/page, size).data.add(off, off+page-1)
		}
	}
	if hits != kept {
		t.Fatal(hits, kept)
	}
	t.Logf("replay in order: actually hits=%d MiB, misses=%d MiB", hits/mib, misses/mib)
}

func TestReplayStillAuthorizes(t *testing.T) {
	isolate(t)
	prefs := defaults()
	prefs.Directory = t.TempDir()
	if _, e := saveSettings(prefs); e != nil {
		t.Fatal(e)
	}
	var auth, video atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/PlaybackInfo") {
			if auth.Add(1) == 3 {
				w.WriteHeader(403)
				return
			}
			fmt.Fprint(w, `{"PlaySessionId":"p","MediaSources":[{"Id":"v1","DirectStreamUrl":"/stream","Container":"mp4","Size":1048576}]}`)
			return
		}
		video.Add(1)
		w.Header().Set("ETag", "verified")
		send(w, 0, mib-1, mib)
	}))
	t.Cleanup(srv.Close)
	c, e := newClient(srv.URL)
	if e != nil {
		t.Fatal(e)
	}
	c.loginID = 99
	c.user = "alice"
	q := command{ID: "item", Source: "v1"}
	for i := 0; i < 2; i++ {
		p, e := c.play(q)
		if e != nil {
			t.Fatal(e)
		}
		s := lookup(p.(playback).Key)
		assertRead(t, s, 0, 32000)
		if i == 1 && (s.snapshot().Requests != 0 || s.snapshot().Reused != 32000) {
			t.Fatal(s.snapshot())
		}
		live.Delete(s.session.Key)
		s.close()
		q.Position = 1e7
	}
	if _, e = c.play(q); e == nil || auth.Load() != 3 || video.Load() != 1 {
		t.Fatal(e, auth.Load(), video.Load())
	}
}
func TestNextWarmIsReadOnly(t *testing.T) {
	isolate(t)
	var info, sub atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("write during prefetch")
		}
		switch r.URL.Path {
		case "/emby/Users/abc/Items/e":
			info.Add(1)
			fmt.Fprint(w, `{"Id":"e","SeriesId":"tv","Type":"Episode","MediaSources":[{"Id":"v1","MediaStreams":[{"Type":"Subtitle","Codec":"srt","Language":"chi","Index":4,"IsExternal":true,"DeliveryUrl":"/sub.srt"}]}]}`)
		case "/sub.srt":
			sub.Add(1)
			fmt.Fprint(w, "1\\n00:00:00,000 --> 00:00:01,000\\nOK")
		default:
			t.Error("unexpected request", r.URL.Path)
			w.WriteHeader(400)
		}
	}))
	defer srv.Close()
	c, _ := newClient(srv.URL)
	c.user = "abc"
	if ok, e := c.warmEpisode(command{ID: "e", Series: "tv"}); e != nil || ok != true {
		t.Fatal(ok, e)
	}
	c.pages.reset()
	if _, e := c.detail("e"); e != nil {
		t.Fatal(e)
	}
	if b := c.next.take("e", "v1", 4); len(b) == 0 || info.Load() != 1 || sub.Load() != 1 {
		t.Fatal(len(b), info.Load(), sub.Load())
	}
}

func TestQuotaMigrationBeforeExpiry(t *testing.T) {
	isolate(t)
	c, _ := newClient("https://media.invalid")
	c.user = "viewer"
	db, e := openHistory()
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	_, e = db.Exec("INSERT INTO plays VALUES('id',?,'item','title',?,?,0,0,0,900,900,0,1)", ownerID(c), time.Now().Unix(), time.Now().Unix())
	if e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec("PRAGMA user_version=0"); e != nil {
		t.Fatal(e)
	}
	db.Close()
	db, e = openHistory()
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if monthly(db, ownerID(c)) != 900 {
		t.Fatal("old history not counted")
	}
	if _, e = db.Exec("UPDATE plays SET updated=1"); e != nil {
		t.Fatal(e)
	}
	if e = expire(db, 7); e != nil || monthly(db, ownerID(c)) != 900 {
		t.Fatal("short retention lost aggregate")
	}
}
func TestDirectCFHistory(t *testing.T) {
	isolate(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { send(w, 0, mib-1, mib) }))
	t.Cleanup(srv.Close)
	s := openTestStream(t, srv.URL)
	s.c.user = "viewer"
	s.prefs = defaults()
	s.log = newPlayLog(s.c, command{ID: "tv"}, "v")
	p, e := buildPair(s.c.root, routeRules{Video: "direct", PageIP: "104.16.0.1"}, &networkDB{}, nil)
	if e != nil {
		t.Fatal(e)
	}
	// Keep the real mux, selected transport and accounting. Use loopback for TCP.
	p.video.pinned.DialContext = baseTransport().DialContext
	s.c.network.install(p)
	assertRead(t, s, 0, 1000)
	if e := s.saveHistory(command{Event: "Stopped"}); e != nil {
		t.Fatal(e)
	}
	h, e := history(s.c, 0)
	if e != nil || len(h.Rows) != 1 || !strings.Contains(h.Rows[0].Route, "直连-CF优选") || len(h.Routes) != 1 || h.Routes[0].Proxy || h.Proxied != 0 || h.Routes[0].Name != "直连-CF优选 · 104.16.0.1" {
		t.Fatal(h, e)
	}
}
func TestBoundedCompatibility(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") == "bytes=0-536870911" {
			w.Header().Set("Content-Range", "bytes */1048576")
			w.WriteHeader(416)
			return
		}
		if r.Header.Get("Range") != "bytes=0-33554431" {
			t.Error("bad fallback", r.Header.Get("Range"))
		}
		send(w, 0, mib-1, mib)
	}))
	t.Cleanup(srv.Close)
	s := openTestStream(t, srv.URL)
	s.policy.direct = storageCloud
	assertRead(t, s, 0, 8192)
	if s.snapshot().Requests != 2 || !s.bounded {
		t.Fatal(s.snapshot())
	}
}
