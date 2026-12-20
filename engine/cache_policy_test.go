package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCacheLimitsAndProfiles(t *testing.T) {
	for _, c := range []struct {
		tier                        int
		video, forward, images, ram int64
	}{
		{1, 512, 128, 64, 16}, {2, 1024, 256, 128, 20}, {3, 2048, 512, 128, 24}, {4, 4096, 0, 256, 24},
	} {
		p := androidProfile(c.tier)
		if p.video != c.video || p.forward != c.forward || p.images != c.images || p.memory != c.ram || p.ramAhead >= p.memory-8 {
			t.Fatalf("tier %d: %+v", c.tier, p)
		}
	}
	for _, c := range []struct{ free, used, requested, want int64 }{
		{-1, 0, 512, 0}, {16, 0, 512, 0}, {512, 256, 512, 0}, {528, 100, 512, 0},
		{591, 0, 512, 0}, {592, 0, 512, 64}, {600, 0, 512, 72}, {1024, 0, 512, 496},
		{600, 440, 512, 512}, {8192, 0, 128, 128},
	} {
		got := availableLimit(c.requested*mib, c.free*mib, c.used*mib)
		if got != c.want*mib {
			t.Errorf("%+v got %d", c, got/mib)
		}
	}
	if forwardBudget(512*mib, 128*mib) != 128*mib || forwardBudget(72*mib, 128*mib) != 36*mib {
		t.Fatal("forward cap")
	}
	v := defaults()
	v.CacheMode, v.CacheMiB = "manual", 63
	if v.validate() == nil {
		t.Fatal("accepted unsafe ring")
	}
	v.CacheMiB = 128
	if v.validate() != nil || storageBudget(v, 10<<30, 0).VideoBytes != 128*mib {
		t.Fatal("manual cap")
	}
	v.CacheMode = "memory"
	if b := storageBudget(v, 10<<30, 0); b.VideoBytes != 0 || b.ImageBytes != 0 || b.AheadBytes >= b.MemoryBytes {
		t.Fatal(b)
	}
}

func TestMemoryOnlyDoesNotTouchMediaFiles(t *testing.T) {
	v := defaults()
	v.CacheMode = "memory"
	root := filepath.Join(t.TempDir(), "untouched")
	d := v.openCache(root, digest("a"))
	defer d.close()
	if !d.memory || d.file != nil {
		t.Fatal("opened file")
	}
	const size = 40 << 30
	for i := int64(0); i < 600; i++ {
		if err := d.put(i*page, size, []byte{byte(i)}); err != nil {
			t.Fatal(err)
		}
	}
	if d.count*page > 24*mib || int64(len(d.slots)) > d.count || d.lookup(0, size) == nil || d.lookup(599, size) == nil {
		t.Fatal("unbounded memory or lost header")
	}
	c := new(client)
	v.Directory = root
	c.setImageDirectory(v)
	if c.art.dir != "" {
		t.Fatalf("image dir %q", c.art.dir)
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("disk touched", err)
	}
}

func TestCachePressureDuringPartialPage(t *testing.T) {
	root := t.TempDir()
	key := digest("pressure")
	const size = 30 << 30
	d := openVideo(root, key, 64*mib)
	s := stream{cache: d, prefs: defaults(), size: size}
	defer s.cache.close()
	prefix := bytes.Repeat([]byte{33}, page/2)
	if err := s.cache.put(0, size, prefix); err != nil {
		t.Fatal(err)
	}
	s.cache.store.nextCheck = time.Time{}
	// Force a failed space query without making any changes to the volume.
	dir := s.cache.store.dir
	s.cache.store.dir = filepath.Join(dir, "missing")
	s.checkStorage(time.Now())
	s.cache.store.dir = dir
	if !s.cache.frozen || s.cache.stage == nil || s.snapshot().CacheMode != "memory" || s.snapshot().CacheNotice == "" {
		t.Fatal("did not protect disk")
	}
	suffix := bytes.Repeat([]byte{45}, page/2)
	if err := s.cache.put(page/2, size, suffix); err != nil {
		t.Fatal(err)
	}
	if s.cache.through(0, size, size) != page || s.cache.gap(0, size, size) != 0 || s.cache.gap(page/2, size, size) != page/2 {
		t.Fatal("split coverage")
	}
	data := make([]byte, page)
	n, err := s.readCache(0, data)
	if err != nil || n != page/2 || !bytes.Equal(data[:n], prefix) {
		t.Fatal("disk half", n, err)
	}
	n, err = s.readCache(page/2, data)
	if err != nil || n != page/2 || !bytes.Equal(data[:n], suffix) {
		t.Fatal("RAM half", n, err)
	}
	s.cache.persist(size, "tag", "")
	s.cache.close()
	next := openVideo(root, key, 64*mib)
	defer next.close()
	if _, ok := next.loadIndex(); !ok || next.through(0, size, size) != page/2 {
		t.Fatal("old bytes lost or uncommitted bytes saved")
	}
	if n, err := next.get(0, size, data); n != page/2 || err != nil || !bytes.Equal(data[:n], prefix) {
		t.Fatal("resume", n, err)
	}
}

func TestReadOnlyReplayPreservesRing(t *testing.T) {
	root := t.TempDir()
	key := digest("read-only")
	const size = 40 << 30
	d := openVideo(root, key, 64*mib)
	for i := int64(0); i < 700; i++ {
		if err := d.put(i*page+page-1, size, []byte{byte(i % 251)}); err != nil {
			t.Fatal(err)
		}
	}
	d.persist(size, "v1", "")
	d.close()
	// A zero available limit forces the same read-only path as a full disk.
	s := stream{cache: openVideoPolicy(root, key, 0, 0), prefs: defaults()}
	defer s.cache.close()
	s.restoreVideo(source{Size: size, ETag: "v1"})
	var b [1]byte
	if n, err := s.readCache(700*page-1, b[:]); !s.cache.frozen || n != 1 || err != nil || b[0] != 699%251 || s.snapshot().Reused != 1 {
		t.Fatal(n, err, b)
	}
	s.cache.close()
	next := openVideo(root, key, 512*mib)
	defer next.close()
	if _, ok := next.loadIndex(); !ok {
		t.Fatal("failed to reopen with more space")
	}
	if next.count != (512*mib-indexLimit)/page {
		t.Fatal("restored space was not used", next.count)
	}
	if n, err := next.get(700*page-1, size, b[:]); n != 1 || err != nil || b[0] != 699%251 {
		t.Fatal("lost wrapped page")
	}
}

func TestMemorySubtitleTemp(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	s := stream{prefs: settings{CacheMode: "memory"}, session: playback{dir: dir}}
	f, err := s.subtitleFile("sup")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if filepath.Dir(f.Name()) != os.TempDir() {
		t.Fatal("wrong subtitle location")
	}
	writer := subtitleWriter{file: f}
	if n, err := writer.Write([]byte("PG")); n != 2 || err != nil {
		t.Fatal(n, err)
	}
}
