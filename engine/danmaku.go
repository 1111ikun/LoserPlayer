package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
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

func danmuEndpoint(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || !mediaTarget(u) || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(raw, "\\\r\n\t#") {
		return "", errors.New("请填写弹幕服务根地址，可含路径，不能包含账号密码、查询串或片段")
	}
	if strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), "api.dandanplay.net") {
		return "", errors.New("官方接口需要应用授权，请填写已授权的兼容服务地址")
	}
	base := strings.TrimRight(u.String(), "/")
	for _, suffix := range []string{"/api/v2/match", "/api/v2/search/episodes", "/api/v2/search/anime"} {
		if strings.HasSuffix(base, suffix) {
			return strings.TrimSuffix(base, suffix) + "/api/v2", nil
		}
	}
	if !strings.HasSuffix(base, "/api/v2") {
		base += "/api/v2"
	}
	return base, nil
}
func shortDanmu(s string, limit int) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, s))
	if utf8.RuneCountInString(s) > limit {
		return string([]rune(s)[:limit])
	}
	return s
}

func parseDanmu(raw []byte) ([]danmuLine, error) {
	raw = bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf}))
	if len(raw) == 0 {
		return nil, nil
	}
	if len(raw) > 6*mib {
		return nil, errDanmuData
	}
	var out []danmuLine
	add := func(p, msg string, xmlStyle bool) {
		if len(out) >= 50000 || len(p) > 512 || len(msg) > 1024 {
			return
		}
		parts := strings.SplitN(p, ",", 5)
		idx := 2
		if xmlStyle {
			idx = 3
		}
		if len(parts) <= idx {
			return
		}
		at, err := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
		if err != nil || math.IsNaN(at) || at < 0 || at > 86400 {
			return
		}
		mode, _ := strconv.Atoi(strings.TrimSpace(parts[1]))
		switch mode {
		case 1, 2, 3:
			mode = 1
		case 4, 5:
		default:
			return
		}
		color, err := strconv.ParseUint(strings.TrimSpace(parts[idx]), 10, 32)
		if err != nil || color > 0xffffff {
			color = 0xffffff
		}
		if s := shortDanmu(msg, 70); s != "" {
			out = append(out, danmuLine{int(math.Round(at * 1000)), mode, int(color), s})
		}
	}
	if raw[0] == '<' {
		dec := xml.NewDecoder(bytes.NewReader(raw))
		var valid bool
		for {
			token, err := dec.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, errDanmuData
			}
			start, ok := token.(xml.StartElement)
			if !ok {
				continue
			}
			if start.Name.Local == "i" {
				valid = true
			}
			if start.Name.Local != "d" {
				continue
			}
			var m string
			if dec.DecodeElement(&m, &start) != nil {
				return nil, errDanmuData
			}
			for _, attr := range start.Attr {
				if attr.Name.Local == "p" {
					add(attr.Value, m, true)
				}
			}
		}
		if !valid {
			return nil, errDanmuData
		}
	} else {
		type comment struct{ P, M string }
		var v struct{ Comments []comment }
		if json.Unmarshal(raw, &v) != nil || v.Comments == nil {
			return nil, errDanmuData
		}
		for _, x := range v.Comments {
			add(x.P, x.M, false)
		}
	}
	return filterDanmu(out), nil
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
			rows[i] = rows[i*len(rows)/12000]
		}
		rows = rows[:12000]
	}
	return slices.Clip(rows)
}

func (c *client) dmRequest(ctx context.Context, endpoint string, body []byte, library bool) ([]byte, error) {
	method := "GET"
	if body != nil {
		method = "POST"
	}
	req, e := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if e != nil {
		return nil, errDanmu
	}
	req.Header.Set("User-Agent", agent)
	if library {
		c.authorize(req)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, e := c.http.Do(req)
	if e != nil {
		return nil, errDanmu
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 && library {
		return nil, nil
	}
	if resp.StatusCode != 200 {
		return nil, errDanmu
	}
	b, e := readLimited(resp.Body, 6*mib)
	if e != nil {
		return nil, errDanmu
	}
	return b, nil
}

type dmHit struct {
	EpisodeID                json.Number
	AnimeTitle, EpisodeTitle string
}

func dmChoices(hits []dmHit) []danmuChoice {
	var list []danmuChoice
	seen := map[string]bool{}
	for _, h := range hits {
		id := h.EpisodeID.String()
		if n, err := strconv.ParseUint(id, 10, 64); err != nil || n == 0 || seen[id] {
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
func (c *client) dmMatch(ctx context.Context, base string, it item, query string, manual bool) ([]danmuChoice, bool, error) {
	it = commentItem(it)
	name := it.Name
	original := commentTitle(it.OriginalTitle)
	if it.Type == "Episode" {
		name = it.SeriesName
		original = ""
		if query == "" && name == "" && shareID(it.SeriesId) {
			if show, e := pickerAnchor(ctx, c, it.SeriesId); e == nil && show.Type == "Series" {
				name, original = commentTitle(show.Name), commentTitle(show.OriginalTitle)
			}
		}
	}
	if name == "" {
		name = original
	}
	name = shortDanmu(name, 120)
	if query != "" {
		name = shortDanmu(commentTitle(query), 120)
	}
	if name == "" {
		return nil, false, errors.New("缺少片名，无法搜索弹幕")
	}
	var failed bool
	if !manual && (it.Type != "Episode" || it.ParentIndexNumber > 0 && it.IndexNumber > 0) {
		file := name
		if it.Type == "Episode" {
			file += fmt.Sprintf(" S%02dE%02d", it.ParentIndexNumber, it.IndexNumber)
		}
		body, _ := json.Marshal(map[string]any{"fileName": file + ".mkv", "matchMode": "fileNameOnly"})
		attempt, stop := context.WithTimeout(ctx, 2500*time.Millisecond)
		raw, e := c.dmRequest(attempt, base+"/match", body, false)
		stop()
		var match struct {
			IsMatched bool
			Matches   []dmHit
		}
		if e == nil && json.Unmarshal(raw, &match) == nil {
			if list := dmChoices(match.Matches); len(list) > 0 {
				return list, match.IsMatched && len(list) == 1, nil
			}
		} else {
			failed = true
		}
	}
	args := url.Values{}
	if query == "" && it.Type == "Episode" && it.IndexNumber > 0 {
		args.Set("episode", strconv.Itoa(it.IndexNumber))
	}
	list, err := c.searchComments(ctx, base, args, name)
	if err != nil || len(list) > 0 || query != "" {
		return list, false, err
	}
	// Only retry an alternative display title when the primary search is
	// empty. An episode's own OriginalTitle can be a spoiler, not a series.
	if it.Type == "Episode" && shareID(it.SeriesId) && original == "" {
		if show, e := pickerAnchor(ctx, c, it.SeriesId); e == nil && show.Type == "Series" {
			original = commentTitle(show.OriginalTitle)
		}
	}
	if original != "" && titleKey(original) != titleKey(name) {
		list, err = c.searchComments(ctx, base, args, shortDanmu(original, 120))
	}
	if failed && len(list) == 0 {
		err = errDanmu
	}
	return list, false, err
}

func (c *client) searchComments(ctx context.Context, base string, args url.Values, name string) ([]danmuChoice, error) {
	attempt, stop := context.WithTimeout(ctx, 2*time.Second)
	episodes, err := c.searchEpisodes(attempt, base, args, name)
	stop()
	if ctx.Err() != nil || len(episodes) > 0 {
		return episodes, err
	}
	// Some v2 servers only expose the title -> bangumi -> episodes flow.
	// Never infer an episode ID from a work ID, even if there is just one hit.
	raw, e := c.dmRequest(ctx, base+"/search/anime?"+url.Values{"keyword": {name}}.Encode(), nil, false)
	var data struct {
		Animes []struct {
			AnimeID    json.Number
			AnimeTitle string
		}
	}
	if e != nil || json.Unmarshal(raw, &data) != nil || data.Animes == nil {
		return nil, err
	}
	var list []danmuChoice
	seen := map[string]bool{}
	for _, a := range data.Animes {
		id := a.AnimeID.String()
		title := shortDanmu(a.AnimeTitle, 80)
		if n, e := strconv.ParseUint(id, 10, 64); e != nil || n == 0 || seen[id] || title == "" {
			continue
		}
		seen[id] = true
		list = append(list, danmuChoice{"a" + id, title + " · 选择分集"})
		if len(list) >= 100 {
			break
		}
	}
	return list, nil
}

func (c *client) searchEpisodes(ctx context.Context, base string, args url.Values, name string) ([]danmuChoice, error) {
	args.Set("anime", name)
	raw, e := c.dmRequest(ctx, base+"/search/episodes?"+args.Encode(), nil, false)
	if e != nil {
		return nil, e
	}
	var data struct {
		Animes []struct {
			AnimeTitle string
			Episodes   []dmHit
		}
	}
	if json.Unmarshal(raw, &data) != nil || data.Animes == nil {
		return nil, errDanmu
	}
	var hits []dmHit
	for _, a := range data.Animes {
		for _, ep := range a.Episodes {
			ep.AnimeTitle = a.AnimeTitle
			hits = append(hits, ep)
		}
	}
	return dmChoices(hits), nil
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
		key := serverKey(owner.root)
		sources = db.dmProviders(key)
		legacy = db.Danmu[key] != ""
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
	ctx, cancel := context.WithTimeout(owner.ctx, 15*time.Second)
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
			raw, localErr := owner.dmRequest(sub, owner.root.String()+"/emby/api/danmu/"+url.PathEscape(q.ID)+"/raw", nil, true)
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
