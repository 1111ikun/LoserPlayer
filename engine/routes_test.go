package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A test-only CONNECT server maps fictional names to a local recorder. No
// public address can be reached, even if a client sends an unexpected target.
func testProxy(t *testing.T, tag string, log *traffic) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" || r.Header.Get("X-Emby-Token") != "" {
			t.Errorf("not an isolated tunnel: %s", r.Method)
			w.WriteHeader(400)
			return
		}
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(6 * time.Second))
		fmt.Fprint(rw, "HTTP/1.1 200 OK\r\n\r\n")
		rw.Flush()
		q, err := http.ReadRequest(rw.Reader)
		if err != nil {
			return
		}
		q.Body.Close()
		if q.Host != r.Host || q.Header.Get("Proxy-Authorization") != "" {
			t.Errorf("wrong destination %q %q", q.Host, r.Host)
		}
		log.add(tag + " " + q.Host + " " + q.URL.RequestURI())
		if q.Host == "panel.invalid:8912" && q.Header.Get("X-Emby-Token") != "fixture" && q.Method != "HEAD" {
			t.Error("missing token")
		}
		if q.Host != "panel.invalid:8912" && (q.Header.Get("X-Emby-Token") != "" || q.Header.Get("X-Emby-Authorization") != "") {
			t.Error("panel login leaked")
		}
		switch q.URL.Path {
		case "/sub":
			body := "http://127.0.0.1:9999#demo"
			fmt.Fprintf(rw, "HTTP/1.1 200 OK\r\nConnection: close\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
		case "/emby/System/Info/Public":
			fmt.Fprint(rw, "HTTP/1.1 200 OK\r\nConnection: close\r\nContent-Length: 10\r\n\r\n{\"Id\":\"a\"}")
		case "/mg/start":
			fmt.Fprint(rw, "HTTP/1.1 302 Found\r\nConnection: close\r\nLocation: http://cdn.invalid:8060/content?a=a%2Fb&b=%2B\r\nCache-Control: private, max-age=60\r\nContent-Length: 0\r\n\r\n")
		case "/mg/same", "/content":
			if q.Header.Get("Range") != "bytes=0-1048575" || q.Header.Get("Accept-Encoding") != "identity" {
				t.Error("lost video range")
			}
			fmt.Fprint(rw, "HTTP/1.1 206 Partial Content\r\nConnection: close\r\nContent-Range: bytes 0-2/3\r\nContent-Length: 3\r\n\r\nabc")
		default:
			fmt.Fprint(rw, "HTTP/1.1 200 OK\r\nConnection: close\r\nContent-Length: 2\r\n\r\n{}")
		}
		rw.Flush()
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

type traffic struct {
	sync.Mutex
	calls []string
}

func (l *traffic) add(s string) { l.Lock(); l.calls = append(l.calls, s); l.Unlock() }
func (l *traffic) read() string { l.Lock(); defer l.Unlock(); return strings.Join(l.calls, "\n") }
func netDo(t *testing.T, q command) any {
	t.Helper()
	q.Op = "network"
	v, err := dispatch(q)
	if err != nil {
		t.Fatal(q.Kind, err)
	}
	return v
}
func addProxy(t *testing.T, server, s string) string {
	t.Helper()
	v := netDo(t, command{Kind: "node", Server: server, Password: s}).(map[string]any)
	networkMu.Lock()
	defer networkMu.Unlock()
	db, err := loadNetwork()
	if err != nil {
		t.Fatal(err)
	}
	return db.Sources[db.index(v["Focus"].(string))].Nodes[0].ID
}
func isolate(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("APPDATA", home)
}
func TestMediaIsolation(t *testing.T) {
	for _, tc := range []struct {
		label          string
		shared, follow bool
		entry, media   string
	}{
		{"same authority and separate CDN", false, false, "video", "video"},
		{"panel until redirect", true, false, "page", "video"},
		{"inherit through redirect", false, true, "page", "page"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			isolate(t)
			const server = "http://panel.invalid:8912/mg"
			trace := new(traffic)
			page := addProxy(t, server, testProxy(t, "page", trace))
			video := addProxy(t, server, testProxy(t, "video", trace))
			if tc.follow {
				video = ""
			}
			netDo(t, command{Kind: "apply", Server: server, Rules: routeRules{Page: page, Video: video, SameOriginPage: tc.shared}})
			c, err := newClient(server + "/emby/")
			if err != nil {
				t.Fatal(err)
			}
			defer c.http.CloseIdleConnections()
			c.token = "fixture"
			if e := c.call(c.ctx, "/Items/4/PlaybackInfo", nil, nil); e != nil {
				t.Fatal(e)
			}
			if _, e := c.artwork(command{ID: "4", Kind: "Primary"}); e != nil {
				t.Fatal(e)
			}
			if _, e := c.asset(c.ctx, "/s.srt", 1024); e != nil {
				t.Fatal(e)
			}
			for _, path := range []string{"/same", "/start"} {
				u, e := c.resolve(path)
				if e != nil {
					t.Fatal(e)
				}
				s := &stream{ctx: c.ctx, c: c, original: u, start: time.Now(), prefs: defaults()}
				for i := 0; i < 2; i++ {
					tr, e := s.getRange(0, mib, false)
					if e != nil {
						t.Fatal(e, trace.read())
					}
					wantID := video
					if tc.follow || (tc.shared && path == "/same") {
						wantID = page
					}
					if !tr.route.Proxy || tr.route.ID != wantID || tr.route.Name == "" {
						t.Fatal("actual byte route", tr.route, wantID)
					}
					data, e := io.ReadAll(tr.body)
					tr.close()
					if e != nil || string(data) != "abc" {
						t.Fatal("media body", e)
					}
				}
			}
			got := trace.read()
			want := []string{
				"page panel.invalid:8912 /mg/emby/Items/4/PlaybackInfo",
				"page panel.invalid:8912 /mg/emby/Items/4/Images/Primary?",
				tc.entry + " panel.invalid:8912 /mg/s.srt",
				tc.entry + " panel.invalid:8912 /mg/same",
				tc.entry + " panel.invalid:8912 /mg/start",
				tc.media + " cdn.invalid:8060 /content?a=a%2Fb&b=%2B",
			}
			for _, line := range want {
				if !strings.Contains(got, line) {
					t.Errorf("missing %s in %s", line, got)
				}
			}
			if strings.Count(got, "/mg/start") != 1 || strings.Count(got, "/content") != 2 {
				t.Fatal(got)
			}
			if *c.lastMedia.Load() != "http://cdn.invalid:8060" {
				t.Fatal("retained signed URL")
			}
			other, e := newClient("http://panel.invalid:8912/another")
			if e != nil || !other.network.active.Load().plain() {
				t.Fatal("route reused for a different base", e)
			}
		})
	}
}

func TestSOCKS5SendsDomainToProxy(t *testing.T) {
	isolate(t)
	l, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	done := make(chan error, 1)
	go func() {
		done <- func() error {
			conn, e := l.Accept()
			if e != nil {
				return e
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(4 * time.Second))
			read := func(n int) []byte { b := make([]byte, n); io.ReadFull(conn, b); return b }
			h := read(2)
			read(int(h[1]))
			conn.Write([]byte{5, 0})
			cmd := read(5)
			if cmd[3] != 3 || string(read(int(cmd[4]))) != "private.invalid" || binary.BigEndian.Uint16(read(2)) != 8312 {
				return fmt.Errorf("wrong SOCKS destination")
			}
			conn.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0})
			req, e := http.ReadRequest(bufio.NewReader(conn))
			if e != nil {
				return e
			}
			req.Body.Close()
			if req.URL.Path != "/emby/Users/Me" {
				return fmt.Errorf("path %s", req.URL.Path)
			}
			_, e = fmt.Fprint(conn, "HTTP/1.1 200 OK\r\nConnection: close\r\nContent-Length: 2\r\n\r\n{}")
			return e
		}()
	}()
	server := "http://private.invalid:8312"
	id := addProxy(t, server, "socks5://"+l.Addr().String())
	netDo(t, command{Kind: "apply", Server: server, Rules: routeRules{Page: id}})
	c, e := newClient(server)
	if e != nil {
		t.Fatal(e)
	}
	defer c.http.CloseIdleConnections()
	if e = c.call(context.Background(), "/Users/Me", nil, nil); e != nil {
		t.Fatal(e)
	}
	if e = <-done; e != nil {
		t.Fatal(e)
	}
}

func TestFeedAndFailClosed(t *testing.T) {
	isolate(t)
	var fetched, hits atomic.Int32
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); fmt.Fprint(w, "{}") }))
	defer panel.Close()
	fail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(407) }))
	defer fail.Close()
	u, _ := url.Parse(fail.URL)
	port, _ := strconv.Atoi(u.Port())
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != "" || r.Header.Get("Referer") != "" || r.Header.Get("Authorization") != "" {
			t.Error("credentials sent to feed")
		}
		name := "demo"
		if fetched.Add(1) > 1 {
			name = "replaced"
		}
		fmt.Fprintf(w, "mixed-port: 7890\ntun: {enable: true}\nproxies:\n  - {name: %s, type: http, server: 127.0.0.1, port: %d, username: local, password: sampleSecret}\n", name, port)
	}))
	defer feed.Close()
	v := netDo(t, command{Server: panel.URL, Kind: "feed", Password: feed.URL + "/sub?token=privateLink"})
	raw, _ := json.Marshal(v)
	if strings.Contains(string(raw), "privateLink") || strings.Contains(string(raw), "sampleSecret") {
		t.Fatal("subscription leaked")
	}
	var view struct{ Sources []proxySource }
	json.Unmarshal(raw, &view)
	f := view.Sources[0]
	c, e := newClient(panel.URL)
	if e != nil {
		t.Fatal(e)
	}
	use(c)
	defer current.Store(nil)
	defer c.http.CloseIdleConnections()
	check := func(want bool) {
		if e := c.call(c.ctx, "/Users/Me", nil, nil); (e == nil) != want {
			t.Fatal("unexpected route", e, want)
		}
	}
	check(true)
	netDo(t, command{Kind: "apply", Server: panel.URL, Rules: routeRules{Page: f.Nodes[0].ID}})
	check(false)
	for _, kind := range []string{"remove", "refresh"} {
		if _, e := dispatch(command{Op: "network", Server: panel.URL, Kind: kind, ID: f.ID}); e == nil {
			t.Fatal("changed a bound node")
		}
	}
	check(false)
	if hits.Load() != 1 {
		t.Fatal("direct fallback leaked request")
	}
	netDo(t, command{Kind: "apply", Server: panel.URL})
	check(true)
	netDo(t, command{Kind: "remove", Server: panel.URL, ID: f.ID})
}
func TestSubscriptionFormats(t *testing.T) {
	link := "socks5://u:pa%3Ass%40a@localhost:7891#Home\nss://YWVzLTI1Ni1nY206c2VjcmV0@proxy.invalid:8834#Demo"
	for _, raw := range []string{link, base64.StdEncoding.EncodeToString([]byte(link)), base64.RawURLEncoding.EncodeToString([]byte(link))} {
		ns, err := parseNodes("id", []byte(raw))
		if err != nil || len(ns) != 2 || ns[0].Type != "socks5" || !strings.Contains(string(ns[0].Data), "pa:ss@a") {
			t.Fatal(err, len(ns))
		}
		for _, n := range ns {
			p, e := n.adapter()
			if e != nil {
				t.Fatal(n.Type, e)
			}
			p.Close()
		}
	}
	if _, err := parseNodes("id", []byte("proxies: [{type: direct, port: 80, server: localhost, name: bypass}]")); err == nil {
		t.Fatal("accepted non-proxy")
	}
}

func TestMihomoAdapterTypes(t *testing.T) {
	raw := []byte(`proxies:
 - {name: Web, type: https, server: localhost, port: 3144}
 - {name: Secure, type: ss, server: localhost, port: 8443, cipher: aes-128-gcm, password: example}
 - {name: SSR, type: ssr, server: localhost, port: 8443, cipher: aes-128-cfb, password: example, obfs: plain, protocol: origin}
 - {name: VM, type: vmess, server: localhost, port: 443, uuid: "981dc217-62b4-4c01-8775-484bbf5fc099", alterId: 0, cipher: auto, tls: true}
 - {name: VL, type: vless, server: localhost, port: 443, uuid: "981dc217-62b4-4c01-8775-484bbf5fc099", network: ws, tls: true, ws-opts: {path: /node}}
 - {name: TR, type: trojan, server: localhost, port: 443, password: example}
 - {name: HY, type: hysteria, server: localhost, port: 443, auth-str: example, up: "15 Mbps", down: "15 Mbps"}
 - {name: HY2, type: hysteria2, server: localhost, port: 443, password: example}
 - {name: TU, type: tuic, server: localhost, port: 443, uuid: "981dc217-62b4-4c01-8775-484bbf5fc099", password: example}
 - {name: AT, type: anytls, server: localhost, port: 443, password: example}
 - {name: SN, type: snell, server: localhost, port: 443, psk: example, version: 3}
 - {name: D, type: direct, server: localhost, port: 8443}
 - {name: SK, type: socks5, server: localhost, port: 7890, interface-name: eth9, dialer-proxy: ignored, skip-cert-verify: true, private-key: ignored}
`)
	ns, e := parseNodes("test", raw)
	if e != nil || len(ns) != 12 {
		t.Fatal("node count", len(ns), e)
	}
	for _, n := range ns {
		t.Run(n.Type, func(t *testing.T) {
			if strings.Contains(string(n.Data), "ignored") || strings.Contains(string(n.Data), "eth9") || strings.Contains(string(n.Data), "skip-cert-verify") {
				t.Fatal("retained disallowed option")
			}
			proxy, err := n.adapter()
			if err != nil {
				t.Fatal(n.Name, err)
			}
			proxy.Close()
		})
	}
	for _, link := range []string{
		"vless://981dc217-62b4-4c01-8775-484bbf5fc099@media.invalid:443?encryption=none&security=tls&type=ws&host=media.invalid&path=%2Fws#Stream",
		"trojan://demo@media.invalid:443?security=tls&sni=media.invalid&alpn=h2%2Chttp%2F1.1#Edge",
		"hysteria2://demo@media.invalid:443?sni=media.invalid#US",
		"vmess://" + base64.StdEncoding.EncodeToString([]byte(`{"v":"2","ps":"vm","add":"localhost","id":"981dc217-62b4-4c01-8775-484bbf5fc099","port":"443","aid":"0","net":"ws","path":"/","tls":"tls"}`)),
	} {
		nodes, e := parseNodes("sample", []byte(link))
		if e != nil || len(nodes) != 1 {
			t.Errorf("invalid %s share: %v", strings.Split(link, ":")[0], e)
			continue
		}
		p, e := nodes[0].adapter()
		if e != nil {
			t.Errorf("%s adapter: %v", nodes[0].Type, e)
			continue
		}
		p.Close()
	}
}
