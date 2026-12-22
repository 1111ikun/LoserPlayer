package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func startupClient(t *testing.T, prefs settings, handler http.HandlerFunc) *client {
	t.Helper()
	isolate(t)
	prefs.Directory = t.TempDir()
	prefs.CacheMode = "memory"
	if _, err := saveSettings(prefs); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	c, err := newClient(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	c.loginID, c.user, c.device, c.token = 5, "u", "mobile", "sample"
	t.Cleanup(c.cancel)
	return c
}

func startTestVideo(t *testing.T, c *client, q command) *stream {
	t.Helper()
	v, err := c.play(q)
	if err != nil {
		t.Fatal(err)
	}
	p := v.(playback)
	st := lookup(p.Key)
	if st == nil {
		t.Fatal("no public session")
	}
	t.Cleanup(func() { st.close(); live.Delete(p.Key) })
	return st
}

// No dependency on the MG API, including when Emby returns only a source
// ID and expects the client to construct the static stream path.
func TestEmbyStartup(t *testing.T) {
	const tail = 10 * mib
	const size = tail + 8192
	file := make([]byte, size)
	copy(file, mp4Box("ftyp", 8))
	copy(file[8:], mp4Box("mdat", tail-8))
	copy(file[tail:], mp4Box("moov", size-tail))
	for _, tc := range []string{"stock", "static", "legacy", "remote", "metered", "cloud", "redirect", "version", "front", "local-node"} {
		t.Run(tc, func(t *testing.T) {
			data := file
			if tc == "front" {
				data = append([]byte(nil), file...)
				copy(data[8:], mp4Box("moov", 8192))
			}
			var grants, reads, tails atomic.Int32
			c := startupClient(t, defaults(), func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/redirect" && r.Header.Get("X-Emby-Token") != "sample" {
					t.Error("missing authorization")
				}
				switch r.URL.Path {
				case "/emby/Items/movie/PlaybackInfo":
					grants.Add(1)
					src := source{Id: "v", Container: "mp4", Size: size, Protocol: "File", SupportsDirectStream: true, DirectStreamUrl: "/videos/movie/original.mp4?Static=true"}
					switch tc {
					case "static":
						src.DirectStreamUrl = ""
					case "legacy":
						src.Protocol = ""
						src.SupportsDirectStream = false
					case "remote":
						src.IsRemote = true
					case "local-node":
						src.Protocol = "Http"
						src.IsRemote = true
						src.MediaStationRoute = "primary"
					}
					json.NewEncoder(w).Encode(info{PlaySessionId: "token", MediaSources: []source{src}})
					return
				case "/emby/Videos/movie/stream":
					if r.URL.Query().Get("PlaySessionId") != "token" || r.URL.Query().Get("MediaSourceId") != "v" {
						t.Error("static URL lost play identity")
					}
				case "/videos/movie/original.mp4":
					if tc == "redirect" {
						http.Redirect(w, r, "/redirect", 302)
						return
					}
				case "/redirect":
					if r.Header.Get("X-Emby-Token") != "" {
						t.Error("credential forwarded after redirect")
					}
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
					return
				}
				reads.Add(1)
				if r.Method != "GET" || grants.Load() != 1 {
					t.Error("unexpected probe")
				}
				if tc == "cloud" {
					w.Header().Set("X-MediaStation-Storage", "cloud")
				}
				w.Header().Set("ETag", `"v1"`)
				if r.Header.Get("Range") == fmt.Sprintf("bytes=%d-%d", tail, size-1) {
					tails.Add(1)
					if tc == "version" {
						w.Header().Set("ETag", `"v2"`)
					}
				}
				http.ServeContent(w, r, "test.mp4", time.Time{}, bytes.NewReader(data))
			})
			st := startTestVideo(t, c, command{ID: "movie", Source: "v", Constrained: tc == "metered"})
			good := tc == "stock" || tc == "static" || tc == "local-node" || tc == "version" || tc == "front"
			if st.session.QuickStart != good || st.session.PreloadNext {
				t.Fatalf("unexpected fast path %v", st.session.QuickStart)
			}
			if !good || tc == "front" {
				if reads.Load() != 1 || st.snapshot().IndexPrefetch {
					t.Fatal("unexpected tail request")
				}
				return
			}
			if !st.snapshot().IndexPrefetch {
				t.Fatal("no overlap")
			}
			buf := make([]byte, 8)
			n, err := st.readAt(buf, tail)
			if tc == "version" {
				if err != errVersionChanged || n > 0 {
					t.Fatal("accepted changed entity", n, err)
				}
				return
			}
			if n != 8 || err != nil || !bytes.Equal(data[tail:tail+8], buf) {
				t.Fatalf("index read %d %v", n, err)
			}
			if !st.snapshot().IndexHit || reads.Load() != 2 || tails.Load() != 1 {
				t.Fatal("did not reuse request", st.snapshot())
			}
		})
	}
}

func TestLargeHeaderHintIsVersioned(t *testing.T) {
	var first atomic.Value
	c := startupClient(t, defaults(), func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/PlaybackInfo") {
			fmt.Fprint(w, `{"PlaySessionId":"p","MediaSources":[{"Id":"v","Protocol":"File","SupportsDirectStream":true,"Container":"mkv","Size":33554432,"ETag":"v1"}]}`)
			return
		}
		var a, b int64
		readTestRange(r.Header.Get("Range"), &a, &b)
		if a == 0 {
			first.Store(r.Header.Get("Range"))
		}
		send(w, a, b, 32*mib)
	})
	q := command{ID: "one", Source: "v"}
	s := startTestVideo(t, c, q)
	assertRead(t, s, 0, 4*mib+256)
	s.decoderReady()
	if first.Load() != "bytes=0-4194303" || !c.largeHeaders.contains(s.cacheKey) {
		t.Fatal("missing sizing hint")
	}
	s.close()
	for _, tc := range []struct {
		id              string
		resume, limited bool
		want            int64
	}{{"one", false, false, 8 * mib}, {"two", false, false, 4 * mib}, {"one", true, false, mib}, {"one", false, true, 4 * mib}} {
		q.ID, q.Position, q.Constrained = tc.id, 0, tc.limited
		if tc.resume {
			q.Position = 20e7
		}
		st := startTestVideo(t, c, q)
		if first.Load() != fmt.Sprintf("bytes=0-%d", tc.want-1) {
			t.Error(tc, first.Load())
		}
		st.close()
	}
}

func TestAutomaticEpisodeHandoff(t *testing.T) {
	for _, tc := range []string{"take", "off", "manual", "resume", "pause", "metered", "redirect", "cloud", "multi", "login", "tracks", "seek", "stop", "wrong-series", "mg", "new-version", "changed-source", "lane", "logout"} {
		t.Run(tc, func(t *testing.T) {
			prefs := defaults()
			prefs.AutoNext, prefs.PreloadNext = true, tc != "off"
			var grants, reads, reports atomic.Int32
			const size = 32 * mib
			src := source{Id: "v", Protocol: "File", Container: "mkv", SupportsDirectStream: true, Size: size, RunTimeTicks: 600e7}
			c := startupClient(t, prefs, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/emby/Users/u/Items/b":
					it := item{Id: "b", Type: "Episode", SeriesId: "series", RunTimeTicks: src.RunTimeTicks, MediaSources: []source{src}}
					if tc == "multi" {
						it.MediaSources = append(it.MediaSources, source{Id: "other"})
					}
					if tc == "mg" {
						it.MediaSources[0].IsRemote = true
						it.MediaSources[0].Protocol = "Http"
					}
					json.NewEncoder(w).Encode(it)
				case "/emby/Items/a/PlaybackInfo", "/emby/Items/b/PlaybackInfo":
					s := src
					id := strings.Split(r.URL.Path, "/")[3]
					s.DirectStreamUrl = "/" + id
					if tc == "mg" {
						s.IsRemote = true
						s.Protocol = "Http"
						s.MediaStationRoute = "primary"
					}
					if id == "b" {
						grants.Add(1)
						if tc == "cloud" {
							s.MediaStationRoute = "secondary"
						}
					}
					json.NewEncoder(w).Encode(info{PlaySessionId: "session-" + id, MediaSources: []source{s}})
				case "/a", "/b":
					var a, b int64
					readTestRange(r.Header.Get("Range"), &a, &b)
					if r.URL.Path == "/b" {
						reads.Add(1)
						if a != 0 || b != 512*1024-1 {
							t.Error("preload range", a, b)
						}
						if tc == "redirect" {
							http.Redirect(w, r, "/cloud", 302)
							return
						}
					}
					send(w, a, b, size)
				case "/emby/Sessions/Playing", "/emby/Sessions/Playing/Stopped":
					var event map[string]any
					json.NewDecoder(r.Body).Decode(&event)
					if event["PlaySessionId"] != "session-"+event["ItemId"].(string) {
						t.Error("mismatched grant")
					}
					reports.Add(1)
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected path %q", r.URL.Path)
				}
			})
			q := command{ID: "a", LoginID: c.loginID, Source: "v", Series: "series"}
			first := startTestVideo(t, c, q)
			q.ID = "b"
			if ok, e := c.warmEpisode(q); e != nil || ok != true {
				t.Fatal(e)
			}
			if grants.Load() != 0 || reads.Load() != 0 {
				t.Fatal("metadata warmed video")
			}
			ask := command{Op: "prepare-next", Key: first.session.Key, ID: q.ID, LoginID: c.loginID, Series: q.Series}
			switch tc {
			case "metered":
				ask.Constrained = true
			case "login":
				ask.LoginID++
			case "wrong-series":
				ask.Series = "other"
			}
			ok, e := dispatch(ask)
			if e != nil {
				t.Fatal(e)
			}
			switch tc {
			case "off", "multi", "login", "metered", "wrong-series":
				if ok != false || grants.Load() != 0 || reads.Load() != 0 {
					t.Fatal("unauthorized preload")
				}
				return
			}
			if ok != true || first.prepareNext(ask) {
				t.Fatal("expected exactly one job")
			}
			w := &c.upcoming
			w.Lock()
			j := w.job
			w.Unlock()
			defer w.drop(0)
			select {
			case <-j.done:
			case <-time.After(3 * time.Second):
				t.Fatal("worker timeout")
			}
			if reports.Load() != 0 || grants.Load() != 1 {
				t.Fatal("unexpected grant or report")
			}
			if tc == "cloud" || tc == "redirect" {
				if j.stream != nil || tc == "cloud" && reads.Load() != 0 || tc == "redirect" && reads.Load() != 1 {
					t.Fatal("cloud handoff")
				}
				return
			}
			if j.stream == nil || lookup(j.stream.session.Key) != nil || reads.Load() != 1 {
				t.Fatal("expected a private stream")
			}
			q.AutoAdvance = true
			if _, err := c.detail(q.ID); err != nil {
				t.Fatal(err)
			}
			switch tc {
			case "new-version":
				updated := src
				updated.ETag = "new"
				c.lastDetail.store(q.ID, []source{updated})
			case "changed-source":
				q.Source = "other"
			case "lane":
				if _, err := first.switchLane(0); err != nil {
					t.Fatal(err)
				}
			case "logout":
				c.cancel()
			case "pause":
				first.playbackState(true, false)
			case "seek":
				first.playbackState(false, true)
			case "stop":
				if err := first.report(command{Event: "Stopped"}); err != nil {
					t.Fatal(err)
				}
			case "manual":
				q.AutoAdvance = false
			case "resume":
				q.Position = 12e7
			case "tracks":
				i := 1
				q.Audio = &i
			}
			if tc != "take" && tc != "mg" {
				if c.takeNext(q, j.prefs) != nil || j.stream.ctx.Err() == nil {
					t.Fatal("stale grant reused")
				}
				j.stream.close()
				return
			}
			first.finish()
			if err := first.report(command{Event: "Stopped", Completed: true}); err != nil {
				t.Fatal(err)
			}
			next := startTestVideo(t, c, q)
			assertRead(t, next, 0, 256<<10)
			if err := next.report(command{Event: "Start"}); err != nil {
				t.Fatal(err)
			}
			if next != j.stream || !next.session.Preloaded || grants.Load() != 1 || reads.Load() != 1 || reports.Load() != 2 {
				t.Fatal("grant, bytes or progress duplicated")
			}
		})
	}
}
