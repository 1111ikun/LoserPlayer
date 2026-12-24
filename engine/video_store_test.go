package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPersistentRangesAndCleanup(t *testing.T) {
	isolate(t)
	root := t.TempDir()
	cfg := defaults()
	cfg.Directory = root
	if _, err := saveSettings(cfg); err != nil {
		t.Fatal(err)
	}
	const size = 16 * mib
	var version atomic.Int32
	var deny atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if deny.Load() {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var a, b int64
		readTestRange(r.Header.Get("Range"), &a, &b)
		w.Header().Set("ETag", fmt.Sprintf("\"version%d\"", version.Load()))
		send(w, a, min(size-1, b), size)
	}))
	t.Cleanup(srv.Close)
	helper := func(player, item string, src source) *stream {
		s := openTestStream(t, srv.URL)
		s.c.user = player
		s.cache.close()
		s.cache = openVideo(root, videoKey(s.c, command{ID: item}, src), 64*mib)
		s.prefs = cfg
		s.session.Duration = 160 * 10000000
		s.restoreVideo(src)
		return s
	}
	src := source{Id: "c", Size: size}
	s := helper("alice", "movie", src)
	assertRead(t, s, 0, 700000)
	assertRead(t, s, size-31000, 31000)
	n := s.snapshot().Received - 31000
	file := s.cache.file.Name()
	s.close()
	view, err := s.c.coverage(command{ID: "movie", Text: `[{"Id":"c","Size":16777216}]`})
	if err != nil || !strings.Contains(fmt.Sprint(view), "c 16777216") {
		t.Fatalf("no matching cache: %v %v", view, err)
	}
	deny.Store(true)
	s = helper("alice", "movie", src)
	if n, err := s.readAt(make([]byte, 500), 0); n != 0 || err == nil {
		t.Fatal("read denied cache", n, err)
	}
	s.close()
	deny.Store(false)
	s = helper("alice", "movie", src)
	assertRead(t, s, 0, 700000)
	assertRead(t, s, 0, 40000)
	assertRead(t, s, size-31000, 31000)
	if s.snapshot().Received != 4096 || s.snapshot().Reused != 731000 {
		t.Fatal(s.snapshot())
	}
	assertRead(t, s, n, 4096)
	if !strings.HasPrefix(s.snapshot().LastRange, fmt.Sprintf("bytes=%d-", n)) {
		t.Fatal("gap", n, s.snapshot())
	}
	s.close()
	version.Add(1)
	s = helper("alice", "movie", src)
	assertRead(t, s, 0, 40000)
	if s.snapshot().Reused != 0 {
		t.Fatal("mixed changed resource")
	}
	s.close()
	cached := source{Id: "version", ETag: "s1", Size: size}
	s = helper("alice", "movie", cached)
	assertRead(t, s, 0, 250000)
	s.close()
	s = helper("alice", "movie", cached)
	assertRead(t, s, 0, 250000)
	if s.snapshot().Requests != 0 || s.snapshot().Reused != 250000 {
		t.Fatal("metadata should validate", s.snapshot())
	}
	other := helper("bob", "movie", cached)
	assertRead(t, other, 0, 250000)
	if other.snapshot().Reused != 0 {
		t.Fatal("mixed accounts")
	}
	other.close()
	other = helper("alice", "movie", cached)
	if !other.cache.memory {
		t.Fatal("shared a writable file")
	}
	other.close()
	keep := filepath.Join(root, videoFolder, "family.mp4")
	if e := os.WriteFile(keep, []byte("do not touch"), 0600); e != nil {
		t.Fatal(e)
	}
	img := filepath.Join(root, "images-v1", strings.Repeat("a", 64)+".img")
	os.MkdirAll(filepath.Dir(img), 0700)
	os.WriteFile(img, make([]byte, 256), 0600)
	if _, err := clearCache(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{file, img} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("left behind", path, err)
		}
	}
	for _, path := range []string{s.cache.file.Name(), keep} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal("incorrect removal", path, err)
		}
	}
	assertRead(t, s, 0, 40000)
	assertRead(t, s, 11*mib, 512)
	active := s.cache.file.Name()
	s.close()
	// Reject interrupted/corrupt indexes, even when PlaybackInfo is versioned.
	os.Truncate(active, 500)
	s = helper("alice", "movie", cached)
	assertRead(t, s, 0, 4096)
	if s.snapshot().Reused != 0 {
		t.Fatal("used partial index")
	}
	s.close()
}

func TestVideoEvictionAndDiskFailure(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, videoFolder)
	os.MkdirAll(root, 0700)
	paths := make([]string, 3)
	for i := range paths {
		paths[i] = filepath.Join(root, digest(fmt.Sprint(i))+".lpvideo")
		f, _ := os.Create(paths[i])
		if e := f.Truncate(12 * mib); e != nil {
			t.Fatal(e)
		}
		f.Close()
		stamp := time.Now().Add(time.Duration(i-3) * time.Hour)
		os.Chtimes(paths[i], stamp, stamp)
	}
	removed, _ := trimVideo(dir, 25*mib, false)
	if _, err := os.Stat(paths[0]); !os.IsNotExist(err) || removed != 12*mib {
		t.Fatal("LRU", removed, err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { send(w, 0, mib-1, mib) }))
	t.Cleanup(srv.Close)
	s := openTestStream(t, srv.URL)
	s.cache.file.Close()
	assertRead(t, s, 0, mib)
	assertRead(t, s, 0, 9000)
	if !s.cache.memory || s.snapshot().CacheNotice == "" || s.snapshot().Requests != 1 {
		t.Fatal("RAM fallback", s.snapshot())
	}
	if d := openVideo(paths[1], digest("bad"), 64*mib); !d.memory {
		t.Fatal("unwritable root accepted")
	}
}
func TestDownloadRankingAndPlaylist(t *testing.T) {
	a := []edgeResult{{MS: 3, OK: 2, Mbps: 6}, {MS: 300, OK: 1, Mbps: 56}, {MS: 30, OK: 2, Mbps: 56}, {MS: 1, OK: 2}}
	sortDownloads(a)
	if a[0].MS != 30 || a[1].Mbps != 56 || a[3].Mbps != 0 {
		t.Fatal(a)
	}
	isolate(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/emby/Shows/series/Episodes" {
			t.Error("wrong playlist")
		}
		if r.URL.Query().Get("StartIndex") == "0" {
			fmt.Fprint(w, "{\"Items\":[{\"Id\":\"s2\",\"ParentIndexNumber\":2,\"IndexNumber\":4},{\"Id\":\"bad\",\"IsMissing\":true}],\"TotalRecordCount\":4}")
		} else {
			fmt.Fprint(w, "{\"Items\":[{\"Id\":\"s1\",\"ParentIndexNumber\":1,\"IndexNumber\":9},{\"Id\":\"s1\"}],\"TotalRecordCount\":4}")
		}
	}))
	t.Cleanup(srv.Close)
	c, err := newClient(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	list, err := c.episodeList("series")
	if err != nil || len(list.([]episodeRef)) != 2 || list.([]episodeRef)[0].Id != "s1" {
		t.Fatal(list, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if x := sampleBandwidth(ctx, http.DefaultTransport); x != 0 {
		t.Fatal(x)
	}
}
