package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLargestTarget(t *testing.T) {
	const ticks = 1_000 * 10_000_000
	for _, tc := range []struct {
		mb, sec           int64
		pct               float64
		duration, bitrate int64
		winner            string
		want              int64
	}{
		{0, 0, 0, ticks, 0, "百分比", 200},
		{20, 30, 1, ticks, 0, "时间", 30},
		{40, 30, 1, ticks, 0, "大小", 40},
		{20, 30, 3.5, ticks, 0, "百分比", 35},
		{0, 1, 0, ticks, 0, "时间", 1},
		{0, 0, 100, ticks, 0, "百分比", 1000},
		{9000, 30, 0, ticks, 0, "大小", 1000},
		{20, 30, 1, 0, 8 * mib, "时间", 30},
		{20, 30, 5, 0, 0, "百分比", 50},
		{0, 30, 0, 0, 0, "时间", 0},
	} {
		v := defaults()
		v.MiB, v.Seconds, v.Percent = tc.mb, tc.sec, tc.pct
		if err := v.validate(); err != nil {
			t.Fatal(err)
		}
		p := v.plan(1000*mib, tc.duration, tc.bitrate)
		if p.Bytes != tc.want*mib || p.Basis != tc.winner {
			t.Fatalf("%+v -> %+v", tc, p)
		}
	}
}

func TestDanmuDefaultUpgradeAndSave(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("APPDATA", home)
	v, err := readSettings()
	if err != nil || !v.PreloadNext || v.DanmuDisabled || !v.DanmuDefault {
		t.Fatal("new installs should show danmaku", err)
	}
	path, err := settingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte(`{"Revision":7,"Jump":17,"AutoNext":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	v, err = readSettings()
	if err != nil || !v.PreloadNext || v.DanmuDisabled || !v.DanmuDefault || v.Jump != 17 || !v.AutoNext {
		t.Fatal("migration changed existing settings", v, err)
	}
	v.Directory = filepath.Join(home, "cache")
	for _, enabled := range []bool{false, true} {
		v.DanmuDefault = enabled
		v.DanmuDisabled = !enabled
		v.PreloadNext = enabled
		if _, err = saveSettings(v); err != nil {
			t.Fatal(err)
		}
		if got, err := readSettings(); err != nil || got != v {
			t.Fatal(got, err)
		}
	}
}

func TestSettingsAndCacheFiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("APPDATA", home)
	v, err := readSettings()
	if err != nil || v != defaults() {
		t.Fatal(v, err)
	}
	path, err := v.directory()
	exe, _ := os.Executable()
	if err != nil || path != filepath.Join(filepath.Dir(exe), "cache") {
		t.Fatal(path, err)
	}
	if v.ExitOnClose {
		t.Error("tray must be enabled by default")
	}
	v.ExitOnClose = true
	v.Directory = filepath.Join(home, "本机 缓存")
	v.MiB, v.Seconds, v.Percent, v.Jump, v.Software, v.Speed = 126, 23, 0.5, 20, true, 1.25
	if _, err := saveSettings(v); err != nil {
		t.Fatal(err)
	}
	if got, err := readSettings(); err != nil || got != v {
		t.Fatal(got, err)
	}
	invalid := v
	invalid.Percent = 100.1
	if _, err := saveSettings(invalid); err == nil {
		t.Fatal("accepted invalid percentage")
	}
	invalid = v
	invalid.Seconds = -1
	if _, err := saveSettings(invalid); err == nil {
		t.Fatal("negative seconds")
	}
	invalid = v
	invalid.Directory = exe
	if _, err := saveSettings(invalid); err == nil {
		t.Fatal("file accepted as directory")
	}
	if got, err := readSettings(); err != nil || got != v {
		t.Fatal("invalid save overwrote settings")
	}
	d, err := newDisk(v.Directory)
	if err != nil {
		t.Fatal(err)
	}
	name := d.file.Name()
	if filepath.Dir(name) != v.Directory {
		t.Fatal(name)
	}
	d.close()
	if _, err = os.Stat(name); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func waitFill(t *testing.T, s *stream) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s.diskMu.Lock()
		done := !s.filling
		s.diskMu.Unlock()
		if done {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("disk fill stalled")
}
func TestDiskAheadAndReuse(t *testing.T) {
	const length = 160 * mib
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var a, b int64
		readTestRange(r.Header.Get("Range"), &a, &b)
		send(w, a, min(length-1, b), length)
	}))
	t.Cleanup(srv.Close)
	s := openTestStream(t, srv.URL)
	s.prefs = defaults()
	s.prefs.MiB = 32
	s.prefs.Percent = 50
	s.session.Duration = 160 * 10_000_000
	assertRead(t, s, 0, 1024)
	if s.snapshot().Plan.Bytes != 80*mib {
		t.Fatal(s.snapshot())
	}
	s.buffer(command{Forward: 16 * mib, Buffered: 16})
	waitFill(t, s)
	m := s.snapshot()
	if m.Received != 64*mib+1024 || m.Unique != m.Received {
		t.Fatal(m)
	}
	s.buffer(command{Forward: 16 * mib, Buffered: 16})
	if s.snapshot().DiskAhead != 64*mib {
		t.Fatal(s.snapshot())
	}
	s.buffer(command{Paused: true, Duration: s.session.Duration, Buffered: 16})
	end := s.snapshot().BufferEndMs
	assertRead(t, s, 1024, 4*mib)
	assertRead(t, s, 32*mib, 1024)
	s.buffer(command{Paused: true, Duration: s.session.Duration, Position: 32 * 10_000_000})
	if end != 80_000 || s.snapshot().BufferEndMs != end {
		t.Fatal(end, s.snapshot())
	}
	if s.snapshot().Requests != m.Requests {
		t.Fatal("missed prefetch")
	}
}
func TestSeekPreemptsSlowFill(t *testing.T) {
	blocked := make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var a, b int64
		readTestRange(r.Header.Get("Range"), &a, &b)
		if a == 0 {
			b = mib - 1
		}
		if a == mib {
			close(blocked)
			select {
			case <-r.Context().Done():
			case <-ctx.Done():
			}
			return
		}
		send(w, a, min(b, 80*mib-1), 80*mib)
	}))
	t.Cleanup(srv.Close)
	s := openTestStream(t, srv.URL)
	s.prefs = defaults()
	s.prefs.MiB = 24
	assertRead(t, s, 0, 1024)
	s.buffer(command{Forward: mib})
	select {
	case <-blocked:
	case <-ctx.Done():
		t.Fatal("prefetch never arrived")
	}
	// A decoder hit must not wait for the speculative request.
	assertRead(t, s, 1024, 64)
	assertRead(t, s, 42*mib, 64)
	waitFill(t, s)
	if ctx.Err() != nil || s.snapshot().Problem != "" {
		t.Fatal("stale fill blocked seek", s.snapshot())
	}
}

func TestSpaceBudgetAndReuse(t *testing.T) {
	d, e := newDisk(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer d.close()
	d.budget = 8 * mib
	plan := d.fit(defaults().plan(100*mib, 100e7, 0))
	if !plan.Limited || plan.Bytes != 8*mib || plan.Seconds != 8 {
		t.Fatal(plan)
	}
	size := int64(100 * mib)
	d.configure(plan.Bytes, size)
	start := int64(6 * mib)
	if e = d.put(start, size, make([]byte, 2*page)); e != nil {
		t.Fatal(e)
	}
	for _, n := range []int64{0, 100, 500} {
		if d.through(start+n, size, size) != start+2*page {
			t.Fatal("bad run")
		}
	}
	if e = d.put(start+(d.count-2*pin)*page, size, []byte{1}); e != nil {
		t.Fatal(e)
	}
	if d.through(start+500, size, size) != start+500 {
		t.Fatal("evicted interval still cached")
	}
}

func TestSeekKeepsOnlyContiguousBufferedEnd(t *testing.T) {
	const second = 10_000_000
	s := &stream{size: 100 * mib, cursor: 20 * mib}
	sample := command{Position: 10 * second, Duration: 100 * second, Buffered: 10}
	s.measureBuffer(sample, 60*mib)
	if m := s.snapshot(); m.BufferEndMs != 60000 || m.DiskAhead != 40*mib {
		t.Fatal(m)
	}
	// Decoder queue is temporarily empty but the same extent is cached.
	s.cursor = 44 * mib
	sample.Position, sample.Buffered = 34*second, 0
	s.measureBuffer(sample, 60*mib)
	if m := s.snapshot(); m.BufferEndMs != 60000 || m.DiskAhead != 16*mib {
		t.Fatal(m)
	}
	// A real cache gap after a backwards seek must still be reflected.
	s.cursor = 4 * mib
	sample.Position = 4 * second
	s.measureBuffer(sample, 12*mib)
	if m := s.snapshot(); m.BufferEndMs != 12000 {
		t.Fatal(m)
	}
	// Do not project 8 MiB from the previous location onto uncached data.
	s.cursor = 90 * mib
	sample.Position = 90 * second
	s.measureBuffer(sample, s.cursor)
	if m := s.snapshot(); m.BufferEndMs != 90000 || m.DiskAhead != 0 {
		t.Fatal(m)
	}
	sample.Buffered = 20
	s.measureBuffer(sample, s.cursor)
	if m := s.snapshot(); m.BufferEndMs != 100000 {
		t.Fatal(m)
	}
}
