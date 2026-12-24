package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPlatformAndIdentityRestore(t *testing.T) {
	isolate(t)
	ua := map[string]bool{}
	for _, platform := range []string{"Android Mobile", "Android TV", "Windows"} {
		value := platformAgent(platform)
		if !strings.Contains(value, platform) || ua[value] {
			t.Fatalf("UA %v", value)
		}
		ua[value] = true
	}
	for _, tc := range []struct {
		code   int
		id     string
		me, ok bool
	}{{200, "u", false, true}, {200, "other", false, false}, {404, "u", true, true}, {500, "u", true, true}, {401, "u", false, false}} {
		var fallback atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" || r.Header.Get("X-Emby-Token") != "fixture" || r.UserAgent() != agent {
				t.Error("incorrect restoration")
			}
			switch r.URL.Path {
			case "/emby/Users/u":
				w.WriteHeader(tc.code)
			case "/emby/Users/Me":
				fallback.Store(true)
			default:
				t.Error("unexpected auth request", r.URL.Path)
			}
			fmt.Fprintf(w, "{\"Id\":%q}", tc.id)
		}))
		c, e := newClient(srv.URL)
		if e != nil {
			t.Fatal(e)
		}
		c.user = "u"
		c.token = "fixture"
		e = c.resumeIdentity(context.Background())
		srv.Close()
		if (e == nil) != tc.ok || fallback.Load() != tc.me {
			t.Errorf("%+v, err %v", tc, e)
		}
	}
}

func TestNodeTestingIsIsolated(t *testing.T) {
	isolate(t)
	var log traffic
	endpoint := testProxy(t, "isolated", &log)
	q := command{Server: "http://public.invalid:8096", Kind: "node", Password: endpoint + "#sample"}
	model := netDo(t, q).(map[string]any)
	q.Kind = "test-nodes"
	q.Password = ""
	q.ID = model["Focus"].(string)
	result := netDo(t, q).(nodeReport)
	if len(result.Checks) != 1 || !result.Checks[0].OK || !strings.Contains(log.read(), "/emby/System/Info/Public") {
		t.Fatal(result, log.read())
	}
	q.Kind = "get"
	if netDo(t, q).(map[string]any)["Rules"] != (routeRules{}) {
		t.Error("test selected a node")
	}
	panel, _ := url.Parse(q.Server)
	if checkNode(context.Background(), panel, proxyNode{}).OK {
		t.Error("invalid adapter marked healthy")
	}
}

func TestFeedRequiresExplicitFallback(t *testing.T) {
	const pin = "104.16.0.2"
	for _, status := range []int{200, 401, 403, 404, 429, 503} {
		var direct, probes, retry atomic.Int32
		u, _ := url.Parse("https://sub.example/secret?value=neverlog")
		factory := func(ip string) *http.Transport {
			tr := baseTransport()
			tr.ForceAttemptHTTP2 = false
			tr.TLSNextProto = nil
			tr.Protocols = new(http.Protocols)
			tr.Protocols.SetHTTP1(true)
			tr.RegisterProtocol("https", edgeRoundTrip(func(req *http.Request) (*http.Response, error) {
				if req.Header.Get("Referer") != "" || req.Header.Get("X-Emby-Token") != "" || req.Host != "sub.example" {
					t.Error("wrong feed headers")
				}
				body := "http://127.0.0.1:9999#mock"
				code := 200
				if req.URL.Path == "/cdn-cgi/trace" {
					if ip != pin || req.URL.RawQuery != "" {
						t.Error("probe leaked the subscription path or key")
					}
					probes.Add(1)
					body = "h=sub.example\ncolo=HKG\n"
				} else if req.URL.String() != u.String() {
					t.Error("unexpected subscription request")
				} else if ip == "" {
					direct.Add(1)
					code = status
				} else {
					retry.Add(1)
					if ip != pin {
						t.Error("wrong fallback IP")
					}
				}
				return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
			}))
			return tr
		}
		normal := factory("")
		nodes, _, e := feedRequest(context.Background(), u, normal, "feed", time.Second)
		normal.CloseIdleConnections()
		if direct.Load() != 1 || probes.Load() != 0 || retry.Load() != 0 || (e == nil) != (status == 200) {
			t.Fatalf("unexpected automatic retry %d", status)
		}
		if status == 200 {
			continue
		}
		nodes, ip, e := cfSubscription(context.Background(), u, "feed", []string{pin}, func(p edgeProgress) {
			if strings.Contains(p.Notice, "neverlog") {
				t.Error("secret in notice")
			}
		}, func(context.Context, string) []string { return []string{pin, "127.0.0.1", "2606:4700::1"} }, factory)
		if direct.Load() != 1 {
			t.Fatal("missing direct attempt")
		}
		if e != nil || len(nodes) != 1 || ip != pin || probes.Load() != 1 || retry.Load() != 1 {
			t.Error("pinned retry failed", e, probes.Load(), retry.Load())
		}
	}
}

func TestCancelledReplayDuringStopped(t *testing.T) {
	isolate(t)
	prefs := defaults()
	prefs.Directory = t.TempDir()
	if _, e := saveSettings(prefs); e != nil {
		t.Fatal(e)
	}
	var auth, video atomic.Int32
	waiting, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/PlaybackInfo"):
			auth.Add(1)
			fmt.Fprint(w, "{\"MediaSources\":[{\"Id\":\"v1\",\"DirectStreamUrl\":\"/stream\",\"Size\":33554432}]}")
		case strings.HasSuffix(r.URL.Path, "/Stopped"):
			close(waiting)
			<-release
			w.WriteHeader(http.StatusNoContent)
		default:
			video.Add(1)
			var a, b int64
			readTestRange(r.Header.Get("Range"), &a, &b)
			w.Header().Set("ETag", "v1")
			send(w, a, min(b, 32*mib-1), 32*mib)
		}
	}))
	defer srv.Close()
	c, e := newClient(srv.URL)
	if e != nil {
		t.Fatal(e)
	}
	c.user = "fixture"
	c.loginID = 77
	play := func(position int64) *stream {
		v, e := c.play(command{ID: "partial", Source: "v1", Position: position})
		if e != nil {
			t.Fatal(e)
		}
		s := lookup(v.(playback).Key)
		t.Cleanup(func() { s.close(); live.Delete(s.session.Key) })
		return s
	}
	first := play(0)
	assertRead(t, first, 0, 128<<10)
	first.validated = time.Now().Add(-30 * time.Minute)
	assertRead(t, first, 12*mib, 256<<10)
	first.cancel()
	reported := make(chan error, 1)
	go func() { reported <- first.report(command{Event: "Stopped", Position: 12345678}) }()
	// Keep Stopped blocked through the replay assertions, then let the
	// client finish writing its sync result before TempDir is removed.
	defer func() {
		close(release)
		if err := <-reported; err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-waiting:
	case <-time.After(time.Second):
		t.Fatal("expected Stopped request")
	}
	sent := video.Load()
	start := time.Now()
	second := play(12345678)
	assertRead(t, second, 0, 32<<10)
	assertRead(t, second, 12*mib+8192, 64<<10)
	m := second.snapshot()
	if auth.Load() != 2 || sent != video.Load() || m.Requests != 0 || m.Reused != 96<<10 || second.cache.memory {
		t.Fatal(auth.Load(), sent, video.Load(), m)
	}
	t.Logf("reopen, header and resume reads: %s, reused=%d, media requests=%d (Stopped still blocked)", time.Since(start), m.Reused, m.Requests)
}

func TestRecentVersionsScopeAndExpiry(t *testing.T) {
	isolate(t)
	c, e := newClient("https://fixture.invalid")
	if e != nil {
		t.Fatal(e)
	}
	c.loginID = 1
	route := c.network.active.Load()
	s := &stream{c: c, versionRoute: route, size: 42, tag: "a", cache: disk{store: &videoFile{saved: true}}}
	idx := videoIndex{Size: 42, Tag: "a"}
	for i := 0; i < 10; i++ {
		s.cacheKey = fmt.Sprint(i)
		s.validated = time.Now()
		s.rememberVersion()
	}
	if c.validatedVideo("8", idx) == nil || c.validatedVideo("1", idx) != nil {
		t.Fatal("wrong recent list")
	}
	if c.validatedVideo("9", videoIndex{Size: 42, Tag: "b"}) != nil {
		t.Fatal("accepted mismatched file")
	}
	c.network.active.Store(&networkPair{})
	if c.validatedVideo("9", idx) != nil {
		t.Fatal("accepted mismatched route")
	}
	c.network.active.Store(route)
	s.cacheKey = "expired"
	s.validated = time.Now().Add(-versionWindow - time.Second)
	s.rememberVersion()
	if c.validatedVideo("expired", idx) != nil {
		t.Fatal("accepted old validation")
	}
}
