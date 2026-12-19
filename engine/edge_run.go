package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"time"

	C "github.com/metacubex/mihomo/constant"
)

type edgeProgress struct {
	Notice  string
	Results []edgeResult
	Origin  string
	Tried   int
	Used    int64
}

type edgeNotify func(edgeProgress)

func (notify edgeNotify) status(s string) {
	if notify != nil {
		notify(edgeProgress{Notice: s})
	}
}

func verifyEdge(ctx context.Context, u *url.URL, tr http.RoundTripper, row edgeResult) (edgeResult, error) {
	colo, ms, err := traceOnce(ctx, tr, u)
	if err != nil {
		return row, err
	}
	if u.Scheme == "http" {
		// Confirm that the actual panel port also works, including when
		// HTTPS on 443 is available but the HTTP port is blocked.
		actual, delay, err := checkTrace(ctx, tr, u, origin(u)+"/cdn-cgi/trace")
		if err != nil {
			return row, err
		}
		if actual != "" {
			colo = actual
		}
		ms = delay
	}
	row.MS, row.Colo = ms, colo
	return row, nil
}

type edgeMeasure func(ctx context.Context, ip string, limit int64, h1 bool) (float64, int64, error)

func measureEdges(ctx context.Context, rows []edgeResult, measure edgeMeasure, notify edgeNotify) (edgeProgress, error) {
	var failures edgeFailures
	var progress edgeProgress
	// HTTP/1.1 matches the reference test. When a network rejects a
	// request, try the next IP with the player's normal ALPN negotiation.
	h1 := true
	for i, r := range rows {
		left := int64(downloadBudget) - progress.Used
		if ctx.Err() != nil || len(progress.Results) >= downloadWanted || left < minSample {
			break
		}
		progress.Notice = fmt.Sprintf("正在下载测速 · 第 %d 个 IPv4 · 已通过 %d / %d · 已读 %.1f MB", i+1, len(progress.Results), downloadWanted, float64(progress.Used)/1e6)
		if len(failures) > 0 {
			progress.Notice += "\n" + failures.summary()
		}
		if notify != nil {
			notify(progress)
		}
		rate, n, err := measure(ctx, r.IP, min(left, int64(downloadBytes)), h1)
		progress.Tried++
		progress.Used += n
		if err != nil || rate <= 0 || n < minSample {
			if err == nil {
				err = errEdgeShort
			}
			failures.add(err)
			if errors.Is(err, edgeStatus(http.StatusTooManyRequests)) {
				break
			}
			h1 = !h1
			continue
		}
		r.Mbps, r.Bytes = rate, n
		// Progress snapshots can be encoded on another thread.
		progress.Results = append(slices.Clone(progress.Results), r)
		sortDownloads(progress.Results)
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return edgeProgress{}, errors.New("操作已取消")
	}
	if len(progress.Results) == 0 {
		reason := failures.summary()
		if ctx.Err() != nil {
			reason = "本轮超时"
		}
		return edgeProgress{}, fmt.Errorf("域名通过 %d 个，下载测试 %d 个，%s。可更换线路或使用自定义测速文件。", len(rows), progress.Tried, reason)
	}
	progress.Notice = fmt.Sprintf("实测 %d 个，%d 个有效 · 最快 %.2f MB/s · 本轮读取 %.1f MB", progress.Tried, len(progress.Results), progress.Results[0].Mbps/8, float64(progress.Used)/1e6)
	if len(failures) > 0 {
		progress.Notice += "\n" + failures.summary()
	}
	return progress, nil
}

func runEdgeTest(parent context.Context, u *url.URL, proxy C.Proxy, source string, notify edgeNotify) (edgeProgress, error) {
	file, err := edgeFile(source)
	if err != nil {
		return edgeProgress{}, err
	}
	ctx, cancel := context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	host := ""
	if proxy == nil {
		host = u.Hostname()
	}
	notify.status("正在准备 Cloudflare IPv4 候选地址…")
	ips := edgeCandidates(ctx, host)
	if ctx.Err() != nil {
		return edgeProgress{}, errors.New("操作已取消")
	}
	rows := make([]edgeResult, len(ips))
	for i, ip := range ips {
		rows[i].IP = ip
	}
	workers := 12
	var reserve []edgeResult
	if proxy == nil {
		port := u.Port()
		if port == "" {
			port = "443"
			if u.Scheme == "http" {
				port = "80"
			}
		}
		dial := (&net.Dialer{}).DialContext
		passed, _ := screenEdges(ctx, rows, 64, func(r edgeResult) (edgeResult, error) {
			checked, ok := tcpSample(ctx, dial, r.IP, port)
			if !ok {
				return r, errEdgeTCP
			}
			return checked, nil
		}, func(done, passed int) {
			notify.status(fmt.Sprintf("IPv4 握手筛选 · %d / %d · %d 个可用", done, len(ips), passed))
		})
		if ctx.Err() != nil {
			return edgeProgress{}, errors.New("已取消或测速超时")
		}
		if len(passed) == 0 {
			return edgeProgress{}, errors.New("IPv4 握手未通过，请检查当前线路和服务器端口。")
		}
		rows = keepEdges(passed)
		if len(rows) < len(passed) {
			chosen := make(map[string]bool)
			for _, r := range rows {
				chosen[r.IP] = true
			}
			for _, r := range passed {
				if !chosen[r.IP] {
					reserve = append(reserve, r)
				}
			}
		}
	} else {
		// Skip proxy-only handshake timing and avoid hundreds of proxy
		// connections. Never bypass the selected node or resolve the panel.
		rows = rows[:min(32, len(rows))]
		workers = 6
	}
	verify := func(r edgeResult) (edgeResult, error) {
		tr := routeTransport(proxy, r.IP)
		defer tr.CloseIdleConnections()
		return verifyEdge(ctx, u, tr, r)
	}
	notify.status(fmt.Sprintf("正在验证域名和端口 · 0 / %d", len(rows)))
	verified, failures := screenEdges(ctx, rows, workers, verify, func(done, passed int) {
		notify.status(fmt.Sprintf("验证域名和端口 · %d / %d · %d 个通过", done, len(rows), passed))
	})
	// A fast TCP acknowledgement alone does not mean the host can be
	// served. Refill once when the first group yields too few real routes.
	checked := len(rows)
	if len(verified) < downloadWanted && len(reserve) > 0 && ctx.Err() == nil && failures["HTTP 429"] == 0 && failures["证书验证失败"] < checked {
		backup := keepEdges(reserve)
		more, rejected := screenEdges(ctx, backup, workers, verify, func(done, passed int) {
			notify.status(fmt.Sprintf("补充验证 · %d / %d · 共 %d 个通过", done, len(backup), len(verified)+passed))
		})
		verified = append(verified, more...)
		for reason, count := range rejected {
			failures[reason] += count
		}
		checked += len(backup)
	}
	if ctx.Err() != nil {
		return edgeProgress{}, errors.New("已取消或测速超时")
	}
	if len(verified) == 0 {
		return edgeProgress{}, fmt.Errorf("域名验证 0 / %d，%s。请确认该域名已接入 Cloudflare。", checked, failures.summary())
	}
	slices.SortStableFunc(verified, func(a, b edgeResult) int { return a.MS - b.MS })
	progress, err := measureEdges(ctx, verified, func(ctx context.Context, ip string, limit int64, h1 bool) (float64, int64, error) {
		tr := routeTransport(proxy, ip)
		if h1 {
			tr.Protocols = new(http.Protocols)
			tr.Protocols.SetHTTP1(true)
			tr.ForceAttemptHTTP2 = false
		}
		defer tr.CloseIdleConnections()
		return downloadEdge(ctx, tr, file, limit)
	}, notify)
	progress.Origin = origin(u)
	return progress, err
}
