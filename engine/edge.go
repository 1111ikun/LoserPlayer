package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

func cfTarget(raw string) (*url.URL, error) {
	u, e := serverURL(raw)
	if e != nil || !strings.Contains(u.Hostname(), ".") || net.ParseIP(u.Hostname()) != nil {
		return nil, errors.New("优选需要已接入 Cloudflare 的域名")
	}
	if u.Scheme == "http" {
		switch u.Port() {
		case "", "80", "8080", "8880", "2052", "2082", "2086", "2095":
		default:
			return nil, errors.New("该端口不支持 Cloudflare HTTP 优选")
		}
	} else {
		switch u.Port() {
		case "", "443", "2053", "2083", "2087", "2096", "8443":
		default:
			return nil, errors.New("该端口不支持 Cloudflare HTTPS 优选")
		}
	}
	return u, nil
}

type edgeResult struct {
	IP, Colo string
	MS, OK   int
	Bytes    int64
	Mbps     float64
}

func sortDownloads(list []edgeResult) {
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.Mbps != b.Mbps {
			return a.Mbps > b.Mbps
		}
		if a.OK != b.OK {
			return a.OK > b.OK
		}
		return a.MS < b.MS
	})
}

// Require the original domain's certificate and matching Cloudflare trace.
// Even for an HTTP panel the verification step uses TLS on 443.
func traceEndpoint(u *url.URL) string {
	host := u.Host
	if u.Scheme == "http" {
		host = u.Hostname()
	}
	return "https://" + host + "/cdn-cgi/trace"
}
func traceOnce(ctx context.Context, tr http.RoundTripper, target *url.URL) (string, int, error) {
	return checkTrace(ctx, tr, target, traceEndpoint(target))
}

func checkTrace(ctx context.Context, tr http.RoundTripper, target *url.URL, endpoint string) (string, int, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("User-Agent", agent)
	t := time.Now()
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	body, err := readLimited(resp.Body, 8192)
	ms := int(max(1, time.Since(t).Milliseconds()))
	// A same-host upgrade can be trusted only after the corresponding
	// HTTPS trace succeeded. Never follow redirects to other destinations.
	if target.Scheme == "http" && req.URL.Scheme == "http" && resp.StatusCode >= 300 && resp.StatusCode < 400 {
		if next, e := resp.Location(); e == nil && next.User == nil && next.Scheme == "https" && strings.EqualFold(next.Hostname(), target.Hostname()) && (next.Port() == "" || next.Port() == "443") {
			return "", ms, nil
		}
	}
	if resp.StatusCode != 200 {
		return "", 0, edgeStatus(resp.StatusCode)
	}
	if err != nil {
		return "", 0, errEdgeTrace
	}
	var colo, host string
	for _, line := range strings.Split(string(body), "\n") {
		key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch key {
		case "colo":
			colo = value
		case "h":
			host = value
		}
	}
	// Some Cloudflare locations omit the colo field. A CF-Ray suffix
	// identifies the data center, but never overrides a wrong trace host.
	if colo == "" {
		_, colo, _ = strings.Cut(resp.Header.Get("CF-Ray"), "-")
	}
	if len(colo) != 3 || !strings.EqualFold(host, target.Hostname()) && !strings.EqualFold(host, target.Host) {
		return "", 0, errEdgeTrace
	}
	for _, c := range colo {
		if c < 'A' || c > 'Z' {
			return "", 0, errEdgeTrace
		}
	}
	return colo, ms, nil
}

func probeRoute(ctx context.Context, pair *networkPair, root *url.URL, video bool) (string, error) {
	target := *root
	if video && pair.rules.VideoOrigin != "" {
		u, err := serverURL(pair.rules.VideoOrigin)
		if err != nil {
			return "", err
		}
		target = *u
	}
	target.Path += "/"
	if !video {
		target.Path += "emby/System/Info/Public"
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, "HEAD", target.String(), nil)
	if e != nil {
		return "", e
	}
	req.Header.Set("User-Agent", agent)
	start := time.Now()
	resp, e := pair.selectLane(&target, video).transport(&target).RoundTrip(req)
	if e != nil {
		var cert nodeCertError
		if errors.As(e, &cert) {
			return "", errors.New("节点" + cert.Error() + "，请联系服务商检查证书和证书链")
		}
		return "", errors.New("连接失败，请检查节点、证书或域名配置")
	}
	resp.Body.Close()
	return fmt.Sprintf("已连接 %s   ·   %d ms   ·   HTTP %d", target.Host, max(1, time.Since(start).Milliseconds()), resp.StatusCode), nil
}
