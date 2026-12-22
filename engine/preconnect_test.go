package main

import (
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

func TestTLSHintSendsNoVideoRequests(t *testing.T) {
	var count, sockets atomic.Int32
	ready := make(chan struct{}, 3)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		if r.ProtoMajor != 2 || r.Method != "GET" || r.Header.Get("X-Emby-Token") != "" {
			t.Error("unexpected request")
		}
		send(w, 0, mib-1, 2*mib)
	}))
	srv.EnableHTTP2 = true
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			sockets.Add(1)
			ready <- struct{}{}
		}
	}
	srv.StartTLS()
	defer srv.Close()
	s := openTestStream(t, "https://panel.invalid")
	s.original, _ = url.Parse(srv.URL + "/v1/stream/movie")
	n := &s.c.node
	n.tls.RootCAs = x509.NewCertPool()
	n.tls.RootCAs.AddCert(srv.Certificate())
	n.remember(s.c.root, s.original)
	n.seen = time.Now().Add(-time.Minute)
	n.prime(s.c.ctx)
	n.prime(s.c.ctx)
	finish := n.begin()
	defer finish()
	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatal("no warm connection")
	}
	if count.Load() != 0 {
		t.Fatal("speculation sent a request")
	}
	assertRead(t, s, 0, mib)
	if sockets.Load() != 1 || count.Load() != 1 {
		t.Fatal("unexpected sockets or requests", sockets.Load(), count.Load())
	}
}
