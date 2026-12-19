package main

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	C "github.com/metacubex/mihomo/constant"
)

// A rule belongs to the full panel base URL (including any reverse proxy
// prefix). Empty Page means direct. Empty Video follows Page, even through
// cross-host redirects. A user can explicitly choose "direct" for video.
type routeRules struct {
	Page, Video                  string
	PageIP, VideoIP, VideoOrigin string
	SameOriginPage               bool
}

func (r routeRules) videoID() string {
	switch r.Video {
	case "":
		return r.Page
	case "direct":
		return ""
	}
	return r.Video
}

func serverURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	if err != nil || !allowedTarget(nil, u) || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") {
		return nil, errors.New("请输入完整的 http(s)://服务器[:端口][/路径]")
	}
	if u.Port() != "" {
		if p, e := strconv.ParseUint(u.Port(), 10, 16); e != nil || p == 0 {
			return nil, errors.New("服务器端口无效")
		}
	}
	u.Path = strings.TrimSuffix(u.Path, "/emby")
	u.RawPath = ""
	return u, nil
}
func origin(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port != "" && !(port == "443" && u.Scheme == "https" || port == "80" && u.Scheme == "http") {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return u.Scheme + "://" + host
}
func serverKey(u *url.URL) string { return origin(u) + u.EscapedPath() }

func baseTransport() *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.DialTLSContext = nil
	tr.ForceAttemptHTTP2 = true
	tr.ResponseHeaderTimeout = 15 * time.Second
	tr.MaxIdleConnsPerHost = 16
	tr.IdleConnTimeout = 60 * time.Second
	tr.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	return tr
}

// Pin TCP only. net/http still supplies the original Host and TLS SNI and
// verifies the original certificate. Each origin has a separate idle pool.
func routeTransport(p C.Proxy, ip string) *http.Transport {
	tr := baseTransport()
	if p != nil {
		tr.DialContext = viaNode(p)
	}
	if ip != "" {
		next := tr.DialContext
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			_, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			return next(ctx, network, net.JoinHostPort(ip, port))
		}
	}
	return tr
}

type lane struct {
	route          videoRoute
	ip             string
	normal, pinned *http.Transport
	origin         string
}

func (l lane) transport(u *url.URL) *http.Transport {
	if l.pinned != nil && l.origin == origin(u) {
		return l.pinned
	}
	return l.normal
}

type networkPair struct {
	page, video lane
	rules       routeRules
	panel       string
	proxies     map[string]C.Proxy
}

func (p *networkPair) closeIdle() {
	for _, t := range []*http.Transport{p.page.normal, p.page.pinned, p.video.normal, p.video.pinned} {
		if t != nil {
			t.CloseIdleConnections()
		}
	}
}
func (p *networkPair) close() {
	p.closeIdle()
	for _, node := range p.proxies {
		_ = node.Close()
	}
}
func buildPair(panel *url.URL, r routeRules, db *networkDB, hint *nodeHint) (*networkPair, error) {
	p := &networkPair{panel: origin(panel), rules: r, proxies: map[string]C.Proxy{}}
	for _, id := range []string{r.Page, r.videoID()} {
		if id == "" || p.proxies[id] != nil {
			continue
		}
		node, ok := db.find(id)
		if !ok {
			p.close()
			return nil, errors.New("已选节点不存在，请在网络与代理中重新选择")
		}
		proxy, err := node.adapter()
		if err != nil {
			p.close()
			return nil, err
		}
		p.proxies[id] = proxy
	}
	for _, x := range []struct {
		l  *lane
		id string
	}{{&p.page, r.Page}, {&p.video, r.videoID()}} {
		x.l.route = videoRoute{Name: "直连"}
		if x.id != "" {
			node, _ := db.find(x.id)
			x.l.route = videoRoute{ID: x.id, Name: node.Name, Proxy: true}
		}
	}
	p.page.ip = r.PageIP
	p.video.ip = r.VideoIP
	p.page.normal = routeTransport(p.proxies[r.Page], "")
	if r.Page == r.videoID() {
		p.video.normal = p.page.normal
	} else {
		p.video.normal = routeTransport(p.proxies[r.videoID()], "")
	}
	if r.PageIP != "" {
		p.page.origin = p.panel
		p.page.pinned = routeTransport(p.proxies[r.Page], r.PageIP)
	}
	if r.VideoIP != "" {
		p.video.origin = r.VideoOrigin
		p.video.pinned = routeTransport(p.proxies[r.videoID()], r.VideoIP)
	} else if r.Video == "" || r.Video == "direct" && r.Page == "" {
		// Do not reuse an IP measured from a proxy exit on an explicitly
		// direct video connection. The two may reach different locations.
		p.video.ip = p.page.ip
		p.video.origin, p.video.pinned = p.page.origin, p.page.pinned
	}
	if hint != nil && p.plain() {
		p.page.normal.DialTLSContext = hint.dial
	}
	return p, nil
}
func (p *networkPair) plain() bool {
	return len(p.proxies) == 0 && p.page.pinned == nil && p.video.pinned == nil
}
func (p *networkPair) selectLane(u *url.URL, video bool) lane {
	if !video || p.rules.SameOriginPage && origin(u) == p.panel {
		return p.page
	}
	return p.video
}

// A transport swap never edits a Transport already handling requests. Old
// pools drop idle connections. mihomo's AutoCloseProxyAdapter releases any
// remaining transports when their last in-flight connection is gone.
type routeMux struct{ active atomic.Pointer[networkPair] }
type mediaKey struct{}

func mediaRequest(req *http.Request) *http.Request {
	return req.WithContext(context.WithValue(req.Context(), mediaKey{}, true))
}
func (m *routeMux) RoundTrip(req *http.Request) (*http.Response, error) {
	p := m.active.Load()
	if override, _ := req.Context().Value(mediaPairKey{}).(*networkPair); override != nil {
		p = override
	}
	video, _ := req.Context().Value(mediaKey{}).(bool)
	l := p.selectLane(req.URL, video)
	tr := l.transport(req.URL)
	if out, _ := req.Context().Value(usedLaneKey{}).(*videoRoute); out != nil {
		*out = l.route
		if l.pinned != nil && tr == l.pinned {
			out.Edge = l.ip
		}
	}
	return tr.RoundTrip(req)
}
func (m *routeMux) install(p *networkPair) {
	old := m.active.Swap(p)
	if old != nil {
		old.closeIdle()
	}
}
func (m *routeMux) CloseIdleConnections() { m.active.Load().closeIdle() }

func (r *routeRules) validate(panel *url.URL) error {
	if r.VideoOrigin != "" {
		u, err := serverURL(r.VideoOrigin)
		if err != nil || u.Path != "" {
			return errors.New("播放域名只需填写协议、域名和端口")
		}
		r.VideoOrigin = origin(u)
	}
	for _, pin := range []struct{ host, ip string }{{origin(panel), r.PageIP}, {r.VideoOrigin, r.VideoIP}} {
		if pin.ip == "" {
			continue
		}
		ip, e := netip.ParseAddr(pin.ip)
		if e != nil || !cfAddress(ip) {
			return errors.New("请使用 Cloudflare 优选的有效测试结果")
		}
		if _, e = cfTarget(pin.host); e != nil {
			return e
		}
	}
	if r.SameOriginPage && r.VideoIP != "" && r.VideoOrigin == origin(panel) {
		return errors.New("同域播放已沿用页面线路，请在页面设置优选 IP")
	}
	return nil
}
func (c *client) setupNetwork() error {
	c.node.tls = &tls.Config{NextProtos: []string{"h2", "http/1.1"}, ClientSessionCache: tls.NewLRUClientSessionCache(12)}
	networkMu.Lock()
	defer networkMu.Unlock()
	db, err := loadNetwork()
	if err != nil {
		return err
	}
	p, err := buildPair(c.root, db.Servers[serverKey(c.root)], db, &c.node)
	if err != nil {
		return err
	}
	c.network.install(p)
	return nil
}
