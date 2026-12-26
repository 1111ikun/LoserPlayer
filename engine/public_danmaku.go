package main

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

type publicEpisode struct {
	CID    int64
	Number int
}
type publicSeason struct {
	ID      string
	Label   string
	Items   []publicEpisode
	Expires time.Time
}

func (c *client) publicChoices(ctx context.Context, it item, query string, manual bool) ([]danmuChoice, bool) {
	movie := it.Type == "Movie"
	name, original, year := it.Name, it.OriginalTitle, it.ProductionYear
	season := it.ParentIndexNumber
	md := int64(0)
	idx := seriesIndex()
	if movie {
		md = idx.Media["movie"+it.ProviderIds["Tmdb"]]
	} else if it.Type == "Episode" {
		name, original, year = it.SeriesName, "", 0
		if shareID(it.SeriesId) {
			if show, e := pickerAnchor(ctx, c, it.SeriesId); e == nil && show.Type == "Series" {
				if name == "" {
					name = show.Name
				}
				original, year = show.OriginalTitle, show.ProductionYear
				if season == 1 {
					md = idx.Media["tv"+show.ProviderIds["Tmdb"]]
				}
			}
		}
	} else {
		return nil, false
	}
	if manual && strings.TrimSpace(query) != "" {
		name, original, year, md = strings.TrimSpace(query), "", 0, 0
	}
	if md > 0 && !manual {
		return []danmuChoice{{"md:" + strconv.FormatInt(md, 10), name}}, true
	}
	key := titleKey(name)
	if key == "" && original == "" {
		return nil, false
	}
	var choices []danmuChoice
	var exact []danmuChoice
	seen := map[string]bool{}
	add := func(id, label string, ok bool) {
		if seen[id] || len(choices) > 79 {
			return
		}
		seen[id] = true
		choice := danmuChoice{id, shortDanmu(label, 70)}
		if ok {
			exact = append(exact, choice)
		}
		choices = append(choices, choice)
	}
	matches := func(t string) bool { return titleMatches(t, name, season) || titleMatches(t, original, season) }
	partial := func(t string) bool { return manual && key != "" && strings.Contains(titleKey(t), key) }
	for _, s := range idx.Shows {
		if s.Movie != movie || len(s.Title) == 0 {
			continue
		}
		same := slices.ContainsFunc(s.Title, matches)
		if !same && !slices.ContainsFunc(s.Title, partial) {
			continue
		}
		label := s.Title[0]
		if s.Year > 0 {
			label += fmt.Sprintf(" · %d", s.Year)
		}
		add("md:"+strconv.FormatInt(s.ID, 10), label, same && (year == 0 || s.Year == year || season > 1))
	}
	// For ongoing series, the public program guide also covers domestic titles
	// missing from bangumi-data. Download the guide without sending a search term.
	if !movie && (len(exact) == 0 || manual) {
		for _, w := range c.weekly(ctx, false) {
			if w.SeasonID == 0 {
				continue
			}
			same := matches(w.Title)
			if same || partial(w.Title) {
				add("ss:"+strconv.FormatInt(w.SeasonID, 10), w.Title, same)
			}
		}
	}
	if len(exact) == 1 && !manual {
		return exact, true
	}
	return choices, false
}

func (c *client) publicSeason(ctx context.Context, key string) (publicSeason, error) {
	d := &c.danmu
	d.Lock()
	cached := d.season
	d.Unlock()
	if key == cached.ID && time.Now().Before(cached.Expires) {
		return cached, nil
	}
	prefix, raw, _ := strings.Cut(key, ":")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || (prefix != "md" && prefix != "ss") {
		return publicSeason{}, errPublicData
	}
	ss := id
	if prefix == "md" {
		b, err := c.publicGet(ctx, fmt.Sprintf(biliAPI+"/pgc/review/user?media_id=%d", id), mib)
		var review struct {
			Code   int
			Result struct {
				Media struct {
					ID     int64 `json:"media_id"`
					Season int64 `json:"season_id"`
				}
			}
		}
		if err != nil || json.Unmarshal(b, &review) != nil || review.Code != 0 || review.Result.Media.ID != id || review.Result.Media.Season <= 0 {
			return publicSeason{}, errPublicData
		}
		ss = review.Result.Media.Season
	}
	b, err := c.publicGet(ctx, fmt.Sprintf(biliAPI+"/pgc/view/web/season?season_id=%d", ss), 6*mib)
	var page struct {
		Code   int
		Result struct {
			ID       int64 `json:"season_id"`
			Media    int64 `json:"media_id"`
			Title    string
			Type     int
			Episodes []struct {
				Title   string
				CID     int64
				Section int `json:"section_type"`
				Rights  struct {
					Allow *int `json:"allow_dm"`
					Area  int  `json:"area_limit"`
				}
			}
		}
	}
	if err != nil || json.Unmarshal(b, &page) != nil || page.Code != 0 || page.Result.ID != ss ||
		prefix == "md" && page.Result.Media != id {
		return publicSeason{}, errPublicData
	}
	result := publicSeason{ID: key, Label: shortDanmu(page.Result.Title, 36), Expires: time.Now().Add(time.Hour)}
	for _, ep := range page.Result.Episodes {
		if ep.CID <= 0 || ep.Section != 0 || ep.Rights.Area != 0 || (ep.Rights.Allow != nil && *ep.Rights.Allow == 0) {
			continue
		}
		n := regularNumber(ep.Title)
		if page.Result.Type == 2 && len(page.Result.Episodes) == 1 {
			n = 1
		}
		if n > 0 {
			result.Items = append(result.Items, publicEpisode{ep.CID, n})
		}
	}
	if len(result.Items) == 0 {
		return publicSeason{}, errors.New("当前剧集没有可用的公开弹幕")
	}
	d.Lock()
	if ctx.Err() == nil {
		d.season = result
	}
	d.Unlock()
	return result, nil
}

func publicXML(b []byte) ([]danmuLine, error) {
	// The XML service can send raw DEFLATE even without Accept-Encoding.
	// Bound both the compressed and uncompressed representations.
	if !bytes.HasPrefix(bytes.TrimSpace(bytes.TrimPrefix(b, []byte{0xef, 0xbb, 0xbf})), []byte("<")) {
		if len(b) == 0 {
			return nil, nil
		}
		reader, err := zlib.NewReader(bytes.NewReader(b))
		if err != nil {
			reader = flate.NewReader(bytes.NewReader(b))
		}
		defer reader.Close()
		b, err = readLimited(reader, 6*mib)
		if err != nil {
			return nil, errDanmuData
		}
	}
	return parseDanmu(b)
}

func (c *client) builtInComments(ctx context.Context, q command, v *danmuView) error {
	key := q.Source
	var it item
	if q.Kind != "select" {
		var err error
		it, err = pickerAnchor(ctx, c, q.ID)
		if err != nil {
			return errors.New("暂时无法读取影片信息")
		}
		options, matched := c.publicChoices(ctx, it, q.Text, q.Kind == "search")
		if !matched {
			v.Choices = options
			if len(options) == 0 {
				v.Note = "未找到对应的公开弹幕，可以换片名搜索或导入文件"
			} else {
				v.Note = "选择对应的作品，再核对集数"
			}
			return nil
		}
		key = options[0].ID
	}
	var cid int64
	if strings.HasPrefix(key, "cid:") {
		id, err := strconv.ParseInt(strings.TrimPrefix(key, "cid:"), 10, 64)
		d := &c.danmu
		d.Lock()
		season := d.season
		d.Unlock()
		if err != nil || id <= 0 || !slices.ContainsFunc(season.Items, func(ep publicEpisode) bool { return ep.CID == id }) {
			return errors.New("匹配结果已过期，请重新匹配")
		}
		cid = id
	} else {
		show, err := c.publicSeason(ctx, key)
		if err != nil {
			return err
		}
		want := it.IndexNumber
		if it.Type == "Movie" && len(show.Items) == 1 {
			want = 1
		}
		matches := 0
		for _, ep := range show.Items {
			if ep.Number == want {
				cid = ep.CID
				matches++
			}
		}
		if q.Kind == "select" || matches != 1 || (it.Type == "Episode" && it.ParentIndexNumber < 1) {
			v.Note = "请选择对应集数"
			for _, ep := range show.Items {
				v.Choices = append(v.Choices, danmuChoice{fmt.Sprintf("cid:%d", ep.CID), fmt.Sprintf("第 %d 集 · %s", ep.Number, show.Label)})
			}
			return nil
		}
	}
	b, err := c.publicGet(ctx, fmt.Sprintf("https://comment.bilibili.com/%d.xml", cid), 6*mib)
	if err != nil {
		return err
	}
	v.Lines, err = publicXML(b)
	return err
}
