package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

var deviceLabel = "Windows"

const version = "1.0.20"

func platformAgent(label string) string {
	return "LoserPlayer/" + version + " (" + label + ")"
}

var agent = platformAgent(deviceLabel)
var errUnauthorized = errors.New("账号或密码错误，或登录已失效")

type apiStatus int

func (e apiStatus) Error() string { return fmt.Sprintf("面板接口返回 HTTP %d", int(e)) }

type client struct {
	batch               watchBatch
	week                weeklyCache
	calendar            airCache
	danmu               danmuSession
	links               linkedLibrary
	sharing             atomic.Pointer[followShare]
	parent              *client
	scope               string
	receiver            atomic.Pointer[embyReceiver]
	tmdbAfter           atomic.Int64
	next                nextSlot
	upcoming            nextPlayback
	episode             episodeDownload
	version             atomic.Pointer[episodeVersion]
	largeHeaders        headerHints
	replays             replayHints
	recent              atomic.Pointer[hotVersions]
	saved               atomic.Bool
	root                *url.URL
	loginID             int64
	ctx                 context.Context
	cancel              context.CancelFunc
	pages               pageCache
	warming             atomic.Int32
	user, token, device string
	userName            string
	shared              bool
	viewOrder           []string
	http                *http.Client
	art                 artworkCache
	lists               pageCache
	lastDetail          sourceSnapshot
	node                nodeHint
	network             routeMux
	lastMedia           atomic.Pointer[string]
}

func newClient(raw string) (*client, error) {
	u, err := serverURL(raw)
	if err != nil {
		return nil, err
	}
	c := &client{root: u}
	if err := c.setupNetwork(); err != nil {
		return nil, err
	}
	c.http = &http.Client{Transport: &c.network, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	c.ctx, c.cancel = context.WithCancel(context.Background())
	return c, nil
}

// Playback URLs are supplied independently by the media server. A legacy
// splitter may hand off between HTTP and HTTPS in either direction.
// Validate every hop. Never derive credentials or a storage class from a URL.
func mediaTarget(to *url.URL) bool {
	return to != nil && to.Hostname() != "" && to.User == nil && (to.Scheme == "https" || to.Scheme == "http")
}

// Keep HTTPS downgrade protection for non-playback resources and subscriptions.
func allowedTarget(from, to *url.URL) bool {
	return mediaTarget(to) && (from == nil || from.Scheme == "http" || to.Scheme == "https")
}
func deviceID() string {
	dir, _ := os.UserConfigDir()
	dir = filepath.Join(dir, "LoserPlayer")
	file := filepath.Join(dir, "device.id")
	if b, e := os.ReadFile(file); e == nil && len(b) == 32 {
		if _, e = hex.DecodeString(string(b)); e == nil {
			return string(b)
		}
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	id := hex.EncodeToString(b)
	if os.MkdirAll(dir, 0700) == nil {
		_ = os.WriteFile(file, []byte(id), 0600)
	}
	return id
}
func (c *client) authorize(r *http.Request) {
	r.Header.Set("User-Agent", agent)
	r.Header.Set("X-Emby-Authorization", fmt.Sprintf(`MediaBrowser Client="LoserPlayer", Device="%s", DeviceId="%s", Version="%s"`, deviceLabel, c.device, version))
	if c.token != "" {
		r.Header.Set("X-Emby-Token", c.token)
	}
}
func (c *client) isAPI(u *url.URL) bool {
	return strings.EqualFold(u.Host, c.root.Host) && u.Scheme == c.root.Scheme && strings.HasPrefix(u.Path, c.root.Path+"/") && !strings.Contains(u.Path, "/v1/stream/")
}
func (c *client) resolve(raw string) (*url.URL, error) {
	return c.resolveURL(raw, false)
}

func (c *client) resolveURL(raw string, playback bool) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || raw == "" {
		return nil, errors.New("无效的流地址")
	}
	if !u.IsAbs() && u.Host != "" {
		if !playback {
			return nil, errors.New("无效的资源地址")
		}
		// A scheme-relative CDN URL inherits the scheme, not the panel path.
		u.Scheme = c.root.Scheme
	}
	if !u.IsAbs() {
		// The signature can cover the escaped form of the media path.
		p := "/" + strings.TrimLeft(u.Path, "/")
		escaped := "/" + strings.TrimLeft(u.EscapedPath(), "/")
		if c.root.Path != "" && !strings.HasPrefix(p, c.root.Path+"/") {
			p = c.root.Path + p
			escaped = c.root.EscapedPath() + escaped
		}
		u.Path, u.RawPath = p, escaped
		u.Host = c.root.Host
		u.Scheme = c.root.Scheme
	}
	if !mediaTarget(u) {
		return nil, errors.New("无效的 HTTP 或 HTTPS 地址")
	}
	if !playback && !allowedTarget(c.root, u) {
		return nil, errors.New("资源地址不允许从 HTTPS 跳转到 HTTP")
	}
	return u, nil
}
func (c *client) call(ctx context.Context, path string, body, out any) error {
	return c.request(ctx, path, body, out, "")
}
func (c *client) request(ctx context.Context, path string, body, out any, method string) error {
	return c.requestUsing(ctx, c.http, path, body, out, method)
}
func (c *client) requestUsing(ctx context.Context, transport *http.Client, path string, body, out any, method string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if method == "" {
		method = "GET"
	}
	var data []byte
	if body != nil {
		method = "POST"
		data, _ = json.Marshal(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.root.String()+"/emby"+path, bytes.NewReader(data))
	if err != nil {
		return errors.New("请求地址错误")
	}
	req.Header.Set("Content-Type", "application/json")
	c.authorize(req)
	resp, err := transport.Do(req)
	if err != nil {
		return errors.New("连接失败，请检查服务器地址、网络和证书")
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 {
		return errUnauthorized
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return apiStatus(resp.StatusCode)
	}
	b, err := readLimited(resp.Body, 12*mib)
	if err != nil {
		return errors.New("面板响应不完整")
	}
	// List endpoints accept arrays and envelopes. Their caller decodes the
	// selected shape directly from this owned buffer, without an extra scan/copy.
	if raw, ok := out.(*json.RawMessage); ok {
		*raw = bytes.TrimSpace(b)
		return nil
	}
	if out != nil && json.Unmarshal(b, out) != nil {
		return errors.New("不是有效的 Emby 接口响应，请检查反代路径")
	}
	return nil
}
func (c *client) login(user, password string) error {
	var auth struct {
		AccessToken string
		User        viewUser
		ServerId    string
	}
	if err := c.call(context.Background(), "/Users/AuthenticateByName", map[string]string{"Username": user, "Pw": password}, &auth); err != nil {
		return err
	}
	if auth.AccessToken == "" || auth.User.Id == "" {
		return errors.New("服务器没有返回登录凭据")
	}
	c.user, c.token = auth.User.Id, auth.AccessToken
	c.userName = auth.User.Name
	if c.userName == "" {
		c.userName = user
	}
	if auth.User.ServerId == "" {
		auth.User.ServerId = auth.ServerId
	}
	c.viewOrder = auth.User.orderedViews()
	return nil
}
