package main

import (
	"context"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"testing"
)

func TestEdgeBoundaries(t *testing.T) {
	for s, want := range map[string]bool{"104.16.0.1": true, "104.28.1.1": false, "127.0.0.1": false, "2606:4700::a": true, "::1": false} {
		if cfAddress(netip.MustParseAddr(s)) != want {
			t.Fatal(s)
		}
	}
	for _, raw := range []string{"https://127.0.0.1", "http://localhost", "https://example.org:4430", "http://user@a.example"} {
		if _, e := cfTarget(raw); e == nil {
			t.Fatal(raw)
		}
	}
	a, _ := serverURL("https://Media.Example:443/lib/emby/")
	b, _ := serverURL("https://media.example/lib")
	c, _ := serverURL("https://media.example/lib2")
	if serverKey(a) != serverKey(b) || serverKey(b) == serverKey(c) {
		t.Fatal("server scoping")
	}
	r := routeRules{PageIP: "104.16.1.1", VideoOrigin: "https://cdn.example", VideoIP: "104.16.2.1"}
	if err := r.validate(a); err != nil {
		t.Fatal(err)
	}
	pair, err := buildPair(a, r, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer pair.close()
	for _, raw := range []string{"https://other.example", "https://media.example:8443", "http://media.example", "https://evilmedia.example"} {
		u, _ := url.Parse(raw)
		if pair.page.transport(u) != pair.page.normal || pair.video.transport(u) != pair.video.normal {
			t.Fatal("pin leaked to " + raw)
		}
	}
	if pair.page.transport(b) != pair.page.pinned || pair.video.transport(b) != pair.video.normal {
		t.Fatal("wrong pinned route")
	}
	r.VideoOrigin = "https://cdn.example/movie?secret=123"
	if r.validate(a) == nil {
		t.Fatal("accepted signed URL")
	}
}
func TestPinnedTransportKeepsTLSAndHost(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Host, "example.com:") || r.TLS.ServerName != "example.com" || r.Header.Get("X-Emby-Token") != "" || r.URL.Path != "/cdn-cgi/trace" {
			t.Error("lost host or sent credentials")
		}
		fmt.Fprint(w, "h=example.com\ncolo=HKG\n")
	}))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	u, _ := url.Parse("https://example.com:" + port + "/sub")
	tr := routeTransport(nil, "127.0.0.1")
	defer tr.CloseIdleConnections()
	tr.TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	tr.TLSClientConfig.RootCAs = x509.NewCertPool()
	tr.TLSClientConfig.RootCAs.AddCert(srv.Certificate())
	colo, _, err := traceOnce(context.Background(), tr, u)
	if err != nil || colo != "HKG" {
		t.Fatal(colo, err)
	}
	u.Host = "bad.invalid:" + port
	if _, _, err := traceOnce(context.Background(), tr, u); err == nil {
		t.Fatal("accepted mismatched certificate")
	}
}
func TestPublicEdgeOptIn(t *testing.T) {
	if os.Getenv("LP_TEST_CF") != "1" {
		t.Skip("optional Cloudflare HTTPS and throughput sample")
	}
	target := os.Getenv("LP_TEST_CF_TARGET")
	if target == "" {
		target = "https://www.cloudflare.com"
	}
	u, err := cfTarget(target)
	if err != nil {
		t.Fatal(err)
	}
	out, err := runEdgeTest(context.Background(), u, nil, "", nil)
	r := out.Results
	if err != nil {
		t.Fatal(err)
	}
	for i, row := range r {
		if !netip.MustParseAddr(row.IP).Is4() || row.Bytes < minSample || row.Mbps <= 0 || i > 0 && row.Mbps > r[i-1].Mbps {
			t.Fatal("not ordered by valid download sample", r)
		}
	}
	t.Log("verified", len(r), "first", r[0], out.Notice)
}
