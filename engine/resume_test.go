package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestResumeWhileChecking(t *testing.T) {
	for _, test := range []string{"partial", "denied", "changed", "cancel", "cold", "prefix", "new-version", "restart", "cold-restart", "restart-denied"} {
		t.Run(test, func(t *testing.T) {
			isolate(t)
			prefs := defaults()
			prefs.InstantResume = test == "cold" || test == "denied" || strings.Contains(test, "restart")
			prefs.Directory = t.TempDir()
			if _, e := saveSettings(prefs); e != nil {
				t.Fatal(e)
			}
			checking := make(chan struct{})
			unblock := make(chan struct{})
			var once sync.Once
			release := func() { once.Do(func() { close(unblock) }) }
			var calls, video, reports atomic.Int32
			const size = 32 * mib
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				block := func() {
					close(checking)
					select {
					case <-unblock:
					case <-r.Context().Done():
					}
				}
				switch r.URL.Path {
				case "/emby/Items/film/PlaybackInfo":
					n := calls.Add(1)
					if n == 2 && test != "prefix" {
						block()
					}
					if n == 2 && (test == "denied" || test == "restart-denied") {
						w.WriteHeader(403)
						return
					}
					length := size
					if n == 2 && test == "new-version" {
						length++
					}
					fmt.Fprintf(w, `{"PlaySessionId":"session%d","MediaSources":[{"Id":"v","Size":%d,"DirectStreamUrl":"/video?session=%d"}]}`, n, length, n)
				case "/emby/Sessions/Playing":
					reports.Add(1)
					body, _ := io.ReadAll(r.Body)
					if !strings.Contains(string(body), "session2") {
						t.Error("wrong session")
					}
					w.WriteHeader(204)
				case "/video":
					var a, b int64
					readTestRange(r.Header.Get("Range"), &a, &b)
					if calls.Load() == 2 && r.URL.Query().Get("session") != "2" {
						t.Error("stale URL")
					}
					if calls.Load() == 2 && test == "prefix" && a == 0 {
						block()
					}
					video.Add(1)
					if calls.Load() == 2 && test == "changed" {
						w.Header().Set("ETag", "new")
					}
					send(w, a, min(size-1, b), size)
				default:
					t.Errorf("unexpected %s", r.URL.Path)
				}
			}))
			t.Cleanup(server.Close)
			defer release()
			clientForPlay := func() *client {
				c, err := newClient(server.URL)
				if err != nil {
					t.Fatal(err)
				}
				c.user = "a"
				c.loginID = 7
				return c
			}
			c := clientForPlay()
			play := func(pos int64) *stream {
				v, err := c.play(command{FastResume: !prefs.InstantResume, UseResumeSetting: prefs.InstantResume, ID: "film", Source: "v", Position: pos})
				if err != nil {
					t.Fatal(err)
				}
				s := lookup(v.(playback).Key)
				t.Cleanup(func() { s.close(); live.Delete(s.session.Key) })
				return s
			}
			first := play(0)
			assertRead(t, first, 0, 256<<10)
			assertRead(t, first, 12*mib, 256<<10)
			first.close()
			if test == "cold" || test == "prefix" || test == "cold-restart" {
				c = clientForPlay()
				if test == "cold" || test == "cold-restart" {
					c.lastDetail.store("film", []source{{Id: "v", Size: size}})
				}
			}
			sent := video.Load()
			started := time.Now()
			guard := time.AfterFunc(3*time.Second, release)
			defer guard.Stop()
			position := int64(12345678)
			if strings.Contains(test, "restart") {
				position = 0
			}
			s := play(position)
			select {
			case <-checking:
			case <-time.After(time.Second):
				t.Fatal("no fresh validation")
			}
			assertRead(t, s, 0, 16<<10)
			assertRead(t, s, 12*mib+1024, 64<<10)
			if !s.snapshot().Checking || s.snapshot().Reused < 80<<10 || time.Since(started) > 2*time.Second {
				t.Fatal(s.snapshot())
			}
			t.Logf("header + partial resume before releasing network: %v", time.Since(started))
			read, report := make(chan error, 1), make(chan error, 1)
			go func() { _, e := s.readAt(make([]byte, 512), 21*mib); read <- e }()
			go func() { report <- s.report(command{Event: "Start"}) }()
			s.buffer(command{Ready: true, Buffered: 1})
			select {
			case <-read:
				t.Fatal("read gap before verification")
			case <-report:
				t.Fatal("reported before validation")
			case <-time.After(20 * time.Millisecond):
			}
			if sent != video.Load() || reports.Load() != 0 {
				t.Fatal("leaked requests")
			}
			if test == "cancel" {
				s.cancel()
			}
			release()
			e1, e2 := <-read, <-report
			if test == "denied" || test == "restart-denied" || test == "changed" || test == "cancel" || test == "new-version" {
				if e1 == nil || e2 == nil || reports.Load() != 0 {
					t.Fatal(e1, e2, s.snapshot())
				}
				if _, err := s.readAt(make([]byte, 512), 0); err == nil {
					t.Fatal("continued after failed check")
				}
				if test != "cancel" && !s.snapshot().Rejected {
					t.Fatal("UI did not see rejection")
				}
				if test != "changed" && video.Load() != sent {
					t.Fatal("network on denied or canceled request")
				}
				if test == "changed" {
					s.close()
					retry := play(12345678)
					if retry.snapshot().Reused != 0 {
						t.Fatal("stale cache on retry")
					}
				}
			} else if e1 != nil || e2 != nil || reports.Load() != 1 || s.snapshot().Checking {
				t.Fatal(e1, e2, s.snapshot())
			}
		})
	}
}
