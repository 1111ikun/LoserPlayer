package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func openTestStream(t *testing.T, server string) *stream {
	t.Helper()
	c, err := newClient(server)
	if err != nil {
		t.Fatal(err)
	}
	c.token = "secret"
	c.device = "desktop"
	u, err := c.resolve("/Videos/123/stream")
	if err != nil {
		t.Fatal(err)
	}
	d, err := newDisk(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &stream{ctx: ctx, cancel: cancel, cache: d, c: c, start: time.Now(), original: u, session: playback{mu: &sync.Mutex{}}}
	t.Cleanup(s.close)
	return s
}
func assertRead(t *testing.T, s *stream, off, n int64) {
	t.Helper()
	buf := make([]byte, 65600)
	for n > 0 {
		nr, err := s.readAt(buf[:min(n, int64(len(buf)))], off)
		if err != nil || nr == 0 {
			t.Errorf("off=%d wanted=%d error=%v count=%d", off, n, err, nr)
			return
		}
		for i := 0; i < nr; i++ {
			if buf[i] != byte((off+int64(i))%251) {
				t.Errorf("wrong data at %d", off+int64(i))
				return
			}
		}
		off += int64(nr)
		n -= int64(nr)
	}
}
func readTestRange(header string, a, b *int64) (int, error) {
	if len(header) > 7 && header[len(header)-1] == '-' {
		*b = 1 << 54
		return fmt.Sscanf(header, "bytes=%d-", a)
	}
	return fmt.Sscanf(header, "bytes=%d-%d", a, b)
}
func send(w http.ResponseWriter, a, b, size int64) {
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", a, b, size))
	w.Header().Set("Content-Length", fmt.Sprint(b-a+1))
	w.WriteHeader(206)
	tmp := make([]byte, 64*1024)
	for a <= b {
		count := min(int64(len(tmp)), b-a+1)
		for i := range tmp[:count] {
			tmp[i] = byte((a + int64(i)) % 251)
		}
		if _, err := w.Write(tmp[:count]); err != nil {
			return
		}
		a += count
	}
}
func TestTailThenSequentialAndOverlappingReads(t *testing.T) {
	const size = 21*mib + 1573
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var a, b int64
		if r.Method != "GET" {
			t.Error("extra probe")
		}
		readTestRange(r.Header.Get("Range"), &a, &b)
		send(w, a, min(size-1, b, a+4*mib-1), size)
	}))
	t.Cleanup(srv.Close)
	s := openTestStream(t, srv.URL)
	assertRead(t, s, 0, 513)
	assertRead(t, s, size-9001, 9001)
	assertRead(t, s, 0, size)
	m := s.snapshot()
	if m.Unique != size || m.Received != size || m.Requests > 9 {
		t.Fatal(m)
	}
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(1)
		go func(i int) { defer wg.Done(); assertRead(t, s, int64(i)*500, 3*mib) }(i)
	}
	wg.Wait()
	m2 := s.snapshot()
	if m2.Requests != m.Requests || m2.Cached-m.Cached != 12*mib {
		t.Fatal(m2)
	}
	if n, e := s.readAt(make([]byte, 1), size); n != 0 || e != nil {
		t.Fatal("incorrect EOF")
	}
}
func TestRestartAtFirstMissingByte(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var a, b int64
		readTestRange(r.Header.Get("Range"), &a, &b)
		if a == 0 {
			w.Header().Set("Content-Range", "bytes 0-1048575/1048576")
			w.Header().Set("Content-Length", "1048576")
			w.WriteHeader(206)
			buf := make([]byte, 17327)
			for i := range buf {
				buf[i] = byte(i % 251)
			}
			w.Write(buf)
		} else {
			send(w, a, min(mib-1, b), mib)
		}
	}))
	t.Cleanup(srv.Close)
	s := openTestStream(t, srv.URL)
	assertRead(t, s, 0, mib)
	if m := s.snapshot(); m.Received != mib || m.Requests != 2 {
		t.Fatal(m)
	}
}

func TestLongSequentialPlay(t *testing.T) {
	// 12 s = 4.8 MiB. The previous 5 MiB windows needed 27 GETs.
	const size = 128 * mib
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var a, b int64
		readTestRange(r.Header.Get("Range"), &a, &b)
		send(w, a, min(size-1, b), size)
	}))
	t.Cleanup(srv.Close)
	s := openTestStream(t, srv.URL)
	s.policy.direct = storageCloud
	s.session.Duration = 320 * 10_000_000
	assertRead(t, s, 0, size)
	m := s.snapshot()
	t.Logf("%d GETs, %d unique, %d duplicate", m.Requests, m.Unique, m.Received-m.Unique)
	if m.Requests != 1 || m.LastRange != "bytes=0-536870911" || m.Unique != size || m.Received != size {
		t.Fatal(m)
	}
}

func TestSmallResumeKeepsFirstBody(t *testing.T) {
	const size = 2 * mib
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var a, b int64
		readTestRange(r.Header.Get("Range"), &a, &b)
		if a > 0 && a < mib {
			t.Error("overlap with open header", a)
		}
		send(w, a, min(size-1, b), size)
	}))
	t.Cleanup(srv.Close)
	s := openTestStream(t, srv.URL)
	s.resume = true
	assertRead(t, s, 0, 1)
	assertRead(t, s, size-8192, 8192)
	assertRead(t, s, mib/2, size-mib/2)
	if got := s.snapshot(); got.Requests != 3 || got.Received != size || got.Unique != size {
		t.Fatal(got)
	}
}
func TestSeekResetsWindow(t *testing.T) {
	const size = 512 * mib
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var a, b int64
		readTestRange(r.Header.Get("Range"), &a, &b)
		if a == 240*mib && r.Header.Get("Range") != fmt.Sprintf("bytes=%d-", a) {
			t.Errorf("seek kept large window %d", b-a+1)
		}
		send(w, a, min(b, size-1), size)
	}))
	t.Cleanup(srv.Close)
	s := openTestStream(t, srv.URL)
	s.policy.direct = storageCloud
	s.session.Duration = 1280 * 10_000_000
	assertRead(t, s, 0, 17*mib)
	assertRead(t, s, 240*mib, 5*mib)
	if got := s.snapshot(); got.Requests != 2 || got.Unique != got.Received {
		t.Fatal(got)
	}
}
func TestInvalidResponses(t *testing.T) {
	for _, status := range []int{200, 401, 403, 206, 429, 416} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Range", "bytes 12-17/124")
			w.WriteHeader(status)
		}))
		s := openTestStream(t, srv.URL)
		if _, err := s.readAt(make([]byte, 1), 0); err == nil || s.snapshot().Requests != 1 {
			t.Fatal(status)
		}
		if _, err := s.readAt(make([]byte, 1), 0); err == nil || s.snapshot().Requests != 1 {
			t.Fatal("retried rejected response", status)
		}
		srv.Close()
	}
}
func TestCancelReading(t *testing.T) {
	got := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(got)
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	s := openTestStream(t, srv.URL)
	done := make(chan error, 1)
	go func() { _, err := s.readAt(make([]byte, 1), 0); done <- err }()
	<-got
	finished := make(chan metrics, 1)
	go func() { finished <- s.finish() }()
	select {
	case m := <-finished:
		if m.Received != 0 || m.Problem != "" {
			t.Fatal("unexpected traffic after stop", m)
		}
	case <-time.After(2 * time.Second):
		s.cancel()
		t.Fatal("could not finalize blocked request")
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("ignored cancellation")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("read still blocking")
	}
}

func TestSparseTailAndEviction(t *testing.T) {
	d, err := newDisk(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer d.close()
	const size = int64(20 << 30)
	first := int64(8 * mib)
	replaced := first + (d.count-2*pin)*page
	for i, o := range []int64{0, size - 1, first, replaced} {
		if err := d.put(o, size, []byte{byte(i + 1)}); err != nil {
			t.Fatal(err)
		}
	}
	st, err := d.file.Stat()
	if err != nil || st.Size() > 3*page {
		t.Fatal("large cache created during startup", err)
	}
	for o, want := range map[int64]byte{0: 1, size - 1: 2, first: 0, replaced: 4} {
		var b [1]byte
		n, err := d.get(o, size, b[:])
		if err != nil || b[0] != want || (n == 1) != (want > 0) {
			t.Fatal(o, n, err, b[0])
		}
	}
}
