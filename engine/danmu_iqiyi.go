package main

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	_ "embed"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Generated from the public TV and animation catalogues by tools/iqiyi_index.py.
// Look titles up locally. Only send an album or episode ID to the platform.
//
//go:embed iqiyi_index.json.gz
var iqIndexData []byte

type iqTitle struct {
	ID     int64
	Title  string
	Year   int
	key    string
	season int
}

var iqTitles = sync.OnceValue(func() []iqTitle {
	r, e := gzip.NewReader(bytes.NewReader(iqIndexData))
	if e != nil {
		return nil
	}
	defer r.Close()
	var entries []iqTitle
	if json.NewDecoder(r).Decode(&entries) != nil {
		return nil
	}
	for i := range entries {
		entries[i].key, entries[i].season = splitSeason(entries[i].Title)
	}
	return entries
})

func iqChoices(it item, query string, manual bool) ([]danmuChoice, bool) {
	if it.Type != "Episode" && (!manual || query == "") {
		return nil, false
	}
	name := it.SeriesName
	if query != "" {
		name = commentTitle(query)
	}
	key, season := splitSeason(name)
	if key == "" {
		return nil, false
	}
	if season == 0 {
		season = max(1, it.ParentIndexNumber)
	}
	var exact, near []danmuChoice
	for _, row := range iqTitles() {
		alias, n := row.key, row.season
		same := alias == key && max(1, n) == season
		if !same && !(manual && strings.Contains(alias, key)) && !(alias == key && n == 0 && season > 1) {
			continue
		}
		choice := danmuChoice{fmt.Sprintf("iq:%d", row.ID), shortDanmu(row.Title, 64)}
		if row.Year > 0 {
			choice.Label += fmt.Sprintf(" · %d", row.Year)
		}
		if same {
			exact = append(exact, choice)
		} else if len(near) < 60 {
			near = append(near, choice)
		}
	}
	if !manual && len(exact) == 1 && it.ParentIndexNumber > 0 && it.IndexNumber > 0 {
		return exact, true
	}
	return append(exact, near...), false
}

type iqEpisode struct {
	TV       json.Number `json:"tvId"`
	Order    int
	Duration string
}
type iqAlbum struct {
	id       int64
	page     int
	title    string
	episodes []iqEpisode
	expires  time.Time
}

func iqSeconds(text string) int64 {
	parts := strings.Split(text, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0
	}
	var total int64
	for i, p := range parts {
		n, err := strconv.ParseInt(p, 10, 32)
		if err != nil || n < 0 || n > 600 || i > 0 && n >= 60 {
			return 0
		}
		total = total*60 + n
	}
	return total
}

func (c *client) iqAlbumInfo(ctx context.Context, album int64, page int) (iqAlbum, error) {
	d := &c.danmu
	d.Lock()
	old := d.iq
	d.Unlock()
	if old.id == album && old.page == page && time.Now().Before(old.expires) {
		return old, nil
	}
	rows := iqTitles()
	at := slices.IndexFunc(rows, func(w iqTitle) bool { return w.ID == album })
	if at < 0 || page < 1 || page > 100 {
		return iqAlbum{}, errPublicData
	}
	raw, e := c.publicGet(ctx, fmt.Sprintf("https://pcw-api.iqiyi.com/albums/album/avlistinfo?aid=%d&page=%d&size=100", album, page), 6*mib)
	var result struct {
		Code string
		Data struct {
			Album    json.Number `json:"albumId"`
			Episodes []iqEpisode `json:"epsodelist"`
		}
	}
	if e != nil || json.Unmarshal(raw, &result) != nil || result.Code != "A00000" || result.Data.Album.String() != strconv.FormatInt(album, 10) {
		return iqAlbum{}, errPublicData
	}
	show := iqAlbum{id: album, title: rows[at].Title, page: page, expires: time.Now().Add(time.Hour)}
	for _, ep := range result.Data.Episodes {
		id, e := ep.TV.Int64()
		if e == nil && id > 999 && ep.Order > 0 && iqSeconds(ep.Duration) > 0 {
			show.episodes = append(show.episodes, ep)
		}
	}
	if len(show.episodes) == 0 {
		return iqAlbum{}, errors.New("爱奇艺未提供可用分集")
	}
	d.Lock()
	if ctx.Err() == nil {
		d.iq = show
	}
	d.Unlock()
	return show, nil
}

func (c *client) iqComments(ctx context.Context, q command, it item, v *danmuView) error {
	key := q.Source
	if q.Kind != "select" {
		key = ""
		if q.Kind == "auto" {
			d := &c.danmu
			d.Lock()
			saved := d.manual
			d.Unlock()
			if saved.series == it.SeriesId && saved.season == it.ParentIndexNumber && strings.HasPrefix(saved.source, "iq:") {
				key = saved.source
			}
		}
		if key == "" {
			list, ok := iqChoices(it, q.Text, q.Kind == "search")
			if !ok {
				v.Choices = list
				return nil
			}
			key = list[0].ID
		}
	}
	tokens := strings.Split(key, ":")
	if len(tokens) < 2 || len(tokens) > 3 || tokens[0] != "iq" {
		return errPublicData
	}
	album, e := strconv.ParseInt(tokens[1], 10, 64)
	if e != nil || album <= 0 {
		return errPublicData
	}
	page := max(1, (it.IndexNumber-1)/100+1)
	show, e := c.iqAlbumInfo(ctx, album, page)
	if e != nil {
		return e
	}
	var chosen iqEpisode
	var matches int
	for _, ep := range show.episodes {
		if (len(tokens) == 3 && tokens[2] == ep.TV.String()) || (len(tokens) == 2 && it.IndexNumber == ep.Order) {
			chosen = ep
			matches++
		}
	}
	if len(tokens) == 3 && matches != 1 {
		return errors.New("分集已失效，请重新搜索")
	}
	if len(tokens) == 2 && (q.Kind == "select" || matches != 1 || differentCut(it.RunTimeTicks, iqSeconds(chosen.Duration)*1000)) {
		v.Note = "请选择对应集数"
		if q.Kind != "select" && matches == 1 {
			v.Note = "片长差异较大，请核对版本和集数"
		}
		for _, ep := range show.episodes {
			v.Choices = append(v.Choices, danmuChoice{key + ":" + ep.TV.String(), fmt.Sprintf("第 %d 集 · %s · %s", ep.Order, ep.Duration, show.title)})
		}
		return nil
	}
	v.Lines, e = c.iqSegments(ctx, chosen)
	if e == nil && len(v.Lines) > 0 && q.Kind == "select" {
		d := &c.danmu
		d.Lock()
		if ctx.Err() == nil {
			d.manual = publicBinding{}
			if shareID(it.SeriesId) && it.ParentIndexNumber > 0 && it.IndexNumber == chosen.Order {
				d.manual = publicBinding{it.SeriesId, "iq:" + tokens[1], it.ParentIndexNumber}
			}
		}
		d.Unlock()
	}
	return e
}

func differentCut(ticks, publicMs int64) bool {
	ms := ticks / 10000
	return ms > 0 && publicMs > 0 && max(ms, publicMs)-min(ms, publicMs) > max(180000, ms/4)
}

func iqSegment(b []byte) ([]danmuLine, error) {
	r, e := zlib.NewReader(bytes.NewReader(b))
	if e != nil {
		return nil, errDanmuData
	}
	defer r.Close()
	raw, e := readLimited(r, 3*mib)
	var result struct {
		XMLName xml.Name `xml:"danmu"`
		Code    string   `xml:"code"`
		Lines   []struct {
			Time    int    `xml:"showTime"`
			Color   string `xml:"color"`
			Content string `xml:"content"`
		} `xml:"data>entry>list>bulletInfo"`
	}
	if e != nil || xml.Unmarshal(raw, &result) != nil || result.Code != "A00000" {
		return nil, errDanmuData
	}
	var lines []danmuLine
	for _, v := range result.Lines {
		if len(lines) >= 4000 {
			break
		}
		if v.Time < 0 || v.Time > 86400 || len(v.Content) > 1024 {
			continue
		}
		color, e := strconv.ParseUint(v.Color, 16, 24)
		if e != nil {
			color = 0xffffff
		}
		if msg := shortDanmu(v.Content, 70); msg != "" {
			lines = append(lines, danmuLine{At: v.Time * 1000, Mode: 1, Color: int(color), Text: msg})
		}
	}
	return lines, nil
}

// The public API returns five-minute segments. Limit both parallelism and
// response sizes. A missing segment doesn't discard all of the others.
func (c *client) iqSegments(ctx context.Context, ep iqEpisode) ([]danmuLine, error) {
	id := ep.TV.String()
	if n, e := ep.TV.Int64(); e != nil || n <= 999 {
		return nil, errPublicData
	}
	n := min(24, int((iqSeconds(ep.Duration)+299)/300))
	parts := make([][]danmuLine, n)
	failed := make([]error, n)
	jobs := make(chan int, n)
	for i := range n {
		jobs <- i
	}
	close(jobs)
	var workers sync.WaitGroup
	for range min(n, 3) {
		workers.Go(func() {
			for i := range jobs {
				if ctx.Err() != nil {
					return
				}
				data, err := c.publicGet(ctx, fmt.Sprintf("https://cmts.iqiyi.com/bullet/%s/%s/%s_300_%d.z", id[len(id)-4:len(id)-2], id[len(id)-2:], id, i+1), mib)
				if err != nil {
					failed[i] = err
					continue
				}
				parts[i], failed[i] = iqSegment(data)
			}
		})
	}
	workers.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	lines := slices.Concat(parts...)
	if len(lines) == 0 && errors.Join(failed...) != nil {
		return nil, errPublicData
	}
	return filterDanmu(lines), nil
}

// Only a user-pasted, canonical public episode URL may be passed to this
// service. Never forward a stream URL, local path, tracking query or headers.
var episodeLinks = map[string]*regexp.Regexp{
	"www.iqiyi.com": regexp.MustCompile(`^/v_[a-zA-Z0-9]+\.html$`),
	"v.qq.com":      regexp.MustCompile(`^/x/(?:cover/[A-Za-z0-9]+|page)/[A-Za-z0-9]+\.html$`),
	"www.mgtv.com":  regexp.MustCompile(`^/b/\d+/\d+\.html$`),
	"v.youku.com":   regexp.MustCompile(`^/v_show/id_[A-Za-z0-9=_-]+\.html$`),
}

func publicEpisodeLink(raw string) string {
	u, e := url.Parse(strings.TrimSpace(raw))
	if e != nil || !mediaTarget(u) || u.RawPath != "" || len(u.Path) > 180 {
		return ""
	}
	host := strings.ToLower(u.Host)
	re := episodeLinks[host]
	if re == nil || !re.MatchString(u.Path) {
		return ""
	}
	return "https://" + host + u.Path
}
func (c *client) linkComments(ctx context.Context, link string) ([]danmuLine, error) {
	canonical := publicEpisodeLink(link)
	if canonical == "" {
		return nil, errors.New("请粘贴爱奇艺、腾讯视频、优酷或芒果 TV 的公开分集链接")
	}
	data, err := c.publicGet(ctx, "https://danmu.zxz.ee/?type=xml&id="+url.QueryEscape(canonical), 6*mib)
	if err != nil {
		return nil, err
	}
	// Some responses have a server warning before the XML declaration.
	if start := bytes.Index(data, []byte("<?xml")); start > 0 && start < 4096 {
		data = data[start:]
	}
	return parseDanmu(data)
}
