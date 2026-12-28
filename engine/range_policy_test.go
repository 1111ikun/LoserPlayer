package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPerPlaybackRangePolicies(t *testing.T) {
	for _, tc := range []struct {
		route, storage, vfs string
		want                []string
		label               string
	}{
		{"stream-node-primary", "", "", []string{"bytes=0-1048575", "bytes=1048576-9437183", "bytes=9437184-32505855", "bytes=32505856-66060287"}, "本地节点"},
		{"stream-node-secondary", "", "", []string{"bytes=0-536870911"}, "网盘"},
		{"", "local", "", []string{"bytes=0-1048575", "bytes=1048576-9437183"}, "本地节点"},
		{"", "cloud", "full", []string{"bytes=0-134217727"}, "网盘节点 · 128 MiB"},
		{"", "cloud", "off", []string{"bytes=0-536870911"}, "网盘"},
		{"", "", "", []string{"bytes=0-1048575", "bytes=1048576-537919487"}, "通用 Emby · 长分段"},
	} {
		t.Run(tc.route+tc.storage+tc.vfs, func(t *testing.T) {
			var got []string
			var mu sync.Mutex
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/content" {
					w.Header().Set("X-MediaStation-Playback-Path", tc.route)
					w.Header().Set("X-MediaStation-Storage", tc.storage)
					w.Header().Set("X-MediaStation-VFS-Cache", tc.vfs)
					w.Header().Set("Cache-Control", "private, max-age=70")
					http.Redirect(w, r, "/content?server=1", 302)
					return
				}
				if r.Header.Get("X-Emby-Token") != "" || r.Method != "GET" {
					t.Error("unexpected probe or token")
				}
				mu.Lock()
				got = append(got, r.Header.Get("Range"))
				mu.Unlock()
				var a, b int64
				readTestRange(r.Header.Get("Range"), &a, &b)
				send(w, a, min(int64(6478128189), b), 6478128190)
			}))
			defer srv.Close()
			s := openTestStream(t, srv.URL)
			defer s.close()
			s.session.Duration = 71842240000
			bytes := int64(mib)
			if len(tc.want) == 2 {
				bytes++
			} else if len(tc.want) == 4 {
				bytes = 32 * mib
			}
			assertRead(t, s, 0, bytes)
			mu.Lock()
			defer mu.Unlock()
			if fmt.Sprint(got) != fmt.Sprint(tc.want) || s.snapshot().Redirects != 1 || !strings.HasPrefix(s.snapshot().ReadPolicy, tc.label) {
				t.Fatalf("got %v want %v, %v", got, tc.want, s.snapshot())
			}
		})
	}
}
func TestDirectCloudOverridesHintAndCapsFirstRead(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count := n.Add(1)
		want := "bytes=0-1048575"
		if count == 2 {
			want = "bytes=1048576-135266303"
		}
		if count > 2 || r.Header.Get("Range") != want {
			t.Errorf("request %d %v", count, r.Header.Get("Range"))
		}
		w.Header().Set("X-MediaStation-Storage", "cloud")
		w.Header().Set("X-MediaStation-VFS-Cache", "full")
		var a, b int64
		readTestRange(r.Header.Get("Range"), &a, &b)
		send(w, a, b, 1<<30)
	}))
	defer srv.Close()
	s := openTestStream(t, srv.URL)
	defer s.close()
	s.policy.direct = nodeRoute("primary")
	assertRead(t, s, 0, 2*mib)
	if n.Load() != 2 || s.policy.kind != storageFull {
		t.Fatal(s.snapshot())
	}
}
func TestLegacyURLNotHost(t *testing.T) {
	for _, q := range []struct {
		arg  string
		kind storageKind
	}{
		{"lp_route=legacy-cloud", legacyCloud}, {"lp_route=legacy-local", legacyLocal},
		{"lp_route=legacy-local&lp_route=legacy-cloud", storageUnknown}, {"server=1&storage_type=local", storageUnknown},
		{"lp_route=other", storageUnknown},
	} {
		for _, host := range []string{"localhost:8091", "cdn.example", "127.0.0.1:8090"} {
			u, _ := url.Parse("https://" + host + "/prefix/play?" + q.arg)
			if legacyStorage(u) != q.kind {
				t.Fatal(host, q.arg)
			}
		}
	}
}
func TestLegacyQueryBeatsCloudHeader(t *testing.T) {
	for _, q := range []struct{ tag, want, label string }{{"legacy-cloud", "bytes=0-536870911", "网盘节点"}, {"legacy-local", "bytes=0-1048575", "本地节点"}} {
		var n atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/stream" {
				w.Header().Set("X-MediaStation-Storage", "cloud")
				http.Redirect(w, r, "/stream?server=1&lp_route="+q.tag, 302)
				return
			}
			n.Add(1)
			if r.Method != "GET" || r.Header.Get("Range") != q.want {
				t.Error("unexpected request", r.Method, r.Header.Get("Range"))
			}
			w.Header().Set("X-MediaStation-Storage", "cloud")
			w.Header().Set("X-MediaStation-VFS-Cache", "full")
			var a, b int64
			readTestRange(r.Header.Get("Range"), &a, &b)
			send(w, a, min(b, 64*mib-1), 64*mib)
		}))
		s := openTestStream(t, srv.URL)
		assertRead(t, s, 0, 1)
		if !strings.HasPrefix(s.snapshot().ReadPolicy, q.label) || n.Load() != 1 || s.snapshot().Requests != 2 {
			t.Fatal(s.snapshot())
		}
		s.close()
		srv.Close()
	}
}
func TestRangeEndRespectsGapsAndPause(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var a, b int64
		readTestRange(r.Header.Get("Range"), &a, &b)
		send(w, a, min(b, 64*mib-1), 64*mib)
	}))
	defer srv.Close()
	s := openTestStream(t, srv.URL)
	defer s.close()
	assertRead(t, s, 0, 64<<10)
	for _, kind := range []storageKind{storageUnknown, storageLocal, storageCloud, storageFull} {
		r, _, _ := s.rangeRequest(mib, mib+1024, kind)
		if r != "bytes=1048576-1049599" {
			t.Fatal(r)
		}
	}
	s.playbackState(true, false)
	s.pausedSince = time.Now().Add(-pauseGrace)
	s.playbackState(true, false)
	if s.active != nil || !s.parked {
		t.Fatal("connection still open")
	}
	s.playbackState(false, false)
	assertRead(t, s, 2*mib, 1)
	if s.snapshot().Requests != 2 {
		t.Fatal(s.snapshot())
	}
}
func TestCloudBackoffStopsRetry(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.Header().Set("Retry-After", "300")
		w.Header().Set("X-MediaStation-Backoff", "quota")
		w.WriteHeader(503)
	}))
	defer srv.Close()
	s := openTestStream(t, srv.URL)
	defer s.close()
	for range 2 {
		if _, err := s.getRange(0, 0, false); err == nil || !strings.Contains(err.Error(), "额度") {
			t.Fatal(err)
		}
	}
	if n.Load() != 1 {
		t.Fatal("repeated GET while on cooldown")
	}
}

func TestUnknownHeaderThenLongRanges(t *testing.T) {
	const size = 10 << 30
	for _, tc := range []struct {
		container     string
		resume, large bool
		first         int64
	}{
		{"mp4", false, false, mib},
		{"mkv", false, false, 4 * mib},
		{"MKV", false, true, 8 * mib},
		{"mkv", true, true, mib},
	} {
		s := &stream{resume: tc.resume, largeHeader: tc.large, sizeHint: size}
		s.session.Container = tc.container
		if _, end, open := s.rangeRequest(0, 0, storageUnknown); open || end != tc.first {
			t.Fatalf("startup %+v: end=%d open=%t", tc, end, open)
		}
		s.size = size
		for _, start := range []int64{tc.first, tc.first + 512*mib, 3 << 30} {
			if _, end, open := s.rangeRequest(start, size, storageUnknown); open || end-start != 512*mib {
				t.Fatalf("body %+v: offset=%d end=%d open=%t", tc, start, end, open)
			}
		}
		if end := s.rangeEnd(size-mib, size, storageUnknown); end != size {
			t.Fatal("overran EOF", end)
		}
		if end := s.rangeEnd(3<<30, (3<<30)+mib, storageUnknown); end != (3<<30)+mib {
			t.Fatal("overran cached gap", end)
		}
	}
}

// The first response can provide the first reliable storage classification.
func TestStorageFromFirstResponse(t *testing.T) {
	for _, tc := range []struct {
		storage string
		want    storageKind
		window  int64
	}{
		{"local", storageLocal, 8 * mib},
		{"cloud", storageCloud, 512 * mib},
		{"", storageUnknown, 512 * mib},
	} {
		t.Run("header-"+tc.storage, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				want := "bytes=0-1048575"
				if n == 1 {
					w.Header().Set("X-MediaStation-Storage", tc.storage)
				} else {
					want = fmt.Sprintf("bytes=%d-%d", mib, mib+tc.window-1)
				}
				if n > 2 || r.Method != "GET" || r.Header.Get("Range") != want {
					t.Errorf("unexpected request %d: %s %s, want %s", n, r.Method, r.Header.Get("Range"), want)
				}
				var a, b int64
				readTestRange(r.Header.Get("Range"), &a, &b)
				send(w, a, min(b, a+mib-1), 10<<30)
			}))
			defer srv.Close()
			s := openTestStream(t, srv.URL)
			defer s.close()
			assertRead(t, s, 0, mib+1)
			if s.policy.kind != tc.want || calls.Load() != 2 {
				t.Fatal(s.snapshot())
			}
		})
	}
}

func TestUnknownLongRangeCompatibility(t *testing.T) {
	const size = 4 << 30
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		var a, b int64
		readTestRange(r.Header.Get("Range"), &a, &b)
		switch n {
		case 1:
			if a != 0 || b != mib-1 {
				t.Error("unexpected header", a, b)
			}
		case 2:
			if a != mib || b-a+1 != 512*mib {
				t.Error("expected long range", a, b)
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", size))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		case 3, 4:
			if b-a+1 != 32*mib || (n == 3 && a != mib) || (n == 4 && a != 2<<30) {
				t.Error("fallback", a, b)
			}
		default:
			t.Error("extra attempt", n)
		}
		send(w, a, min(b, a+mib-1), size)
	}))
	defer srv.Close()
	s := openTestStream(t, srv.URL)
	defer s.close()
	assertRead(t, s, 0, mib+1)
	assertRead(t, s, 2<<30, 4096)
	if calls.Load() != 4 || !s.bounded || !strings.HasPrefix(s.snapshot().ReadPolicy, "兼容分段") {
		t.Fatal(s.snapshot())
	}
}
