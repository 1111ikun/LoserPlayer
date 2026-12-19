package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type edgeRoundTrip func(*http.Request) (*http.Response, error)

func (f edgeRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestEdgeSamplesAreOnlyIPv4(t *testing.T) {
	seed := netip.MustParseAddr("104.16.3.7")
	ips := sampleIPv4([]netip.Addr{netip.MustParseAddr("2606:4700::10"), seed, seed, netip.MustParseAddr("192.168.0.1")})
	if len(ips) != 256 || ips[0] != seed.String() {
		t.Fatal("wrong candidate pool")
	}
	seen := map[netip.Addr]bool{}
	for _, v := range ips {
		a := netip.MustParseAddr(v)
		if !a.Is4() || seen[a] || !cfAddress(a) || a.As4()[3] == 0 || a.As4()[3] == 255 {
			t.Fatal(v)
		}
		seen[a] = true
	}
	for _, p := range cfRanges {
		if !slices.ContainsFunc(ips, func(s string) bool { return p.Contains(netip.MustParseAddr(s)) }) {
			t.Fatal("no coverage", p)
		}
	}
}

func TestEdgeHandshakeAndShortlist(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, c := range []struct {
			lost  int
			delay time.Duration
			ok    bool
		}{
			{0, 100 * time.Millisecond, true}, {2, 500 * time.Millisecond, true}, {3, 50 * time.Millisecond, false}, {0, 600 * time.Millisecond, false},
		} {
			count := 0
			dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
				if network != "tcp4" || addr != "104.16.0.1:8080" {
					t.Fatal(network, addr)
				}
				count++
				if count <= c.lost {
					<-ctx.Done()
					return nil, ctx.Err()
				}
				time.Sleep(c.delay)
				a, b := net.Pipe()
				b.Close()
				return a, nil
			}
			result, ok := tcpSample(context.Background(), dial, "104.16.0.1", "8080")
			if ok != c.ok || count > 4 || ok && (result.OK != 4-c.lost || result.MS != int(c.delay.Milliseconds())) {
				t.Fatal(c, count, result, ok)
			}
		}
	})
	var r []edgeResult
	for i := range 30 {
		r = append(r, edgeResult{IP: fmt.Sprintf("104.16.0.%d", i+1), MS: i, OK: 4}, edgeResult{IP: fmt.Sprintf("104.16.%d.254", i+1), MS: i + 10, OK: 4})
	}
	shortlist := keepEdges(r)
	if len(shortlist) != 24 || shortlist[0].IP != "104.16.0.1" || shortlist[1].IP != "104.16.1.254" {
		t.Fatal(shortlist)
	}
}

func TestEdgeValidateActualHTTP(t *testing.T) {
	u, _ := cfTarget("http://example.com:8080/emby")
	for _, tc := range []struct {
		code     int
		location string
		valid    bool
	}{
		{200, "", true}, {403, "", false}, {301, "https://example.com/cdn-cgi/trace", true}, {302, "https://other.example.com", false},
	} {
		var got []string
		tr := edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
			got = append(got, r.URL.String())
			if r.Header.Get("X-Emby-Token") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
				t.Fatal("unexpected auth")
			}
			status := 200
			if r.URL.Scheme == "http" {
				status = tc.code
			}
			return &http.Response{StatusCode: status, Request: r, Header: http.Header{"Location": {tc.location}, "Cf-Ray": {"abc-LAX"}}, Body: io.NopCloser(strings.NewReader("h=example.com\n"))}, nil
		})
		r, e := verifyEdge(context.Background(), u, tr, edgeResult{IP: "104.16.0.1"})
		if (e == nil) != tc.valid || tc.valid && r.Colo != "LAX" || !slices.Equal(got, []string{"https://example.com/cdn-cgi/trace", "http://example.com:8080/cdn-cgi/trace"}) {
			t.Fatal(tc, got, r, e)
		}
	}
}

func TestEdgeURLSafety(t *testing.T) {
	for _, raw := range []string{"http://example.org/file", "https://a:b@example.org/test", "https://example.org/file?api_key=secret", "https://1.1.1.1/file", "https://example.org:2087/test", "https://example.org/file#token", "https://[2606:4700::123]/file"} {
		if _, e := edgeFile(raw); e == nil || strings.Contains(e.Error(), "secret") {
			t.Fatal("unsafe public test input")
		}
	}
	raw := "https://example.org/files/test.bin"
	if s, e := edgeFile(raw); e != nil || s != raw {
		t.Fatal(e)
	}
}

type edgeReadFunc func([]byte) (int, error)

func (f edgeReadFunc) Read(b []byte) (int, error) { return f(b) }

func TestEdgePayloadAndTimeWindow(t *testing.T) {
	for _, label := range []string{"blocked", "html", "hidden-html", "short", "burst", "cut", "stall", "cancel", "window", "dynamic", "chunked"} {
		t.Run(label, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				tr := edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
					if r.Method != "GET" || r.Header.Get("Accept-Encoding") != "identity" || r.Header.Get("Authorization") != "" || r.URL.String() != speedURL {
						t.Fatal("unsafe speed request")
					}
					step := 0
					resp := &http.Response{StatusCode: 200, ContentLength: 8 * minSample, Header: http.Header{"Content-Type": {"application/octet-stream"}}}
					switch label {
					case "blocked":
						resp.StatusCode = 403
					case "html":
						resp.Header.Set("Content-Type", "text/html")
					case "short":
						resp.ContentLength = 1400
					case "chunked":
						resp.ContentLength = -1
					}
					resp.Body = io.NopCloser(edgeReadFunc(func(b []byte) (int, error) {
						step++
						if step > 1 {
							switch label {
							case "cut":
								return 0, io.ErrUnexpectedEOF
							case "stall":
								<-r.Context().Done()
								return 0, r.Context().Err()
							case "cancel":
								cancel()
								return 0, context.Canceled
							}
						}
						if label == "window" && step == 40 {
							<-r.Context().Done()
							return 0, r.Context().Err()
						}
						if step == 9 && label != "window" {
							return 0, io.EOF
						}
						if label != "burst" {
							time.Sleep(100 * time.Millisecond)
						}
						if label == "hidden-html" {
							copy(b, []byte("<html>login page"))
						}
						return len(b), nil
					}))
					return resp, nil
				})
				rate, n, err := downloadEdge(ctx, tr, speedURL, downloadBytes)
				switch label {
				case "window":
					if err != nil || rate <= 0 || n != 39*minSample {
						t.Fatal(n, rate, err)
					}
				case "dynamic", "chunked":
					if err != nil || n != 8*minSample || rate < 5 || rate > 6 {
						t.Fatal(n, rate, err)
					}
				default:
					if err == nil || rate != 0 {
						t.Fatal("invalid payload accepted", rate, n)
					}
				}
			})
		})
	}
}

func TestEdgeRecoverAfterFirstEightFailed(t *testing.T) {
	rows := make([]edgeResult, 24)
	for i := range rows {
		rows[i] = edgeResult{IP: fmt.Sprintf("104.16.0.%d", i+1), OK: 4, MS: i}
	}
	tries := 0
	var early edgeProgress
	out, err := measureEdges(context.Background(), rows, func(_ context.Context, _ string, limit int64, h1 bool) (float64, int64, error) {
		tries++
		if tries == 1 && !h1 || tries == 2 && h1 {
			t.Fatal("protocol retry missing")
		}
		if tries <= 8 {
			return 0, 0, edgeStatus(403)
		}
		return float64(tries * 8), min(limit, int64(2*mib)), nil
	}, func(p edgeProgress) {
		if len(p.Results) == 2 {
			early = p
		}
	})
	if err != nil || tries != 16 || len(out.Results) != 8 || out.Results[0].IP != rows[15].IP || early.Results[0].IP != rows[9].IP || !strings.Contains(out.Notice, "403") {
		t.Fatal(out, early, err)
	}
	empty, err := measureEdges(context.Background(), rows, func(_ context.Context, _ string, limit int64, _ bool) (float64, int64, error) {
		return 0, limit, errEdgeStall
	}, nil)
	if err == nil || len(empty.Results) != 0 || !strings.Contains(err.Error(), "下载测试 8 个") {
		t.Fatal("budget or invalid fallback", empty, err)
	}
}

func TestEdgeProgressIsolation(t *testing.T) {
	id := int64(9001)
	ctx, finish := beginNetworkTask(id)
	defer finish()
	publishEdgeProgress(id, edgeProgress{Notice: "first"})
	publishEdgeProgress(id-1, edgeProgress{Notice: "late"})
	read := func(key int64) string {
		return netDo(t, command{Kind: "edge-progress", Key: key}).(edgeProgress).Notice
	}
	if read(id) != "first" || read(id-1) != "" || ctx.Err() != nil {
		t.Fatal("poll clobbered active task")
	}
	netDo(t, command{Key: id, Kind: "cancel"})
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal("test still running")
	}
}

func TestEdgeBoundedFile(t *testing.T) {
	const limit = 5 * mib
	payload := bytes.NewReader(make([]byte, 2*limit))
	tr := edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, ContentLength: payload.Size(), Body: io.NopCloser(payload)}, nil
	})
	rate, n, e := downloadEdge(context.Background(), tr, speedURL, limit)
	if e != nil || rate <= 0 || n != limit || payload.Len() != limit {
		t.Fatal(e, n, payload.Len())
	}
}

func TestCFProxyOnlyUsesSelectedExit(t *testing.T) {
	isolate(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		addr, port, err := net.SplitHostPort(r.Host)
		a, pe := netip.ParseAddr(addr)
		if r.Method != "CONNECT" || err != nil || pe != nil || !a.Is4() || !cfAddress(a) || port != "443" || r.Header.Get("X-Emby-Token") != "" {
			t.Error("non-IPv4 or unpinned request")
		}
		hits.Add(1)
		w.WriteHeader(502)
	}))
	defer srv.Close()
	endpoint := "https://no-local-dns.invalid"
	id := addProxy(t, endpoint, srv.URL)
	q := command{Op: "network", Key: 203, Kind: "edges", Server: endpoint, Source: "video", Rules: routeRules{VideoOrigin: "https://cdn.invalid", Video: id}}
	if _, e := dispatch(q); e == nil || !strings.Contains(e.Error(), "域名验证") || hits.Load() != 32 {
		t.Fatal("did not use proxy for every test", e, hits.Load())
	}
	u, _ := serverURL(endpoint)
	networkMu.Lock()
	db, e := loadNetwork()
	networkMu.Unlock()
	if e != nil {
		t.Fatal(e)
	}
	pair, e := buildPair(u, routeRules{Page: id, PageIP: "104.16.0.1", Video: "direct"}, db, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer pair.close()
	if pair.video.pinned != nil || pair.page.pinned == nil {
		t.Fatal("proxy pin leaked to explicit direct connection")
	}
}

func TestEdgeRateLimitStopsDownloads(t *testing.T) {
	n := 0
	rows := make([]edgeResult, 20)
	_, err := measureEdges(context.Background(), rows, func(_ context.Context, _ string, _ int64, _ bool) (float64, int64, error) {
		n++
		return 0, 0, edgeStatus(429)
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "429") || n != 1 {
		t.Fatal("ignored rate limit", n, err)
	}
}
