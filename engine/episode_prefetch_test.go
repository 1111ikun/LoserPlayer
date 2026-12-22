package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const episodeTestSize = 21*mib + 137

func episodeSource(id string) source {
	return source{Id: "v", ItemId: id, Size: episodeTestSize, Bitrate: 5000000, Container: "mkv", Protocol: "File", SupportsDirectStream: true, RunTimeTicks: 600e7, DirectStreamUrl: "/media/" + id}
}
func episodeCommand(c *client, id string) command {
	return command{DiskNext: true, LoginID: c.loginID, Series: id[:1], ID: id, Source: "v"}
}

func waitEpisode(t *testing.T, s *stream) metrics {
	t.Helper()
	w := &s.c.episode
	w.Lock()
	j := w.current
	w.Unlock()
	if j != nil {
		select {
		case <-j.done:
		case <-time.After(6 * time.Second):
			t.Fatal("prefetch did not finish")
		}
	}
	return s.snapshot()
}

func episodeClient(t *testing.T, mode string, downloads *atomic.Int32, allow func(string, bool) bool) (*client, settings) {
	t.Helper()
	remote := mode == "mg" || mode == "redirect" || mode == "cloud" || mode == "full" ||
		mode == "cloud-redirect" || mode == "cloud-legacy" || mode == "remote-emby"
	cloud := strings.HasPrefix(mode, "cloud") || mode == "full"
	media := func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/media/")
		if strings.HasSuffix(id, "2") {
			downloads.Add(1)
		}
		if remote {
			if r.Header.Get("X-Emby-Token") != "" || r.Header.Get("X-Emby-Authorization") != "" {
				t.Error("panel credentials sent to node")
			}
			if cloud {
				w.Header().Set("X-MediaStation-Storage", "cloud")
				if mode == "full" {
					w.Header().Set("X-MediaStation-VFS-Cache", "full")
				}
			} else if mode != "remote-emby" {
				w.Header().Set("X-MediaStation-Storage", "local")
			}
			w.Header().Set("ETag", "stable")
		}
		var a, b int64
		if _, err := readTestRange(r.Header.Get("Range"), &a, &b); err != nil {
			t.Error(err)
			return
		}
		if strings.HasSuffix(id, "2") && a == 0 && b != 8*mib-1 && b != 4095 {
			t.Errorf("unexpected first range end %d", b)
		}
		if strings.HasSuffix(id, "2") && a == episodeTestSize-2*mib && b != episodeTestSize-1 {
			t.Error("unbounded index range", r.Header.Get("Range"))
		}
		send(w, a, min(b, episodeTestSize-1), episodeTestSize)
	}
	node := httptest.NewServer(http.HandlerFunc(media))
	t.Cleanup(node.Close)
	c := startupClient(t, defaults(), func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != "sample" {
			t.Error("missing panel auth")
		}
		p := r.URL.Path
		enc := json.NewEncoder(w)
		switch {
		case strings.HasPrefix(p, "/emby/Shows/"):
			series := strings.Split(p, "/")[3]
			page := itemPage{TotalRecordCount: 3}
			for i, id := range []string{series + "1", series + "2", series + "3"} {
				page.Items = append(page.Items, item{Id: id, Type: "Episode", SeriesId: series, ParentIndexNumber: 1, IndexNumber: i + 1})
			}
			enc.Encode(page)
		case strings.HasPrefix(p, "/media/"):
			media(w, r)
		case strings.HasPrefix(p, "/entry/"):
			location := node.URL + "/media/" + filepath.Base(p)
			switch mode {
			case "cloud-redirect":
				w.Header().Set("X-MediaStation-Playback-Path", "stream-node-secondary-failover")
			case "cloud-legacy":
				location += "?lp_route=legacy-cloud"
			case "redirect":
				w.Header().Set("X-MediaStation-Playback-Path", "stream-node-primary")
			}
			http.Redirect(w, r, location, 302)
		case strings.HasPrefix(p, "/emby/Users/u/Items/"), strings.HasSuffix(p, "/PlaybackInfo"):
			play := strings.HasSuffix(p, "/PlaybackInfo")
			id := filepath.Base(strings.TrimSuffix(p, "/PlaybackInfo"))
			src := episodeSource(id)
			if remote {
				src.Protocol, src.IsRemote, src.Size = "Http", true, 73
				if play && mode == "mg" {
					src.MediaStationRoute = "primary"
					src.DirectStreamUrl = node.URL + "/media/" + id + "?sig=local"
				}
				if play && (mode == "cloud" || mode == "full") {
					src.MediaStationRoute = "secondary"
					src.DirectStreamUrl = node.URL + "/media/" + id + "?sig=cloud"
				} else if play && mode != "mg" {
					src.DirectStreamUrl = "/entry/" + id
				}
			}
			if play {
				var params struct{ IsPlayback bool }
				json.NewDecoder(r.Body).Decode(&params)
				if !allow(id, params.IsPlayback) {
					http.Error(w, "unavailable", 503)
					return
				}
				enc.Encode(info{PlaySessionId: "session", MediaSources: []source{src}})
				return
			}
			it := item{Id: id, Type: "Episode", SeriesId: id[:1], MediaSources: []source{src}}
			switch mode {
			case "resume":
				it.UserData.PlaybackPositionTicks = 100
			case "another":
				it.SeriesId = "C"
			case "versions":
				it.MediaSources = append(it.MediaSources, source{Id: "other"})
			}
			enc.Encode(it)
		default:
			t.Errorf("unexpected request %s", p)
			w.WriteHeader(404)
		}
	})
	v, err := readSettings()
	if err != nil {
		t.Fatal(err)
	}
	v.CacheMode, v.PreloadNext, v.AutoNext = "smart", true, false
	if _, err = saveSettings(v); err != nil {
		t.Fatal(err)
	}
	return c, v
}

func TestEpisodeColdStart(t *testing.T) {
	for _, mode := range []string{"emby", "mg", "redirect", "cloud", "full", "cloud-redirect", "cloud-legacy", "remote-emby"} {
		t.Run(mode, func(t *testing.T) {
			var gets, grants atomic.Int32
			release := make(chan struct{})
			authorized := make(chan struct{})
			c, v := episodeClient(t, mode, &gets, func(id string, play bool) bool {
				if id == "A2" {
					switch grants.Add(1) {
					case 1:
						if play != (mode != "emby") {
							t.Errorf("unexpected IsPlayback=%t", play)
						}
					case 2:
						if !play {
							t.Error("missing fresh authorization")
						}
						close(authorized)
						select {
						case <-release:
						case <-time.After(4 * time.Second):
							t.Error("cached reads waited for PlaybackInfo")
						}
					}
				}
				return true
			})
			s := startTestVideo(t, c, episodeCommand(c, "A1"))
			if (strings.HasPrefix(mode, "cloud") || mode == "full") && (s.session.QuickStart || s.policy.kind.adaptive()) {
				t.Fatal("cloud playback lost its normal range policy")
			}
			if !s.session.PreloadNext || s.session.AutoNext {
				t.Fatal("must work without autoplay")
			}
			q := command{Op: "stats", Key: s.session.Key, Ready: true, NextID: "A2", Duration: 1001, Position: 700}
			for _, flag := range []string{"below", "paused", "seeking", "metered", "notReady", "missing"} {
				x := q
				if flag != "below" {
					x.Position = 701
				}
				x.Paused = flag == "paused"
				x.Seeking = flag == "seeking"
				x.Metered = flag == "metered"
				x.Ready = flag != "notReady"
				if flag == "missing" {
					x.NextID = ""
				}
				if _, err := dispatch(x); err != nil {
					t.Fatal(err)
				}
				if s.snapshot().NextState != "" {
					t.Fatalf("started at %s", flag)
				}
			}
			q.Duration, q.Position = 1000, 700
			for range 5 {
				if _, err := dispatch(q); err != nil {
					t.Fatal(err)
				}
			}
			m := waitEpisode(t, s)
			s.episodeProgress(q)
			if m.NextState != "已缓存" || m.NextBytes != 10*mib || gets.Load() != 2 || grants.Load() != 1 {
				t.Fatalf("preparation %q %d bytes, %d GETs %d grants", m.NextState, m.NextBytes, gets.Load(), grants.Load())
			}
			s.close()
			c.cancel()
			cache := filepath.Join(v.Directory, videoFolder)
			if _, err := os.Stat(filepath.Join(cache, episodeSlot)); err != nil {
				t.Fatal(err)
			}
			fresh, err := newClient(c.root.String())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(fresh.cancel)
			fresh.user, fresh.loginID, fresh.token, fresh.device = "u", 91, "sample", "other"
			if _, err = fresh.detail("A2"); err != nil {
				t.Fatal(err)
			}
			next := startTestVideo(t, fresh, episodeCommand(fresh, "A2"))
			select {
			case <-authorized:
			case <-time.After(2 * time.Second):
				t.Fatal("playback never reauthorized")
			}
			if !next.session.Preloaded || !next.session.LocalStart || !next.snapshot().Checking {
				t.Fatal("expected immediate provisional start")
			}
			assertRead(t, next, 0, 512<<10)
			assertRead(t, next, 7*mib, 4096)
			assertRead(t, next, episodeTestSize-4096, 4096)
			if gets.Load() != 2 || next.snapshot().Received != 0 {
				t.Fatal("unexpected media read before validation")
			}
			close(release)
			if err = next.awaitCheck(); err != nil {
				t.Fatal(err)
			}
			if _, err = os.Stat(filepath.Join(cache, episodeSlot)); !os.IsNotExist(err) {
				t.Fatal("slot was not consumed")
			}
			if gets.Load() != 3 || grants.Load() != 2 || next.snapshot().Received != 4096 {
				t.Fatal("unexpected version check")
			}
			assertRead(t, next, 9*mib, 4096)
		})
	}
}

func TestEpisodeReplaceOnSuccess(t *testing.T) {
	var gets atomic.Int32
	var fail atomic.Bool
	c, v := episodeClient(t, "emby", &gets, func(id string, _ bool) bool { return id != "B2" || !fail.Load() })
	dir := filepath.Join(v.Directory, videoFolder)
	match := func(id string) bool {
		return episodeMatch(dir, episodeKey(c, episodeCommand(c, id), episodeSource(id)), episodeTestSize)
	}
	play := func(id string) *stream { return startTestVideo(t, c, episodeCommand(c, id)) }
	at := func(s *stream, id string, pos int64) metrics {
		s.episodeProgress(command{NextID: id, Ready: true, Duration: 100, Position: pos})
		return waitEpisode(t, s)
	}
	a := play("A1")
	if at(a, "A2", 70).NextState != "已缓存" || !match("A2") {
		t.Fatal("no initial A2")
	}
	a.close()
	if at(a, "A2", 90).NextBytes != 10*mib {
		t.Fatal("unexpected late update")
	}
	b := play("B1")
	if at(b, "B2", 69).NextState != "" || !match("A2") {
		t.Fatal("replaced before threshold")
	}
	fail.Store(true)
	if at(b, "B2", 70).NextState == "已缓存" || !match("A2") {
		t.Fatal("failed B2 must not replace A2")
	}
	b.close()
	fail.Store(false)
	b = play("B1")
	if at(b, "B2", 70).NextState != "已缓存" || !match("B2") || match("A2") {
		t.Fatal("expected B2 to replace A2")
	}
	b.close()
	if gets.Load() != 4 {
		t.Fatal("unexpected media request count", gets.Load())
	}
	for _, id := range []string{"A1", "B1"} {
		if _, e := os.Stat(filepath.Join(dir, videoKey(c, episodeCommand(c, id), episodeSource(id))+".lpvideo")); e != nil {
			t.Fatal("ordinary cache was removed", id)
		}
	}
	if _, e := os.Stat(filepath.Join(dir, episodePart)); !os.IsNotExist(e) {
		t.Fatal("leftover staging file")
	}
	q := episodeCommand(c, "B2")
	q.Position = 10
	if c.promoteEpisode(v.Directory, q, episodeSource("B2")) {
		t.Fatal("resume consumed episode")
	}
	q.Position = 0
	src := episodeSource("B2")
	src.ETag = "changed"
	if c.promoteEpisode(v.Directory, q, src) {
		t.Fatal("stale episode")
	}
	oldUser := c.user
	c.user = "another"
	if c.promoteEpisode(v.Directory, q, episodeSource("B2")) {
		t.Fatal("cross-account hit")
	}
	c.user = oldUser
	if !match("B2") {
		t.Fatal("miss must preserve the slot")
	}
	if _, err := clearCache(); err != nil || match("B2") || videoUsage(v) != 0 {
		t.Fatal("clear cache missed files", err)
	}
}

func TestEpisodeSkips(t *testing.T) {
	for _, mode := range []string{"another", "resume", "versions", "wrong", "metered", "memory", "disabled", "legacy", "movie"} {
		t.Run(mode, func(t *testing.T) {
			var gets atomic.Int32
			c, v := episodeClient(t, mode, &gets, func(id string, _ bool) bool {
				if id != "A1" {
					t.Errorf("unnecessary grant for %s", id)
				}
				return true
			})
			q := episodeCommand(c, "A1")
			switch mode {
			case "disabled":
				v.PreloadNext = false
			case "memory":
				v.CacheMode = "memory"
			case "legacy":
				q.DiskNext = false
			case "movie":
				q.Series = ""
			case "metered":
				q.Constrained = true
			}
			if _, err := saveSettings(v); err != nil {
				t.Fatal(err)
			}
			s := startTestVideo(t, c, q)
			next := "A2"
			if mode == "wrong" {
				next = "A3"
			}
			s.episodeProgress(command{NextID: next, Ready: true, Duration: 10, Position: 8})
			if m := waitEpisode(t, s); m.NextBytes != 0 || gets.Load() != 0 || m.NextState == "已缓存" {
				t.Fatalf("unexpected media for %s", mode)
			}
		})
	}
}
func TestEpisodeSizingAndOrder(t *testing.T) {
	for _, tc := range []struct {
		src source
		mib int64
	}{
		{source{}, 12}, {source{Bitrate: 1000000}, 8}, {source{Bitrate: 12000000}, 12},
		{source{Bitrate: 1, Size: 200 * mib, RunTimeTicks: 100e7}, 16}, {source{Bitrate: 1 << 62}, 32},
	} {
		if n := episodeHead(tc.src); n != tc.mib*mib {
			t.Errorf("got %d want %d MiB", n, tc.mib)
		}
	}
	rows := []episodeRef{{Id: "special", IndexNumber: 1}, {Id: "a", ParentIndexNumber: 1, IndexNumber: 1},
		{Id: "alt", ParentIndexNumber: 1, IndexNumber: 1}, {Id: "b", ParentIndexNumber: 1, IndexNumber: 2}, {Id: "c", ParentIndexNumber: 2, IndexNumber: 1}}
	for id, want := range map[string]string{"special": "", "a": "b", "alt": "b", "b": "c", "c": "", "absent": ""} {
		if got := followingEpisode(rows, id); got != want {
			t.Errorf("next(%s)=%s, want %s", id, got, want)
		}
	}
}

func TestEpisodeStagingAndBudget(t *testing.T) {
	v := defaults()
	v.Directory, v.CacheMode, v.CacheMiB = t.TempDir(), "manual", 160
	dir := filepath.Join(v.Directory, videoFolder)
	slot := filepath.Join(dir, episodeSlot)
	write := func(key string) disk {
		d := reserveEpisode(v.Directory, key, v, 10*mib)
		if d.file == nil {
			t.Fatal("no slot for", key)
		}
		if err := d.put(0, episodeTestSize, make([]byte, 8*mib)); err != nil {
			t.Fatal(err)
		}
		if err := d.put(episodeTestSize-2*mib, episodeTestSize, make([]byte, 2*mib)); err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := write("A")
	if !d.commitEpisode(context.Background(), episodeTestSize, "", "") {
		t.Fatal("not committed")
	}
	d = write("B")
	if other := reserveEpisode(v.Directory, "C", v, mib); other.file != nil {
		other.abortEpisode()
		t.Fatal("simultaneous writers")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if d.commitEpisode(ctx, episodeTestSize, "", "") {
		t.Fatal("cancelled write committed")
	}
	d.abortEpisode()
	if !episodeMatch(dir, "A", episodeTestSize) {
		t.Fatal("previous slot lost")
	}
	if _, e := os.Stat(filepath.Join(dir, episodePart)); !os.IsNotExist(e) {
		t.Fatal("uncommitted file was not removed")
	}

	// A long video fills its ring on a small device. Reserving the largest
	// next episode must still fit alongside the previous slot.
	normal := v.openPlaybackCache(v.Directory, digest("B1"), true)
	defer normal.close()
	for i := int64(0); i < normal.count*2; i++ {
		if err := normal.put(i*page, 20<<30, []byte{1}); err != nil {
			t.Fatalf("ring exhausted at page %d: %v", i, err)
		}
	}
	d = reserveEpisode(v.Directory, "B", v, maxEpisodeHead+maxEpisodeTail)
	if d.file == nil {
		t.Fatal("no room left in long episode")
	}
	if videoUsage(v) > v.videoLimit() {
		t.Fatal("quota exceeded")
	}
	d.abortEpisode()
	if err := os.Truncate(slot, 80); err != nil {
		t.Fatal(err)
	}
	if episodeMatch(dir, "A", episodeTestSize) {
		t.Fatal("damaged index accepted")
	}
	d = write("B")
	if !d.commitEpisode(context.Background(), episodeTestSize, "", "") || !episodeMatch(dir, "B", episodeTestSize) {
		t.Fatal("failed to replace damaged slot")
	}
	v.CacheMiB = 64
	if d = reserveEpisode(v.Directory, "C", v, 16*mib); d.file != nil {
		d.abortEpisode()
		t.Fatal("exceeded reduced quota")
	}
	clearEpisode(v.Directory)
	if _, e := os.Stat(normal.file.Name()); e != nil {
		t.Fatal("clearing episode deleted a playing video")
	}
}

func TestEpisodeCancelWhileGrantPending(t *testing.T) {
	var gets atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	c, v := episodeClient(t, "emby", &gets, func(id string, _ bool) bool {
		if id == "A2" {
			close(started)
			<-release
		}
		return true
	})
	defer close(release)
	a := startTestVideo(t, c, episodeCommand(c, "A1"))
	q := command{Ready: true, NextID: "A2", Duration: 10, Position: 7}
	a.episodeProgress(q)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("no speculative grant")
	}
	q.Paused = true
	a.episodeProgress(q)
	if m := waitEpisode(t, a); m.NextState != "" || m.NextBytes != 0 || gets.Load() != 0 {
		t.Fatal("pause did not cancel")
	}
	if _, err := os.Stat(filepath.Join(v.Directory, videoFolder, episodeSlot)); !os.IsNotExist(err) {
		t.Fatal("cancelled job exposed a slot")
	}
}

func TestCloudEpisodeImmediatePlay(t *testing.T) {
	var gets, grants atomic.Int32
	c, _ := episodeClient(t, "cloud", &gets, func(id string, play bool) bool {
		if id == "A2" {
			grants.Add(1)
			if !play {
				t.Error("MG grant missing IsPlayback")
			}
		}
		return true
	})
	first := startTestVideo(t, c, episodeCommand(c, "A1"))
	first.episodeProgress(command{Ready: true, Duration: 10, Position: 7, NextID: "A2"})
	if m := waitEpisode(t, first); m.NextBytes != 10*mib || gets.Load() != 2 {
		t.Fatalf("first download: %d bytes %d requests", m.NextBytes, gets.Load())
	}
	first.close()
	if _, err := c.detail("A2"); err != nil {
		t.Fatal(err)
	}
	next := startTestVideo(t, c, episodeCommand(c, "A2"))
	if !next.session.Preloaded || !next.session.PreloadNext {
		t.Fatal("cache hit must remain eligible for the following episode")
	}
	if err := next.awaitCheck(); err != nil {
		t.Fatal(err)
	}
	assertRead(t, next, 0, 1*mib)
	if grants.Load() != 2 || gets.Load() != 2 || next.snapshot().Received != 0 {
		t.Fatal("immediate transition should reauthorize but reuse the validated file header")
	}
}
