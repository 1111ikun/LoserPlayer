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
	mg := strings.HasPrefix(mode, "mg")
	remote := mg || mode == "redirect" || mode == "cloud" || mode == "full" ||
		mode == "cloud-redirect" || mode == "cloud-legacy" || mode == "remote-emby"
	cloud := strings.HasPrefix(mode, "cloud") || mode == "full"
	media := func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/media/")
		if strings.HasSuffix(id, "2") {
			downloads.Add(1)
			if mode == "pending" {
				select {
				case <-r.Context().Done():
				case <-time.After(5 * time.Second):
					t.Error("clear did not cancel media GET")
				}
				return
			}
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
		case strings.HasPrefix(p, "/emby/Sessions/Playing"):
			enc.Encode(true)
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
				if play && mg {
					src.MediaStationRoute = "primary"
					src.DirectStreamUrl = node.URL + "/media/" + id + "?sig=local"
				}
				if play && (mode == "cloud" || mode == "full") {
					src.MediaStationRoute = "secondary"
					src.DirectStreamUrl = node.URL + "/media/" + id + "?sig=cloud"
				} else if play && !mg {
					src.DirectStreamUrl = "/entry/" + id
				}
			}
			sources := []source{src}
			if strings.HasSuffix(mode, "versions") || strings.HasSuffix(mode, "fallback") {
				src.Name = "1080p WEB-DL"
				src.MediaStreams = []track{{Type: "Video", Width: 1920, Height: 800, Codec: "h264"}}
				high := src
				high.Id, high.Name, high.ItemId = id+"-4k", "2160p HDR", id+"-alternate"
				high.MediaStreams = []track{{Type: "Video", Width: 3840, Height: 2160, Codec: "hevc"}}
				if id == "A2" {
					src.Id = "different-1080"
				}
				sources = []source{high, src}
				if id == "A2" && strings.HasSuffix(mode, "fallback") {
					sources = sources[:1]
				}
			}
			if play {
				var params struct {
					IsPlayback    bool
					MediaSourceId string
				}
				json.NewDecoder(r.Body).Decode(&params)
				if !allow(id, params.IsPlayback) {
					http.Error(w, "unavailable", 503)
					return
				}
				if id == "A2" && strings.HasSuffix(mode, "versions") && params.MediaSourceId != "different-1080" {
					t.Errorf("asked for %s instead of matching 1080p", params.MediaSourceId)
				}
				enc.Encode(info{PlaySessionId: "session", MediaSources: sources})
				return
			}
			it := item{Id: id, Type: "Episode", SeriesId: id[:1], MediaSources: sources}
			switch mode {
			case "alias":
				it.ParentIndexNumber, it.IndexNumber = 1, 1
			case "resume":
				it.UserData.PlaybackPositionTicks = 100
			case "another":
				it.SeriesId = "C"
			case "missing-sources":
				it.MediaSources = nil
			case "played":
				it.UserData.Played = true
				it.UserData.PlaybackPositionTicks = 12345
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
			cache := filepath.Join(v.Directory, episodeFolder)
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
	dir := filepath.Join(v.Directory, episodeFolder)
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
		if _, e := os.Stat(filepath.Join(v.Directory, videoFolder, videoKey(c, episodeCommand(c, id), episodeSource(id))+".lpvideo")); e != nil {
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
	for _, mode := range []string{"another", "resume", "wrong", "metered", "memory", "disabled", "legacy", "movie"} {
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
	dir := filepath.Join(v.Directory, episodeFolder)
	slot := filepath.Join(dir, episodeSlot)
	write := func(key string) disk {
		d := reserveEpisode(v.Directory, key, 10*mib)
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
	if other := reserveEpisode(v.Directory, "C", mib); other.file != nil {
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
	normal := v.openCache(v.Directory, digest("B1"))
	defer normal.close()
	for i := int64(0); i < normal.count*2; i++ {
		if err := normal.put(i*page, 20<<30, []byte{1}); err != nil {
			t.Fatalf("ring exhausted at page %d: %v", i, err)
		}
	}
	d = reserveEpisode(v.Directory, "B", maxEpisodeHead+maxEpisodeTail)
	if d.file == nil {
		t.Fatal("no room left in long episode")
	}
	if videoUsage(v) != v.videoLimit() || !episodeMatch(dir, "A", episodeTestSize) {
		t.Fatal("episode files reduced or exceeded the playing video budget")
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
	v.trim(v.Directory)
	if !episodeMatch(dir, "B", episodeTestSize) {
		t.Fatal("lowering the playback quota evicted the episode")
	}
	if d = reserveEpisode(v.Directory, "C", 16*mib); d.file == nil {
		t.Fatal("ordinary video still blocks the independent slot")
	}
	d.abortEpisode()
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
	if _, err := os.Stat(filepath.Join(v.Directory, episodeFolder, episodeSlot)); !os.IsNotExist(err) {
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

func TestEpisodeSeekAndEditionContinuity(t *testing.T) {
	for _, mode := range []string{"mg-versions", "versions", "mg-fallback", "missing-sources", "played"} {
		t.Run(mode, func(t *testing.T) {
			var gets, grants atomic.Int32
			c, v := episodeClient(t, mode, &gets, func(id string, play bool) bool {
				if id == "A2" {
					grants.Add(1)
				}
				return true
			})
			s := startTestVideo(t, c, episodeCommand(c, "A1"))
			q := command{Key: s.session.Key, Op: "stats", DiskNext: true, Ready: true, Duration: 1000, Position: 80}
			for _, x := range []command{q, {Seeking: true}, {Ready: true, Duration: 1000, Position: 820, Constrained: true, DiskNext: true}, {Ready: true, Duration: 1000, Position: 690, DiskNext: true}} {
				s.episodeProgress(x)
			}
			if gets.Load() != 0 || grants.Load() != 0 {
				t.Fatal("prefetched while seeking or below threshold")
			}
			// The first Windows post-seek sample comes before the asynchronous
			// Seeked report. The UI can also still be waiting for its playlist.
			q.Position = 801
			if _, err := dispatch(q); err != nil {
				t.Fatal(err)
			}
			if err := s.report(command{Event: "Seeked", Position: 801, Duration: 1000}); err != nil {
				t.Fatal(err)
			}
			m := waitEpisode(t, s)
			if m.NextState != "已缓存" || m.NextBytes != 10*mib || gets.Load() != 2 {
				t.Fatalf("post-seek %s: %d bytes, %d gets", m.NextState, m.NextBytes, gets.Load())
			}
			q.Position = 650
			s.episodeProgress(q)
			q.Position = 750
			s.episodeProgress(q)
			if gets.Load() != 2 {
				t.Fatal("duplicate prefetch")
			}
			if mode == "missing-sources" || mode == "played" {
				return
			}
			want, quality := "different-1080", 1080
			if strings.HasSuffix(mode, "fallback") {
				want, quality = "A2-4k", 2160
			}
			if m.NextQuality != quality || grants.Load() != 1 {
				t.Fatalf("quality=%d grants=%d", m.NextQuality, grants.Load())
			}
			if err := s.report(command{Event: "Stopped", Completed: true}); err != nil {
				t.Fatal(err)
			}
			s.close()
			if err := os.Rename(filepath.Join(v.Directory, episodeFolder, episodeSlot), filepath.Join(v.Directory, videoFolder, episodeSlot)); err != nil {
				t.Fatal(err)
			}
			if videoUsage(v) > v.videoLimit() {
				t.Fatal("counted legacy slot")
			}
			// A fresh login has neither the last detail nor a selected source ID.
			fresh, err := newClient(c.root.String())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(fresh.cancel)
			fresh.user, fresh.loginID, fresh.token, fresh.device = c.user, c.loginID+1, c.token, c.device
			detail, err := fresh.detail("A2")
			if err != nil {
				t.Fatal(err)
			}
			it := detail.(item)
			if len(it.MediaSources) > 1 && it.PreferredSourceId != want {
				t.Fatalf("restart chose %q", it.PreferredSourceId)
			}
			if fresh.preferredVersion("B") != nil {
				t.Fatal("choice crossed series")
			}
			cmd := episodeCommand(fresh, "A2")
			cmd.Source = want
			next := startTestVideo(t, fresh, cmd)
			if err := next.awaitCheck(); err != nil || !next.session.Preloaded || next.session.source != want {
				t.Fatal("wrong version on playback", err, next.session.source)
			}
		})
	}
}

func TestEditionRanking(t *testing.T) {
	want := versionOf(source{Name: "Show.S01E01.1080p.Group", MediaStreams: []track{{Type: "Video", Width: 1920, Height: 800, Codec: "hevc", VideoRangeType: "SDR"}}})
	versions := []source{{Id: "4k", Name: "2160P"}, {Id: "dvd", Name: "720p"}, {Id: "one", Name: "1080p.HEVC"}, {Id: "same", Name: "Show.S01E02.1080p.Group"}, {Id: "open", Name: "1080P", RequiresOpening: true}}
	if want.Quality != 1080 || want.choose(versions) != 3 || want.choose(versions[:2]) != 1 || want.choose(versions[:1]) != 0 || want.choose(versions[4:]) != -1 {
		t.Fatal("resolution, group, or fallback mismatch")
	}
	if want.choose([]source{{Id: "one", Name: "1080p", MediaStreams: []track{{Type: "Video", Codec: "h264"}}}, {Id: "two", Name: "FHD", MediaStreams: []track{{Type: "Video", Codec: "hevc"}}}}) != 1 {
		t.Fatal("wrong codec")
	}
}

func TestEpisodeRetryWhileStillEligible(t *testing.T) {
	var gets, grants atomic.Int32
	c, _ := episodeClient(t, "mg", &gets, func(id string, play bool) bool { return id != "A2" || grants.Add(1) > 1 })
	s := startTestVideo(t, c, episodeCommand(c, "A1"))
	q := command{Ready: true, Duration: 10, Position: 7, NextID: "A2"}
	s.episodeProgress(q)
	if m := waitEpisode(t, s); !strings.Contains(m.NextState, "稍后重试") {
		t.Fatal(m.NextState)
	}
	s.episodeProgress(q)
	if grants.Load() != 1 {
		t.Fatal("missing backoff")
	}
	c.episode.Lock()
	c.episode.retry = time.Time{}
	c.episode.Unlock()
	q.Position = 5
	s.episodeProgress(q)
	if grants.Load() != 1 {
		t.Fatal("retry below 70%")
	}
	q.Position = 8
	s.episodeProgress(q)
	if m := waitEpisode(t, s); m.NextState != "已缓存" || grants.Load() != 2 || gets.Load() != 2 {
		t.Fatal(m.NextState)
	}
}

func TestEpisodeReuseExistingVideo(t *testing.T) {
	var gets atomic.Int32
	c, v := episodeClient(t, "emby", &gets, func(id string, play bool) bool { return id == "A1" })
	q := episodeCommand(c, "A2")
	src := episodeSource("A2")
	ordinary := v.openCache(v.Directory, videoKey(c, q, src))
	if ordinary.put(0, src.Size, make([]byte, 8*mib)) != nil || ordinary.put(src.Size-2*mib, src.Size, make([]byte, 2*mib)) != nil {
		t.Fatal("ordinary write")
	}
	ordinary.persist(src.Size, "", "")
	ordinary.close()
	used := videoUsage(v)
	s := startTestVideo(t, c, episodeCommand(c, "A1"))
	s.episodeProgress(command{Ready: true, Position: 8, Duration: 10, NextID: "A2"})
	if m := waitEpisode(t, s); m.NextState != "已缓存" || m.NextBytes != 0 || gets.Load() != 0 {
		t.Fatal(m.NextState)
	}
	s.close()
	if n, _ := trimVideo(v.Directory, 0, true); n < used || !episodeMatch(filepath.Join(v.Directory, episodeFolder), episodeKey(c, q, src), src.Size) {
		t.Fatal("standalone slot was lost with the ordinary cache")
	}
	result, err := clearCache()
	if err != nil || result.(map[string]any)["Removed"].(int64) < 10*mib {
		t.Fatal(result, err)
	}
}

func TestEpisodeClearDuringTransfer(t *testing.T) {
	var gets atomic.Int32
	c, v := episodeClient(t, "pending", &gets, func(string, bool) bool { return true })
	previous := current.Swap(c)
	defer current.Store(previous)
	s := startTestVideo(t, c, episodeCommand(c, "A1"))
	q := command{Ready: true, DiskNext: true, Duration: 10, Position: 8}
	s.episodeProgress(q)
	deadline := time.Now().Add(3 * time.Second)
	for gets.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	dir := filepath.Join(v.Directory, episodeFolder)
	if _, err := os.Stat(filepath.Join(dir, episodePart)); err != nil {
		t.Fatal(err)
	}
	if _, err := clearCache(); err != nil {
		t.Fatal(err)
	}
	s.episodeProgress(q)
	if m := waitEpisode(t, s); m.NextState == "已缓存" || gets.Load() != 1 {
		t.Fatal(m.NextState, gets.Load())
	}
	for _, name := range []string{episodeSlot, episodePart} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatal("leftover file", name, err)
		}
	}
	assertRead(t, s, 0, 2048)
}

func TestMergedEpisodeCurrentFile(t *testing.T) {
	var gets atomic.Int32
	c, _ := episodeClient(t, "alias", &gets, func(string, bool) bool { return true })
	rows, err := c.playlistFor("A", "A-other")
	if err != nil || followingEpisode(rows, "A-other") != "A2" {
		t.Fatal(rows, err)
	}
	raw, err := c.episodeList("A")
	if err != nil || raw.([]episodeRef)[0].Id != "A1" {
		t.Fatal("alias mutated shared rows", err)
	}
	wrong, err := c.playlistFor("A", "B-other")
	if err != nil || followingEpisode(wrong, "B-other") != "" {
		t.Fatal("alias crossed series", wrong, err)
	}
	s := startTestVideo(t, c, episodeCommand(c, "A-other"))
	s.episodeProgress(command{Ready: true, Duration: 10, Position: 8, DiskNext: true})
	if m := waitEpisode(t, s); m.NextState != "已缓存" || gets.Load() != 2 {
		t.Fatal(m.NextState, gets.Load())
	}
}
