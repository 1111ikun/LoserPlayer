package main

import (
	"context"
	"crypto/tls"
	"net"
	"net/url"
	"sync"
	"time"
)

// A hint is only a previously validated host:port, never a signed URL. It is
// scoped to this login. Details may start TLS, never an HTTP request.
type nodeHint struct {
	mu        sync.Mutex
	addr      string
	seen      time.Time
	lastPrime time.Time
	tls       *tls.Config
	pending   *preconnect
}
type preconnect struct {
	addr   string
	ready  chan net.Conn
	cancel context.CancelFunc
}

func (n *nodeHint) remember(panel, node *url.URL) {
	if node.Scheme != "https" || node.Host == panel.Host {
		return
	}
	p := node.Port()
	if p == "" {
		p = "443"
	}
	n.mu.Lock()
	n.addr = net.JoinHostPort(node.Hostname(), p)
	n.seen = time.Now()
	n.mu.Unlock()
}
func (n *nodeHint) connect(ctx context.Context, network, addr string) (net.Conn, error) {
	d := tls.Dialer{Config: n.tls, NetDialer: &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}}
	return d.DialContext(ctx, network, addr)
}
func (n *nodeHint) begin() func() {
	return n.start(context.Background(), false)
}
func (n *nodeHint) prime(ctx context.Context) {
	n.start(ctx, true)
}
func (n *nodeHint) start(parent context.Context, early bool) func() {
	n.mu.Lock()
	defer n.mu.Unlock()
	// A recently active transport likely still has its own idle connection.
	if n.pending != nil || n.addr == "" || time.Since(n.seen) < 15*time.Second || time.Since(n.seen) > time.Hour || parent.Err() != nil || (early && time.Since(n.lastPrime) < 30*time.Second) {
		return func() {}
	}
	if early {
		n.lastPrime = time.Now()
	}
	ctx, cancel := context.WithTimeout(parent, 4*time.Second)
	p := &preconnect{addr: n.addr, ready: make(chan net.Conn), cancel: cancel}
	n.pending = p
	go func() {
		defer func() {
			n.mu.Lock()
			if n.pending == p {
				n.pending = nil
			}
			n.mu.Unlock()
			close(p.ready)
			cancel()
		}()
		c, err := n.connect(ctx, "tcp", p.addr)
		if err != nil {
			return
		}
		select {
		case p.ready <- c:
		case <-ctx.Done():
			c.Close()
		}
	}()
	return func() {
		n.mu.Lock()
		if n.pending == p {
			n.pending = nil
		}
		n.mu.Unlock()
		cancel()
	}
}

// The standard HTTP transport keeps priority. If it needs a new socket, it
// can take the speculative connection exactly once for that exact authority.
func (n *nodeHint) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	n.mu.Lock()
	p := n.pending
	if p != nil && p.addr == addr && network == "tcp" {
		n.pending = nil
	} else {
		p = nil
	}
	n.mu.Unlock()
	if p != nil {
		defer p.cancel()
		// A slow speculative handshake must not stall a real play request.
		timer := time.NewTimer(100 * time.Millisecond)
		defer timer.Stop()
		select {
		case c := <-p.ready:
			if c != nil {
				return c, nil
			}
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
			p.cancel()
		}
	}
	return n.connect(ctx, network, addr)
}
