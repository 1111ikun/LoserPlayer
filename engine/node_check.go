package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

// A result tests the server selected in the dialog via one outbound. It
// grants no credentials, never changes the current route and never opens video.
type nodeResult struct {
	ID, Status string
	OK         bool
	MS         int64
}
type nodeReport struct {
	Notice string
	Checks []nodeResult
}

func checkNode(parent context.Context, panel *url.URL, node proxyNode) nodeResult {
	ctx, cancel := context.WithTimeout(parent, 6*time.Second)
	defer cancel()
	row := nodeResult{ID: node.ID, Status: "连接失败"}
	start := time.Now()
	proxy, err := node.adapter()
	if err != nil {
		row.Status = "配置无效"
		return row
	}
	defer proxy.Close()
	tr := routeTransport(proxy, "")
	defer tr.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, panel.String()+"/emby/System/Info/Public", nil)
	if err != nil {
		return row
	}
	req.Header.Set("User-Agent", agent)
	req.Header.Set("Accept", "application/json")
	resp, err := tr.RoundTrip(req)
	if err != nil {
		var cert nodeCertError
		if errors.As(err, &cert) {
			row.Status = cert.Error()
		} else if ctx.Err() != nil {
			row.Status = "超时"
		}
		return row
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		row.Status = fmt.Sprintf("HTTP %d", resp.StatusCode)
		return row
	}
	b, err := readLimited(resp.Body, 64<<10)
	var pub struct{ Id, Version, ServerName string }
	if err != nil || json.Unmarshal(b, &pub) != nil || (pub.Id == "" && pub.ServerName == "") {
		row.Status = "响应异常"
		return row
	}
	row.OK = true
	row.MS = max(1, time.Since(start).Milliseconds())
	row.Status = fmt.Sprintf("%d ms", row.MS)
	return row
}
func checkNodes(parent context.Context, panel *url.URL, src proxySource, only string, notify edgeNotify) (nodeReport, error) {
	nodes := src.Nodes
	if only != "" {
		nodes = nil
		for _, n := range src.Nodes {
			if n.ID == only {
				nodes = []proxyNode{n}
				break
			}
		}
	}
	if len(nodes) == 0 {
		return nodeReport{}, errors.New("没有可测试的节点")
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	var report nodeReport
	at, ok, certs := 0, 0, 0
	for range min(5, len(nodes)) {
		wg.Go(func() {
			for ctx.Err() == nil {
				mu.Lock()
				if at >= len(nodes) {
					mu.Unlock()
					return
				}
				n := nodes[at]
				at++
				mu.Unlock()
				row := checkNode(ctx, panel, n)
				mu.Lock()
				if ctx.Err() == nil {
					report.Checks = append(report.Checks, row)
					if row.OK {
						ok++
					} else if strings.HasPrefix(row.Status, "证书") {
						certs++
					}
					notify.status(fmt.Sprintf("正在测试节点 %d / %d · 可用 %d", len(report.Checks), len(nodes), ok))
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	sort.SliceStable(report.Checks, func(i, j int) bool {
		a, b := report.Checks[i], report.Checks[j]
		if a.OK != b.OK {
			return a.OK
		}
		return a.MS < b.MS
	})
	report.Notice = fmt.Sprintf("已测试 %d / %d · 可用 %d · %s", len(report.Checks), len(nodes), ok, panel.Host)
	if certs > 0 {
		report.Notice = fmt.Sprintf("已测试 %d / %d · 可用 %d · %d 个证书错误，请在节点列表查看", len(report.Checks), len(nodes), ok, certs)
	}
	if ctx.Err() != nil {
		report.Notice = "已停止 · " + report.Notice
	}
	return report, nil
}
