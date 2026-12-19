package main

import (
	"context"
	"encoding/binary"
	"math/rand/v2"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// These are Cloudflare's published networks, never arbitrary probe targets.
// https://www.cloudflare.com/ips-v4
func edgePrefixes(ranges string) []netip.Prefix {
	var list []netip.Prefix
	for _, s := range strings.Fields(ranges) {
		list = append(list, netip.MustParsePrefix(s))
	}
	return list
}

var cfRanges = edgePrefixes(`173.245.48.0/20 103.21.244.0/22 103.22.200.0/22 103.31.4.0/22
141.101.64.0/18 108.162.192.0/18 190.93.240.0/20 188.114.96.0/20 197.234.240.0/22
198.41.128.0/17 162.158.0.0/15 104.16.0.0/13 104.24.0.0/14 172.64.0.0/13 131.0.72.0/22`)

// Existing user pins remain valid on upgrade. No IPv6 lookup, candidate or
// connectivity test is made by the speed test.
var oldCFv6 = edgePrefixes(`2400:cb00::/32 2606:4700::/32 2803:f800::/32 2405:b500::/32 2405:8100::/32 2a06:98c0::/29 2c0f:f248::/32`)

func cfAddress(ip netip.Addr) bool {
	if ip.Zone() != "" {
		return false
	}
	ranges := cfRanges
	if ip.Is6() {
		ranges = oldCFv6
	}
	for _, p := range ranges {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

const (
	edgePoolSize  = 256
	edgeShortlist = 24
	edgeChecks    = 4
)

func edgeCandidates(ctx context.Context, host string) []string {
	var records []netip.Addr
	if host != "" {
		lookup, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
		records, _ = net.DefaultResolver.LookupNetIP(lookup, "ip4", host)
		cancel()
	}
	if ctx.Err() != nil {
		return nil
	}
	return sampleIPv4(records)
}

func sampleIPv4(records []netip.Addr) []string {
	seen := make(map[netip.Addr]bool)
	ips := make([]string, 0, edgePoolSize)
	for _, ip := range records {
		ip = ip.Unmap()
		if !ip.Is4() || seen[ip] || !cfAddress(ip) || ip.As4()[3] == 0 || ip.As4()[3] == 255 {
			continue
		}
		ips = append(ips, ip.String())
		seen[ip] = true
		if len(ips) >= 4 {
			break
		}
	}
	return addEdgeSamples(ips, seen)
}

// Rotate the order of the prefixes every pass so that small samples and
// short runs also include different networks, not just one DNS answer.
func addEdgeSamples(ips []string, seen map[netip.Addr]bool) []string {
	for len(ips) < edgePoolSize {
		for _, i := range rand.Perm(len(cfRanges)) {
			p := cfRanges[i]
			v := p.Addr().As4()
			base := binary.BigEndian.Uint32(v[:])
			n := base | rand.Uint32()>>p.Bits()
			if byte(n) == 0 || byte(n) == 255 {
				continue
			}
			binary.BigEndian.PutUint32(v[:], n)
			ip := netip.AddrFrom4(v)
			if seen[ip] {
				continue
			}
			ips = append(ips, ip.String())
			seen[ip] = true
			if len(ips) == edgePoolSize {
				break
			}
		}
	}
	return ips
}

type edgeDial func(context.Context, string, string) (net.Conn, error)

// For direct connections only. A proxy handshake may acknowledge a socket
// before contacting the origin, so proxied runs use full HTTPS instead.
func tcpSample(ctx context.Context, dial edgeDial, ip, port string) (edgeResult, bool) {
	r := edgeResult{IP: ip}
	var elapsed time.Duration
	addr := net.JoinHostPort(ip, port)
	for i := 0; i < edgeChecks; i++ {
		if ctx.Err() != nil || r.OK+edgeChecks-i < 2 {
			return r, false
		}
		attempt, cancel := context.WithTimeout(ctx, time.Second)
		start := time.Now()
		conn, err := dial(attempt, "tcp4", addr)
		duration := time.Since(start)
		cancel()
		if err != nil {
			continue
		}
		conn.Close()
		elapsed += duration
		r.OK++
	}
	if r.OK < 2 {
		return r, false
	}
	r.MS = max(1, int(elapsed.Milliseconds())/r.OK)
	return r, r.MS <= 500
}

// Take the fastest from different /24s first. A TUN can make many TCP
// latencies appear identical. Only the subsequent HTTP time is shown.
func keepEdges(rows []edgeResult) []edgeResult {
	sortDownloads(rows)
	if len(rows) <= edgeShortlist {
		return rows
	}
	seen := make(map[netip.Prefix]bool)
	var first, rest []edgeResult
	for _, r := range rows {
		p := netip.PrefixFrom(netip.MustParseAddr(r.IP), 24).Masked()
		if seen[p] {
			rest = append(rest, r)
			continue
		}
		seen[p] = true
		first = append(first, r)
		if len(first) >= edgeShortlist {
			return first
		}
	}
	return append(first, rest...)[:edgeShortlist]
}

// Progress and result collection are serialized under the lock. Workers
// only own their current connection. Cancellation stops queued work too.
func screenEdges(ctx context.Context, rows []edgeResult, workers int, check func(edgeResult) (edgeResult, error), update func(done, passed int)) ([]edgeResult, edgeFailures) {
	var mu sync.Mutex
	var group sync.WaitGroup
	var accepted []edgeResult
	var failures edgeFailures
	next, done := 0, 0
	for range min(len(rows), workers) {
		group.Go(func() {
			for ctx.Err() == nil {
				mu.Lock()
				if next == len(rows) {
					mu.Unlock()
					return
				}
				r := rows[next]
				next++
				mu.Unlock()
				checked, err := check(r)
				mu.Lock()
				if err == nil {
					accepted = append(accepted, checked)
				} else {
					failures.add(err)
				}
				done++
				update(done, len(accepted))
				mu.Unlock()
			}
		})
	}
	group.Wait()
	return accepted, failures
}
