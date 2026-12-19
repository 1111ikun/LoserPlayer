package main

import (
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

// The signature is deliberately opaque. Re-encoding the path, reordering
// query parameters or normalizing '+' would invalidate the origin's URL.
const fixtureNodePath = "/play%2Fitem/stream?md5=sig&dir=A%2fb%2Bcd%3D&key=abc+def&userid=fixture&DeviceId=d&server=1"

func assertMediaHeaders(t *testing.T, r *http.Request) {
	t.Helper()
	for _, header := range []string{"X-Emby-Token", "X-Emby-Authorization", "Authorization", "Cookie", "Referer", "X-Loser-Subtitle-Format"} {
		if r.Header.Get(header) != "" {
			t.Errorf("leaked panel header %s", header)
		}
	}
	if r.UserAgent() != agent {
		t.Error("missing platform UA")
	}
}

func TestPlaybackTargets(t *testing.T) {
	isolate(t)
	for _, scheme := range []string{"http", "https"} {
		c, e := newClient(scheme + "://portal.invalid/base")
		if e != nil {
			t.Fatal(e)
		}
		defer c.http.CloseIdleConnections()
		for _, host := range []string{"portal.invalid", "cdn.invalid:8100", "192.0.2.24:8080", "[2001:db8::75]:8998"} {
			for _, prefix := range []string{"http:", "https:", ""} {
				raw := prefix + "//" + host + fixtureNodePath
				want := raw
				if prefix == "" {
					want = scheme + ":" + want
				}
				u, e := c.resolveURL(raw, true)
				if e != nil || u.String() != want {
					t.Errorf("target %s => %v %v", raw, u, e)
				}
			}
		}
		if u, e := c.resolveURL(fixtureNodePath, true); e != nil || u.String() != c.root.String()+fixtureNodePath {
			t.Error("relative signature changed", u, e)
		}
		for _, raw := range []string{"", "http://", "file:///video", "ftp://cdn.invalid/a", "https://name:pass@host.invalid/stream"} {
			if _, e := c.resolveURL(raw, true); e == nil {
				t.Errorf("accepted invalid target %s", raw)
			}
		}
		if scheme == "https" {
			unencrypted, _ := url.Parse("http://other.invalid/x")
			if _, e := c.resolve(unencrypted.String()); e == nil || allowedTarget(c.root, unencrypted) {
				t.Fatal("non media policy was relaxed")
			}
		}
	}
}

func TestMixedPlaybackRedirects(t *testing.T) {
	isolate(t)
	for _, mode := range []string{"https-http", "http-https-http", "https-http-direct"} {
		t.Run(mode, func(t *testing.T) {
			var media, entry atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assertMediaHeaders(t, r)
				if r.URL.Path == "/caption" {
					fmt.Fprint(w, "WEBVTT\n\n")
					return
				}
				if r.RequestURI != fixtureNodePath {
					t.Errorf("changed signed URI %s", r.RequestURI)
				}
				var a, b int64
				if _, e := readTestRange(r.Header.Get("Range"), &a, &b); e != nil {
					t.Error("missing Range")
					w.WriteHeader(400)
					return
				}
				media.Add(1)
				send(w, a, min(b, 32*mib-1), 32*mib)
			}))
			defer upstream.Close()
			target := upstream.URL + fixtureNodePath
			if mode == "https-http" {
				target = strings.Replace(target, "127.0.0.1", "localhost", 1)
			}
			middle := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assertMediaHeaders(t, r)
				if r.Header.Get("Range") == "" {
					t.Error("lost Range on upgrade")
				}
				w.Header().Set("Location", target)
				w.Header().Set("Cache-Control", "private, max-age=300")
				w.WriteHeader(307)
			}))
			defer middle.Close()
			tlsPanel := mode != "http-https-http"
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-Emby-Token") != "secret" {
					t.Error("expected auth on panel")
				}
				if strings.HasSuffix(r.URL.Path, "/PlaybackInfo") {
					direct := "/Videos/123/stream"
					if mode == "https-http-direct" {
						direct = target
					}
					fmt.Fprintf(w, "{\"MediaSources\":[{\"Id\":\"v1\",\"Size\":33554432,\"DirectStreamUrl\":%q}]}", direct)
					return
				}
				if r.URL.Path == "/Subtitles/2" {
					w.Header().Set("Location", upstream.URL+"/caption")
					w.WriteHeader(302)
					return
				}
				entry.Add(1)
				if tlsPanel {
					w.Header().Set("Location", target)
				} else {
					w.Header().Set("Location", middle.URL+"/jump")
				}
				w.Header().Set("Cache-Control", "private, max-age=300")
				w.WriteHeader(302)
			})
			panel := httptest.NewUnstartedServer(handler)
			if tlsPanel {
				panel.StartTLS()
			} else {
				panel.Start()
			}
			defer panel.Close()
			c, e := newClient(panel.URL)
			if e != nil {
				t.Fatal(e)
			}
			defer c.http.CloseIdleConnections()
			c.user = "tester"
			c.token = "secret"
			c.device = "demo"
			c.node.tls.RootCAs = x509.NewCertPool()
			c.node.tls.RootCAs.AddCert(middle.Certificate())
			if tlsPanel {
				c.node.tls.RootCAs.AddCert(panel.Certificate())
			}
			p, e := c.play(command{ID: "123", Source: "v1"})
			if e != nil {
				t.Fatal(e)
			}
			s := lookup(p.(playback).Key)
			defer live.Delete(s.session.Key)
			defer s.close()
			assertRead(t, s, 0, 16<<10)
			assertRead(t, s, 15*mib, 4096)
			stats := s.snapshot()
			if media.Load() != 2 || entry.Load() > 1 || stats.Redirects != map[string]int64{"https-http": 1, "http-https-http": 2, "https-http-direct": 0}[mode] {
				t.Fatal(media.Load(), entry.Load(), stats)
			}
			if tlsPanel && !strings.Contains(stats.ReadPolicy, "HTTP 明文") {
				t.Error("missing HTTP label")
			}
			for _, sub := range []string{"/Subtitles/2", upstream.URL + "/caption"} {
				if data, e := c.asset(c.ctx, sub, 1024); e != nil || !strings.Contains(string(data), "WEBVTT") {
					t.Fatal("subtitle", e)
				}
			}
			if tlsPanel {
				if _, e := c.fetchAsset(c.ctx, "/Subtitles/2", 1024, &imageRecord{}); e == nil {
					t.Error("image downgrade accepted")
				}
			}
		})
	}
}

func TestPlaybackIPv6Loopback(t *testing.T) {
	isolate(t)
	l, e := net.Listen("tcp6", "[::1]:0")
	if e != nil {
		t.Skip("IPv6 loopback unavailable")
	}
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assertMediaHeaders(t, r)
		if r.RequestURI != "/different/route?signature=a%2Fb" || r.Header.Get("Range") == "" {
			t.Error("lost target or Range")
		}
		send(w, 0, 127, 128)
	}))
	upstream.Listener.Close()
	upstream.Listener = l
	upstream.Start()
	defer upstream.Close()
	panel := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", upstream.URL+"/different/route?signature=a%2Fb")
		w.WriteHeader(302)
	}))
	defer panel.Close()
	s := openTestStream(t, panel.URL)
	s.c.node.tls.RootCAs = x509.NewCertPool()
	s.c.node.tls.RootCAs.AddCert(panel.Certificate())
	assertRead(t, s, 0, 128)
	if m := s.snapshot(); m.Requests != 2 || m.Redirects != 1 {
		t.Fatal(m)
	}
}
