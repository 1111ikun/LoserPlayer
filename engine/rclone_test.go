package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Optional local A/B test. The upstream is synthetic and confined to loopback.
// Run against an installed rclone binary without opening a real drive.
type meterWriter struct {
	http.ResponseWriter
	counter *atomic.Int64
}

func (w meterWriter) Write(b []byte) (int, error) {
	n, err := w.ResponseWriter.Write(b)
	w.counter.Add(int64(n))
	return n, err
}

type zeros struct{}

func (zeros) ReadAt(p []byte, off int64) (int, error) { clear(p); return len(p), nil }
func TestRcloneSequence(t *testing.T) {
	if os.Getenv("LP_TEST_RCLONE") != "1" {
		t.Skip("optional loopback rclone comparison")
	}
	const length = 128 * mib
	{
		t.Run("longRange", func(t *testing.T) {
			var files, meta, upstreamBytes atomic.Int64
			remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/" {
					meta.Add(1)
					w.Header().Set("Content-Type", "text/html")
					fmt.Fprint(w, "<html><body><a href=\"movie.bin\">movie.bin</a></body></html>")
					return
				}
				if r.URL.Path != "/movie.bin" {
					http.NotFound(w, r)
					return
				}
				if r.Method == "GET" {
					files.Add(1)
				} else {
					meta.Add(1)
				}
				w.Header().Set("Content-Type", "application/octet-stream")
				http.ServeContent(meterWriter{w, &upstreamBytes}, r, "movie.bin", time.Unix(1750000000, 0), io.NewSectionReader(zeros{}, 0, length))
			}))
			defer remote.Close()
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			addr := l.Addr().String()
			l.Close()
			cmd := exec.Command("rclone", "serve", "http", ":http:", "--http-url", remote.URL+"/", "--config", os.DevNull, "--addr", addr, "--buffer-size", "32M", "--vfs-cache-mode", "off", "--vfs-read-chunk-size", "64M", "--vfs-read-chunk-size-limit", "1G", "--dir-cache-time", "10m", "--log-level", "ERROR")
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "NO_PROXY=127.0.0.1"}
			var log strings.Builder
			cmd.Stderr = &log
			if err = cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				cmd.Process.Kill()
				cmd.Wait()
				if log.Len() > 0 {
					t.Log(log.String()[:min(480, log.Len())])
				}
			}()
			for i := 0; i < 120; i++ {
				conn, e := net.DialTimeout("tcp", addr, 50*time.Millisecond)
				if e == nil {
					conn.Close()
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
			s := openTestStream(t, "http://"+addr)
			s.policy.direct = storageCloud
			s.original, _ = url.Parse("http://" + addr + "/movie.bin")
			s.session.Duration = 320 * 10000000
			s.prefs = defaults()
			buf := make([]byte, 128<<10)
			for off := int64(0); off < length; {
				n, err := s.readAt(buf, off)
				if err != nil || n == 0 {
					t.Fatal(off, n, err)
				}
				off += int64(n)
			}
			m := s.snapshot()
			s.close()
			t.Logf("player GETs=%d upstream GETs=%d metadata requests=%d body bytes=%d remote bytes=%d", m.Requests, files.Load(), meta.Load(), m.Received, upstreamBytes.Load())
			if m.Requests != 1 || m.Received != length || files.Load() == 0 {
				t.Fatal(m)
			}
		})
	}
}
