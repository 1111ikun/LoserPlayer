package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/metacubex/mihomo/adapter"
	"github.com/metacubex/mihomo/common/convert"
	C "github.com/metacubex/mihomo/constant"
	mhlog "github.com/metacubex/mihomo/log"
	"go.yaml.in/yaml/v3"
)

const maxFeed = 4 * mib
const maxNodes = 2048

var errFeed = errors.New("未找到受支持的节点，请检查订阅、格式和有效期")
var errNode = errors.New("节点参数无效或暂不支持，请更换节点")

func init() { mhlog.SetLevel(mhlog.SILENT) }

// Only labels and opaque IDs cross back to Slint. Subscription URLs and
// passwords are kept out of errors, media requests and profile exports.
type proxyNode struct {
	ID, Name, Type    string
	Data              json.RawMessage
	RequireValidDates bool `json:",omitempty"`
}
type proxySource struct {
	ID, Name, Link string
	Nodes          []proxyNode
}

func digest(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:16])
}
func shortName(s string) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s))
	if strings.Contains(s, "://") {
		return ""
	}
	if r := []rune(s); len(r) > 72 {
		s = string(r[:72])
	}
	return s
}

// Read node descriptions only. Never apply a subscription as a mihomo config.
// Reject file references, chaining, listener options and OS routing directives
// even when nested inside transport options.
func safeOptions(x any, depth int) bool {
	if depth > 12 {
		return false
	}
	switch v := x.(type) {
	case map[string]any:
		if len(v) > 160 {
			return false
		}
		for k, opt := range v {
			if strings.ContainsAny(k, "\r\n\x00") {
				return false
			}
			switch strings.ToLower(strings.ReplaceAll(k, "_", "-")) {
			case "certificate", "private-key", "ca", "ca-file", "client-cert", "client-key", "certificate-path", "interface-name", "routing-mark", "dialer-proxy", "realm-opts", "smux", "ech-opts", "ip-version", "tfo", "mptcp", "udp", "skip-cert-verify", "idle-session-check-interval", "idle-session-timeout", "min-idle-session", "initial-stream-receive-window", "max-stream-receive-window", "initial-connection-receive-window", "max-connection-receive-window":
				delete(v, k)
			default:
				if !safeOptions(opt, depth+1) {
					return false
				}
			}
		}
	case []string:
		if len(v) > 128 {
			return false
		}
		for _, val := range v {
			if !safeOptions(val, depth+1) {
				return false
			}
		}
	case map[string]string:
		for k, val := range v {
			if strings.ContainsAny(k, "\x00\r\n") || !safeOptions(val, depth+1) {
				return false
			}
		}
	case []any:
		if len(v) > 128 {
			return false
		}
		for _, child := range v {
			if !safeOptions(child, depth+1) {
				return false
			}
		}
	case string:
		return len(v) <= 16384 && !strings.ContainsAny(v, "\x00\r\n")
	case nil, int, uint64, int64, float64, bool:
	default:
		return false
	}
	return true
}

func normalizeProxy(m map[string]any) bool {
	if !safeOptions(m, 0) {
		return false
	}
	kind, _ := m["type"].(string)
	kind = strings.ToLower(kind)
	switch kind {
	case "ss", "ssr", "socks5", "http", "vmess", "vless", "trojan", "hysteria", "hysteria2", "tuic", "anytls", "snell":
	case "socks", "socks5h":
		kind = "socks5"
	case "https":
		kind = "http"
		m["tls"] = true
	case "hy2":
		kind = "hysteria2"
	default:
		return false
	}
	host, _ := m["server"].(string)
	port, err := strconv.ParseUint(fmt.Sprint(m["port"]), 10, 16)
	if err != nil || port == 0 || host == "" || len(host) > 253 || strings.ContainsAny(host, " /@?#\\\t") {
		return false
	}
	if strings.Contains(host, ":") && net.ParseIP(host) == nil {
		return false
	}
	m["type"], m["port"] = kind, int(port)
	if kind == "http" || kind == "socks5" {
		delete(m, "headers")
	}
	return true
}

// Plain proxy URLs require percent-decoding credentials (including ':' and
// '@' inside passwords). A subscription URL is never guessed to be a node.
func simpleNode(line string) (map[string]any, bool) {
	u, e := url.Parse(line)
	if e != nil || u.Hostname() == "" || (u.Path != "" && u.Path != "/") {
		return nil, false
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks", "socks5h":
	default:
		return nil, false
	}
	user, pass := u.User.Username(), ""
	if p, set := u.User.Password(); set {
		pass = p
	} else if u.User != nil {
		if b, e := convert.TryDecodeBase64(user); e == nil && bytes.Contains(b, []byte(":")) {
			user, pass, _ = strings.Cut(string(b), ":")
		}
	}
	return map[string]any{"type": u.Scheme, "server": u.Hostname(), "port": u.Port(), "username": user, "password": pass, "name": u.Fragment}, true
}

func decodeNodes(data []byte) (rows []map[string]any, err error) {
	defer func() {
		if recover() != nil {
			rows = nil
			err = errFeed
		}
	}()
	if len(data) == 0 || len(data) > maxFeed {
		return nil, errFeed
	}
	data = bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}))
	if b, e := convert.TryDecodeBase64(string(data)); e == nil {
		data = bytes.TrimSpace(b)
	}
	var payload struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if bytes.Contains(data, []byte("proxies:")) || bytes.HasPrefix(data, []byte("{")) || bytes.HasPrefix(data, []byte("---")) {
		if yaml.Unmarshal(data, &payload) != nil || len(payload.Proxies) > maxNodes {
			return nil, errFeed
		}
		return payload.Proxies, nil
	}
	if bytes.Count(data, []byte("\n")) > maxNodes*2 {
		return nil, errFeed
	}
	for _, line := range bytes.Split(data, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) > 32768 || !bytes.Contains(line, []byte("://")) {
			continue
		}
		if m, ok := simpleNode(string(line)); ok {
			rows = append(rows, m)
		} else if list, e := convert.ConvertsV2Ray(line); e == nil {
			rows = append(rows, list...)
		}
		if len(rows) > maxNodes {
			return nil, errFeed
		}
	}
	return rows, nil
}

func parseNodes(source string, data []byte) ([]proxyNode, error) {
	rows, err := decodeNodes(data)
	if err != nil {
		return nil, err
	}
	var out []proxyNode
	seen := map[string]int{}
	for _, m := range rows {
		// An explicit strict policy takes precedence. Legacy profiles did
		// not persist this field. Never send a blanket skip to the adapter.
		allowExpired, parseErr := strconv.ParseBool(fmt.Sprint(m["skip-cert-verify"]))
		if !normalizeProxy(m) {
			continue
		}
		kind := m["type"].(string)
		name, _ := m["name"].(string)
		name = shortName(name)
		if name == "" {
			name = fmt.Sprint(m["server"], ":", m["port"])
		}
		key := kind + "\x00" + name
		seen[key]++
		if seen[key] > 1 {
			name += fmt.Sprintf(" (%d)", seen[key])
		}
		m["name"] = name
		raw, err := json.Marshal(m)
		if err != nil || len(raw) > 64<<10 {
			continue
		}
		out = append(out, proxyNode{ID: digest(source + "\x00" + kind + "\x00" + name), Name: name, Type: kind, Data: raw, RequireValidDates: parseErr == nil && !allowExpired && tlsPeer(m) != ""})
	}
	if len(out) == 0 {
		return nil, errFeed
	}
	return out, nil
}

// Instantiate only the selected outbound. No hub, TUN, listener, DNS
// service, controller, script engine, or external process is started.
type nodeDialer struct{ net.Dialer }

func (nodeDialer) ListenPacket(ctx context.Context, network, address string, _ netip.AddrPort) (net.PacketConn, error) {
	return (&net.ListenConfig{}).ListenPacket(ctx, network, address)
}

func (n proxyNode) adapter() (C.Proxy, error) { return n.newAdapter("") }

func (n proxyNode) newAdapter(pin string) (p C.Proxy, err error) {
	defer func() {
		if recover() != nil {
			p = nil
			err = errNode
		}
	}()
	var m map[string]any
	if json.Unmarshal(n.Data, &m) != nil || !normalizeProxy(m) || m["type"] != n.Type {
		return nil, errNode
	}
	host := tlsPeer(m)
	if pin != "" {
		if host == "" {
			return nil, errNode
		}
		m["fingerprint"] = pin
	}
	p, err = adapter.ParseProxy(m, adapter.WithDialerForAPI(&nodeDialer{net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}}))
	if err != nil {
		return nil, errNode
	}
	if host != "" && pin == "" {
		return &chainProxy{Proxy: p, node: n, host: host}, nil
	}
	return p, nil
}

func viaNode(p C.Proxy) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (conn net.Conn, err error) {
		defer func() {
			if recover() != nil {
				conn = nil
				err = errNode
			}
		}()
		if network != "tcp" && network != "tcp4" && network != "tcp6" {
			return nil, errNode
		}
		dst := &C.Metadata{NetWork: C.TCP, Type: C.INNER}
		if dst.SetRemoteAddress(addr) != nil || dst.DstPort == 0 || !dst.Valid() {
			return nil, errNode
		}
		ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		c, e := p.DialContext(ctx, dst)
		if e != nil {
			return nil, proxyFailure(e)
		}
		return c, nil
	}
}
