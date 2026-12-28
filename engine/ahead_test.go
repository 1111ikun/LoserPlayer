package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestFullBufferReusesRange(t *testing.T) {
	const size = 2 << 30
	for _, tc := range []struct {
		name     string
		kind     storageKind
		requests int32
	}{
		{"cloud", storageCloud, 1},
		{"unmarked", storageUnknown, 2}, // one header and one body
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				var a, b int64
				if n, _ := readTestRange(r.Header.Get("Range"), &a, &b); n != 2 || r.Method != http.MethodGet {
					t.Error("unexpected probe", r.Method, r.Header.Get("Range"))
					w.WriteHeader(400)
					return
				}
				send(w, a, b, size)
			}))
			t.Cleanup(srv.Close)
			s := openTestStream(t, srv.URL)
			s.policy.direct = tc.kind
			assertRead(t, s, 0, page)
			s.update(func(m *metrics) { m.Plan = cachePlan{Bytes: 2 * mib} })
			var body *transfer
			for i := int64(1); i <= 12; i++ {
				s.buffer(command{Forward: mib})
				waitFill(t, s)
				// No extra traffic while at the target, even when the decoder's
				// queue temporarily consumes the entire read-ahead budget.
				s.buffer(command{Forward: mib})
				s.buffer(command{Forward: 2 * mib})
				waitFill(t, s)
				if i == 1 {
					body = s.active
				}
				m := s.snapshot()
				if body == nil || s.active != body || body.at != page+i*mib || m.Received != body.at || m.Unique != m.Received || requests.Load() != tc.requests {
					t.Fatalf("cycle %d, got %d requests: %+v", i, requests.Load(), m)
				}
				if i == 6 {
					s.playbackState(true, false)
					s.playbackState(false, false)
				}
				assertRead(t, s, page+(i-1)*mib, mib)
			}
			t.Logf("12 fill/drain cycles, GET count = %d", requests.Load())
		})
	}
}

func TestCompletedFillReleasesCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		send(w, 0, 64*mib-1, 64*mib)
	}))
	t.Cleanup(srv.Close)
	s := openTestStream(t, srv.URL)
	s.policy.direct = storageCloud
	assertRead(t, s, 0, page)
	// Finish the last byte and let the foreground decoder take the same
	// transfer before the fill goroutine has a chance to exit.
	s.mu.Lock()
	defer s.mu.Unlock()
	at := s.active.at
	s.limit = at + 1
	n, err := s.fetch(nil, at, true)
	if err != nil || n != 1 || s.active == nil || s.abortFill != nil {
		t.Fatalf("completed read still cancellable: %v, n=%d err=%v", s.abortFill != nil, n, err)
	}
}

func TestFullBufferOriginClosed(t *testing.T) {
	const size = 64 * mib
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var a, b int64
		readTestRange(r.Header.Get("Range"), &a, &b)
		switch requests.Add(1) {
		case 1:
			// Simulate a node closing the long response while the player is full.
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", size-1, size))
			w.Header().Set("Content-Length", fmt.Sprint(size))
			w.WriteHeader(206)
			data := make([]byte, 2*mib)
			for i := range data {
				data[i] = byte(i % 251)
			}
			w.Write(data)
		case 2:
			if a != 2*mib {
				t.Errorf("restarted at %d", a)
			}
			send(w, a, min(b, size-1), size)
		default:
			t.Error("unnecessary request")
			w.WriteHeader(400)
		}
	}))
	t.Cleanup(srv.Close)
	s := openTestStream(t, srv.URL)
	s.policy.direct = storageCloud
	assertRead(t, s, 0, mib)
	s.update(func(m *metrics) { m.Plan = cachePlan{Bytes: 2 * mib} })
	s.buffer(command{Forward: mib})
	waitFill(t, s)
	assertRead(t, s, mib, mib)
	if requests.Load() != 1 || s.snapshot().Received != 2*mib {
		t.Fatal("premature reconnect", s.snapshot())
	}
	assertRead(t, s, 2*mib, page)
	if m := s.snapshot(); requests.Load() != 2 || m.Received != m.Unique || m.Problem != "" {
		t.Fatal(m)
	}
}
