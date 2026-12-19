package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Pin only the exact subscription origin. Off-origin redirects keep their
// own DNS and TLS validation and never receive a subscription Referer.
type feedTransport struct {
	host         string
	normal, edge http.RoundTripper
}

func (f feedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if f.edge != nil && origin(r.URL) == f.host {
		return f.edge.RoundTrip(r)
	}
	return f.normal.RoundTrip(r)
}
func feedRequest(parent context.Context, u *url.URL, rt http.RoundTripper, id string, timeout time.Duration) ([]proxyNode, bool, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	c := &http.Client{Transport: rt, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 4 || !allowedTarget(via[len(via)-1].URL, req.URL) {
			return errors.New("订阅重定向无效")
		}
		req.Header.Del("Referer")
		return nil
	}}
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if e != nil {
		return nil, false, errFeed
	}
	req.Header.Set("User-Agent", "clash.meta/v1.19.35 "+agent)
	resp, e := c.Do(req)
	if e != nil {
		return nil, true, errors.New("订阅下载失败，请检查地址、网络和证书")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		status := resp.StatusCode
		// Expired credentials, missing feeds and rate limits will not be
		// fixed by changing the IP address.
		return nil, status >= 500 || status == 408, fmt.Errorf("订阅服务返回 HTTP %d", status)
	}
	raw, e := readLimited(resp.Body, maxFeed)
	if e != nil {
		return nil, true, errors.New("订阅下载不完整或超过 4 MiB")
	}
	nodes, e := parseNodes(id, raw)
	// A captive portal or HTML error page may be returned as HTTP 200.
	return nodes, e != nil, e
}
func feedTarget(u *url.URL) (*url.URL, bool) {
	v := *u
	if v.Scheme == "http" && (v.Port() == "" || v.Port() == "80") {
		v.Scheme = "https"
		v.Host = v.Hostname()
	}
	if v.Scheme != "https" || !strings.Contains(v.Hostname(), ".") || strings.HasSuffix(v.Hostname(), ".local") {
		return nil, false
	}
	if _, e := cfTarget(origin(&v)); e != nil {
		return nil, false
	}
	return &v, true
}

func feedCandidates(preferred []string, dynamic []string) []edgeResult {
	var out []edgeResult
	seen := map[string]bool{}
	for _, list := range [][]string{preferred, dynamic} {
		for _, ip := range list {
			addr, e := netip.ParseAddr(ip)
			if e != nil || !addr.Is4() || !cfAddress(addr) || seen[ip] {
				continue
			}
			seen[ip] = true
			out = append(out, edgeResult{IP: ip})
			if len(out) >= 12 {
				return out
			}
		}
	}
	return out
}

// Each request owns its adapter. Never borrow the active media transport or
// fall back to another route on errors, even if a node was just removed.
func transferTransport(db *networkDB, via string) (*http.Transport, func(), error) {
	if via == "" {
		tr := baseTransport()
		return tr, tr.CloseIdleConnections, nil
	}
	node, ok := db.find(via)
	if !ok {
		return nil, nil, errors.New("更新节点已移除，请重新选择")
	}
	proxy, err := node.adapter()
	if err != nil {
		return nil, nil, errors.New("更新节点配置无效")
	}
	tr := routeTransport(proxy, "")
	return tr, func() { tr.CloseIdleConnections(); _ = proxy.Close() }, nil
}

func subscription(parent context.Context, db *networkDB, via, link, id string, preferred []string, notify edgeNotify) ([]proxyNode, string, error) {
	u, err := url.Parse(link)
	if err != nil || !allowedTarget(nil, u) || u.Fragment != "" || len(link) > 8192 {
		return nil, "", errors.New("请输入有效的 HTTP(S) 订阅地址")
	}
	if via == "cf" {
		return cfSubscription(parent, u, id, preferred, notify, edgeCandidates, func(ip string) *http.Transport { return routeTransport(nil, ip) })
	}
	tr, closeRoute, err := transferTransport(db, via)
	if err != nil {
		return nil, "", err
	}
	defer closeRoute()
	nodes, _, err := feedRequest(parent, u, tr, id, 12*time.Second)
	return nodes, "", err
}

type edgeLookup func(context.Context, string) []string
type edgeDialer func(string) *http.Transport

func verifiedTransferIPs(ctx context.Context, target *url.URL, preferred []string, candidates edgeLookup, transport edgeDialer) []edgeResult {
	rows := feedCandidates(preferred, candidates(ctx, target.Hostname()))
	screen, stop := context.WithTimeout(ctx, 6*time.Second)
	verified, _ := screenEdges(screen, rows, 6, func(row edgeResult) (edgeResult, error) {
		tr := transport(row.IP)
		defer tr.CloseIdleConnections()
		return verifyEdge(screen, target, tr, row)
	}, func(int, int) {})
	stop()
	slices.SortStableFunc(verified, func(a, b edgeResult) int { return a.MS - b.MS })
	return verified[:min(2, len(verified))]
}

func cfSubscription(parent context.Context, u *url.URL, id string, preferred []string, notify edgeNotify, candidates edgeLookup, transport edgeDialer) ([]proxyNode, string, error) {
	target, allowed := feedTarget(u)
	if !allowed {
		return nil, "", errors.New("订阅地址不支持 CF 优选，请改用节点或直连")
	}
	ctx, cancel := context.WithTimeout(parent, 23*time.Second)
	defer cancel()
	notify.status("正在验证订阅域名的 CF 优选线路…")
	verified := verifiedTransferIPs(ctx, target, preferred, candidates, transport)
	normal := transport("")
	defer normal.CloseIdleConnections()
	for _, row := range verified {
		if ctx.Err() != nil {
			break
		}
		notify.status("正在通过 CF 优选更新订阅…")
		pinned := transport(row.IP)
		nodes, again, e := feedRequest(ctx, target, feedTransport{origin(target), normal, pinned}, id, 6*time.Second)
		pinned.CloseIdleConnections()
		if e == nil {
			return nodes, row.IP, nil
		}
		if !again {
			return nil, "", e
		}
	}
	if parent.Err() != nil {
		return nil, "", errors.New("操作已取消")
	}
	return nil, "", errors.New("CF 优选未能获取订阅，请换用节点或直连")
}
