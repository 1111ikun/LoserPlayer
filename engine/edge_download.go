package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

const (
	downloadBytes  = 25_000_000
	downloadWanted = 8
	downloadBudget = downloadBytes * downloadWanted
	speedWindow    = 4 * time.Second
	minSample      = 64 << 10
	speedURL       = "https://speed.cloudflare.com/__down?bytes=25000000"
)

type edgeStatus int

func (s edgeStatus) Error() string { return fmt.Sprintf("HTTP %d", int(s)) }

var (
	errEdgeTrace   = errors.New("域名校验不匹配")
	errEdgePayload = errors.New("返回网页或无效内容")
	errEdgeShort   = errors.New("有效数据不足")
	errEdgeStall   = errors.New("下载中断或停滞")
	errEdgeTCP     = errors.New("连接超时或不稳定")
)

// Never expose an IP transport error with a raw URL or proxy credentials.
type edgeFailures map[string]int

func (f *edgeFailures) add(err error) {
	if *f == nil {
		*f = make(edgeFailures)
	}
	var status edgeStatus
	var timeout net.Error
	var cert *tls.CertificateVerificationError
	reason := "连接失败"
	switch {
	case errors.As(err, &status):
		reason = status.Error()
	case errors.As(err, &cert):
		reason = "证书验证失败"
	case errors.As(err, &timeout) && timeout.Timeout():
		reason = "请求超时"
	case err == errEdgeTrace || err == errEdgePayload || err == errEdgeShort || err == errEdgeStall || err == errEdgeTCP:
		reason = err.Error()
	}
	(*f)[reason]++
}
func (f edgeFailures) summary() string {
	var keys []string
	for k := range f {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return f[keys[i]] > f[keys[j]] || f[keys[i]] == f[keys[j]] && keys[i] < keys[j] })
	var reasons []string
	for _, k := range keys[:min(len(keys), 2)] {
		reasons = append(reasons, fmt.Sprintf("%s %d 次", k, f[k]))
	}
	return strings.Join(reasons, "、")
}

// Optional public test object, for networks where the official speed host
// is unavailable. Never inherit signed playback URLs, tokens or redirects.
func edgeFile(input string) (string, error) {
	raw := strings.TrimSpace(input)
	if raw == "" || raw == speedURL {
		return speedURL, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || !strings.Contains(u.Hostname(), ".") || net.ParseIP(u.Hostname()) != nil ||
		u.Port() != "" && u.Port() != "443" || strings.HasSuffix(u.Host, ":") || u.Path == "" || u.Path == "/" || strings.ContainsAny(raw, "?#") || len(raw) > 2048 {
		return "", errors.New("请填写公开的 HTTPS 文件地址，不能包含账号、参数或片段。留空使用官方测速。")
	}
	return u.String(), nil
}

func webResponse(s string) bool {
	s = strings.ToLower(s)
	return strings.Contains(s, "html") || strings.Contains(s, "json") || strings.Contains(s, "xml") || strings.HasPrefix(s, "text/")
}

// Count actual payload, including failed attempts against the shared byte
// budget. No auto-redirect, transparent compression or waiting for a 25 MB
// file to finish on a slow link. The read deadline releases blocked reads.
func downloadEdge(ctx context.Context, tr http.RoundTripper, endpoint string, limit int64) (speed float64, n int64, err error) {
	if ctx.Err() != nil {
		return 0, 0, ctx.Err()
	}
	if limit < minSample {
		return 0, 0, errEdgeShort
	}
	request, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(request, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, 0, err
	}
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("User-Agent", "Mozilla/5.0 "+agent+" CF-SpeedTest")
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, 0, edgeStatus(resp.StatusCode)
	}
	encoding := resp.Header.Get("Content-Encoding")
	if webResponse(resp.Header.Get("Content-Type")) || encoding != "" && !strings.EqualFold(encoding, "identity") || resp.Uncompressed {
		return 0, 0, errEdgePayload
	}
	if resp.ContentLength >= 0 && resp.ContentLength < minSample {
		return 0, 0, errEdgeShort
	}

	start := time.Now()
	timer := time.AfterFunc(speedWindow, cancel)
	defer timer.Stop()
	r := io.LimitReader(resp.Body, min(limit, int64(downloadBytes)))
	buf := make([]byte, 64<<10)
	prefix := make([]byte, 0, 512)
	last := start
	for {
		read, readErr := r.Read(buf)
		now := time.Now()
		if read > 0 {
			n += int64(read)
			if len(prefix) < cap(prefix) {
				prefix = append(prefix, buf[:min(cap(prefix)-len(prefix), read)]...)
				if len(prefix) == cap(prefix) {
					trimmed := bytes.TrimSpace(prefix)
					if strings.Contains(http.DetectContentType(prefix), "text/html") || len(trimmed) > 0 && trimmed[0] == '<' {
						return 0, n, errEdgePayload
					}
				}
			}
			last = now
		}
		if ctx.Err() != nil {
			return 0, n, ctx.Err()
		}
		if now.Sub(start) >= speedWindow && !last.Before(start.Add(speedWindow-1500*time.Millisecond)) {
			break
		}
		if readErr != nil {
			if readErr != io.EOF {
				return 0, n, errEdgeStall
			}
			break
		}
		if now.Sub(start) >= speedWindow {
			return 0, n, errEdgeStall
		}
	}
	elapsed := time.Since(start)
	if n < minSample || n < 4<<20 && elapsed < 50*time.Millisecond {
		return 0, n, errEdgeShort
	}
	if time.Since(last) > 1500*time.Millisecond {
		return 0, n, errEdgeStall
	}
	return float64(n) * 8 / 1e6 / elapsed.Seconds(), n, nil
}

func sampleBandwidth(ctx context.Context, tr http.RoundTripper) float64 {
	rate, _, _ := downloadEdge(ctx, tr, speedURL, downloadBytes)
	return rate
}
