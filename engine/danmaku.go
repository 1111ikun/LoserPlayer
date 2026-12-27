package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// IDs are opaque strings across the bridge. In particular, Lua/JS numbers
// cannot represent all comment library IDs exactly.
type danmuChoice struct{ ID, Label string }
type danmuLine struct {
	At, Mode, Color int
	Text            string
	FaceText        string `json:",omitempty"`
}
type danmuView struct {
	Enabled, Custom bool
	Sources         []dmLabel `json:",omitempty"`
	Selected        string
	Origin          string
	Note            string
	Choices         []danmuChoice `json:",omitempty"`
	Lines           []danmuLine   `json:",omitempty"`
}
type danmuSession struct {
	sync.Mutex
	enabled  bool
	serial   uint64
	stop     context.CancelFunc
	lastID   string
	at       time.Time
	last     danmuView
	season   publicSeason
	manual   publicBinding
	iq       iqAlbum
	selected string
}

type publicBinding struct {
	series, source string
	season         int
}

func (d *danmuSession) reset() {
	d.Lock()
	defer d.Unlock()
	d.serial++
	if d.stop != nil {
		d.stop()
		d.stop = nil
	}
	d.enabled = false
	d.lastID = ""
	d.last = danmuView{}
	d.season = publicSeason{}
	d.manual = publicBinding{}
	d.iq = iqAlbum{}
	d.selected = ""
}

var errDanmu = errors.New("弹幕服务不可用，请检查地址或稍后重试")
var errDanmuData = errors.New("弹幕格式不支持，请使用弹弹play JSON 或 B 站 XML")

func danmuEndpoint(raw string, signed bool) (string, error) {
	raw = strings.TrimFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) })
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || !mediaTarget(u) || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(raw, "\\\r\n\t#") {
		return "", errors.New("请填写弹幕服务根地址，可含路径，不能包含账号密码、查询串或片段")
	}
	if strings.EqualFold(u.Hostname(), "github.com") {
		return "", errors.New("这是 GitHub 项目页，请填写部署后的弹幕服务地址")
	}
	if signed && u.Scheme != "https" {
		return "", errors.New("签名验证需要 HTTPS 服务地址")
	}
	if !signed && strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), "api.dandanplay.net") {
		return "", errors.New("弹弹play 官方接口需要开启签名验证并填写 AppId 和 AppSecret")
	}
	base := strings.TrimRight(u.String(), "/")
	for _, suffix := range []string{"/api/v2/match", "/api/v2/search/episodes", "/api/v2/search/anime"} {
		if strings.HasSuffix(base, suffix) {
			return strings.TrimSuffix(base, suffix) + "/api/v2", nil
		}
	}
	if strings.HasSuffix(base, "/api") {
		base += "/v2"
	} else if !strings.HasSuffix(base, "/api/v2") {
		base += "/api/v2"
	}
	return base, nil
}
func shortDanmu(s string, limit int) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || (unicode.Is(unicode.Cf, r) && r != '\u200d') {
			return ' '
		}
		return r
	}, s))
	if utf8.RuneCountInString(s) > limit {
		return string([]rune(s)[:limit])
	}
	return s
}

func filterDanmu(out []danmuLine) []danmuLine {
	slices.SortStableFunc(out, func(a, b danmuLine) int { return a.At - b.At })
	// Keep a bounded, time-distributed sample on very dense episodes.
	last := map[string]int{}
	slot, count := -1, 0
	rows := out[:0]
	for _, x := range out {
		if n, ok := last[x.Text]; ok && x.At-n < 6000 {
			continue
		}
		if slot != x.At/1000 {
			slot = x.At / 1000
			count = 0
		}
		if count >= 18 {
			continue
		}
		count++
		last[x.Text] = x.At
		rows = append(rows, x)
	}
	if len(rows) > 12000 {
		for i := 0; i < 12000; i++ {
			rows[i] = rows[int64(i)*int64(len(rows)-1)/11999]
		}
		rows = slices.Clone(rows[:12000])
	}
	// Keep source text authoritative. An optional rendering alternative is computed once per retained cue.
	for i := range rows {
		line := &rows[i]
		if text := expandDanmuFaces(line.Text); text != line.Text {
			line.FaceText = text
		}
	}
	clear(out[len(rows):])
	return slices.Clip(rows)
}

// Only library requests may carry media-server credentials. Service paths
// are built locally from a validated provider, never from a search response.
func (c *client) dmOpen(ctx context.Context, provider *dmProvider, endpoint string, body []byte) (io.ReadCloser, error) {
	method := "GET"
	if body != nil {
		method = "POST"
	}
	if provider != nil {
		endpoint = provider.Base + endpoint
	}
	req, e := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if e != nil {
		return nil, errDanmu
	}
	req.Header.Set("User-Agent", agent)
	if provider == nil {
		c.authorize(req)
	} else if provider.Auth != nil {
		if err := provider.Auth.sign(req, time.Now()); err != nil {
			return nil, err
		}
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, e := c.http.Do(req)
	if e != nil {
		if provider != nil {
			return nil, dmConnectionError(e)
		}
		return nil, errDanmu
	}
	if resp.StatusCode == http.StatusOK {
		return resp.Body, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 && provider == nil {
		return nil, nil
	}
	if provider != nil && resp.StatusCode == http.StatusNotFound && strings.Contains(req.URL.Path, "/comment/") {
		var v struct{ Comments []json.RawMessage }
		raw, _ := readLimited(resp.Body, 4096)
		if json.Unmarshal(raw, &v) == nil && v.Comments != nil && len(v.Comments) == 0 {
			return nil, nil
		}
	}
	if provider != nil {
		return nil, dmResponseError(resp)
	}
	return nil, errDanmu
}

func (c *client) dmRequest(ctx context.Context, provider *dmProvider, endpoint string, body []byte) ([]byte, error) {
	stream, err := c.dmOpen(ctx, provider, endpoint, body)
	if err != nil || stream == nil {
		return nil, err
	}
	defer stream.Close()
	b, e := readLimited(stream, 6*mib)
	if e != nil {
		return nil, errDanmu
	}
	return b, nil
}

type dmHit struct {
	EpisodeID                json.Number
	AnimeTitle, EpisodeTitle string
	Type, TypeDescription    string
	EpisodeNumber            json.RawMessage
	byTMDB                   bool // Set locally for official searches restricted to this work.
}

func dmChoices(hits []dmHit) []danmuChoice {
	var list []danmuChoice
	seen := map[string]bool{}
	for _, h := range hits {
		id := h.EpisodeID.String()
		if !validDanmuID(id) || seen[id] {
			continue
		}
		seen[id] = true
		label := shortDanmu(h.AnimeTitle+"  "+h.EpisodeTitle, 95)
		if label == "" {
			label = "弹幕库 " + id
		}
		list = append(list, danmuChoice{id, label})
		if len(list) >= 200 {
			break
		}
	}
	return list
}
func readDanmuFile(name string) ([]danmuLine, error) {
	path, err := selectDanmuFile(name)
	if err != nil {
		return nil, err
	}
	if path == "" {
		return nil, errors.New("已取消导入")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("无法读取弹幕文件")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("无法读取弹幕文件")
	}
	defer f.Close()
	raw, err := readLimited(f, 6*mib)
	if err != nil {
		return nil, errors.New("无法读取弹幕文件，文件上限 6 MiB")
	}
	lines, err := parseDanmu(raw)
	if err == nil && len(lines) == 0 {
		err = errors.New("文件中没有可显示的弹幕")
	}
	return lines, err
}

func (c *client) danmaku(q command) (danmuView, error) {
	owner, err := c.route(&q)
	if err != nil || !shareID(q.ID) {
		return danmuView{}, errScope
	}
	d := &owner.danmu
	if prefs, readErr := readSettings(); readErr != nil || prefs.DanmuDisabled {
		d.reset()
		if readErr != nil {
			return danmuView{}, readErr
		}
		return danmuView{Note: "弹幕总开关已关闭，请在设置 → 弹幕中开启"}, nil
	}
	if q.Kind == "off" {
		d.reset()
	}
	networkMu.Lock()
	db, e := loadNetwork()
	var sources []dmProvider
	legacy := false
	if e == nil {
		sources = db.dmProviders()
		legacy = db.LegacyComment
	}
	networkMu.Unlock()
	labels, custom := sourceLabels(sources)
	v := danmuView{Custom: custom, Sources: labels}
	if legacy && q.Kind == "select" && !strings.HasPrefix(q.Source, "ext:") {
		if n, e := strconv.ParseUint(q.Source, 10, 64); e != nil || n == 0 {
			return v, errors.New("请选择正确的弹幕库")
		}
	}
	if q.Kind == "off" {
		return v, nil
	}
	if q.Kind == "file" {
		lines, err := readDanmuFile(q.Text)
		if err != nil {
			return v, err
		}
		v.Lines, v.Origin, v.Enabled = lines, "本地文件", true
		v.Note = fmt.Sprintf("本地弹幕 %d 条，仅本片有效", len(lines))
		return v, nil
	}
	if e != nil {
		return v, e
	}
	sources = slices.DeleteFunc(sources, func(s dmProvider) bool { return s.Disabled })
	if q.Kind == "paste" {
		q.Text = pasteEpisodeLink()
		if q.Text == "" {
			return v, errors.New("请先复制支持的公开分集链接")
		}
		q.Kind = "link"
	}
	q.Text = strings.TrimSpace(q.Text)
	d.Lock()
	switch q.Kind {
	case "auto":
		if !d.enabled {
			d.Unlock()
			return v, nil
		}
	case "pick":
		if q.Source != "" && !slices.ContainsFunc(sources, func(s dmProvider) bool { return s.ID == q.Source }) {
			d.Unlock()
			return v, errors.New("该弹幕源已停用")
		}
		d.selected = q.Source
		q.Source = ""
		d.enabled = true
	case "enable":
		d.selected = ""
		d.enabled = true
	case "search", "select", "local", "link":
		d.enabled = true
	default:
		d.Unlock()
		return v, errors.New("无效的弹幕操作")
	}
	v.Selected, v.Enabled = d.selected, true
	if d.stop != nil {
		d.stop()
	}
	d.serial++
	rev := d.serial
	key := owner.scopedID(q.ID)
	if q.Kind == "auto" && key == d.lastID && time.Since(d.at) < 10*time.Minute {
		v = d.last
		d.Unlock()
		return v, nil
	}
	if q.Kind != "search" {
		d.lastID, d.last = "", danmuView{}
	}
	timeout := 15 * time.Second
	if custom && q.Kind != "local" && q.Kind != "link" {
		timeout = dmFetchTimeout + 3*time.Second
	}
	ctx, cancel := context.WithTimeout(owner.ctx, timeout)
	d.stop = cancel
	d.Unlock()
	defer cancel()
	if q.Kind == "link" {
		v.Origin = "公共弹幕库"
		v.Lines, err = owner.linkComments(ctx, q.Text)
	} else {
		if q.Kind == "local" || (!legacy && v.Selected == "" && (q.Kind == "enable" || q.Kind == "auto")) {
			v.Origin = "本服"
			sub, stop := context.WithTimeout(ctx, 2200*time.Millisecond)
			raw, localErr := owner.dmRequest(sub, nil, owner.root.String()+"/emby/api/danmu/"+url.PathEscape(q.ID)+"/raw", nil)
			stop()
			if localErr == nil {
				v.Lines, localErr = parseDanmu(raw)
			}
			if q.Kind == "local" {
				err = localErr
			}
		}
		if len(v.Lines) == 0 && q.Kind != "local" {
			v.Origin = ""
			err = owner.parallelComments(ctx, q, sources, legacy, &v)
		}
	}
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			v.Note = "弹幕查询超时，请重试"
		} else {
			v.Note = err.Error()
		}
	} else if len(v.Lines) > 0 {
		v.Note = fmt.Sprintf("已加载 %d 条弹幕", len(v.Lines))
	} else if v.Note == "" {
		v.Note = "当前来源暂无弹幕"
	}
	d.Lock()
	defer d.Unlock()
	if rev != d.serial || owner.ctx.Err() != nil {
		return danmuView{}, context.Canceled
	}
	if len(v.Lines) > 0 {
		d.lastID, d.at, d.last = key, time.Now(), v
	}
	return v, nil
}
