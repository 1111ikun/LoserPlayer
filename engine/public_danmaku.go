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
	CID      int64
	Number   int
	Duration int64
	Title    string
}
type publicSeason struct {
	ID      string
	Label   string
	Items   []publicEpisode
	Expires time.Time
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
	if err != nil || id <= 0 || (prefix != "md" && prefix != "ss" && prefix != "ep") {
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
	q := fmt.Sprintf("season_id=%d", ss)
	if prefix == "ep" {
		q = fmt.Sprintf("ep_id=%d", id)
	}
	b, err := c.publicGet(ctx, biliAPI+"/pgc/view/web/season?"+q, 6*mib)
	var page struct {
		Code   int
		Result struct {
			ID       int64 `json:"season_id"`
			Media    int64 `json:"media_id"`
			Title    string
			Type     int
			Episodes []struct {
				ID       int64
				Duration int64
				Title    string
				CID      int64
				Section  int `json:"section_type"`
				Rights   struct {
					Allow *int `json:"allow_dm"`
					Area  int  `json:"area_limit"`
				}
			}
		}
	}
	if err != nil || json.Unmarshal(b, &page) != nil || page.Code != 0 || page.Result.ID <= 0 ||
		prefix != "ep" && page.Result.ID != ss ||
		prefix == "md" && page.Result.Media != id {
		return publicSeason{}, errPublicData
	}
	result := publicSeason{ID: key, Label: shortDanmu(page.Result.Title, 36), Expires: time.Now().Add(time.Hour)}
	for _, ep := range page.Result.Episodes {
		if ep.CID <= 0 || ep.Section != 0 || ep.Rights.Area != 0 || (ep.Rights.Allow != nil && *ep.Rights.Allow == 0) || prefix == "ep" && ep.ID != id {
			continue
		}
		n := regularNumber(ep.Title)
		if page.Result.Type == 2 && len(page.Result.Episodes) == 1 {
			n = 1
		}
		// Split editions and dated variety episodes need an explicit choice.
		// Never turn their position in the list into an episode number.
		if n > 0 || prefix == "ep" || (page.Result.Type == 7 && ep.Title != "") {
			result.Items = append(result.Items, publicEpisode{CID: ep.CID, Number: n, Duration: ep.Duration, Title: shortDanmu(ep.Title, 24)})
		}
	}
	if len(result.Items) == 0 {
		return publicSeason{}, errors.New("已找到作品，来源未提供可用的正片弹幕")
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

func (c *client) builtInComments(ctx context.Context, q command, it item, v *danmuView) error {
	key := q.Source
	d := &c.danmu
	if q.Kind != "select" {
		key = ""
		if q.Kind == "auto" {
			d.Lock()
			saved := d.manual
			d.Unlock()
			if saved.series == it.SeriesId && saved.season == it.ParentIndexNumber && !strings.HasPrefix(saved.source, "iq:") {
				key = saved.source
			}
		}
		if key == "" {
			options, matched := c.publicChoices(ctx, it, q.Text, q.Kind == "search")
			if !matched {
				v.Choices = options
				switch {
				case len(options) > 0:
					v.Note = "选择对应的作品，再核对集数"
				case q.Text == "" && it.Type == "Episode" && it.SeriesName == "" && !shareID(it.SeriesId):
					v.Note = "媒体库缺少剧名，请按剧名搜索"
				default:
					c.week.Lock()
					failed := c.week.platformFailed
					c.week.Unlock()
					if failed && !strings.EqualFold(it.Type, "Movie") {
						v.Note = "本机未匹配，公开播出表暂时不可用"
					} else {
						v.Note = "内置目录未匹配，可换译名或导入弹幕"
					}
				}
				return nil
			}
			key = options[0].ID
		}
	}
	var cid int64
	var binding publicBinding
	if strings.HasPrefix(key, "cid:") {
		id, err := strconv.ParseInt(strings.TrimPrefix(key, "cid:"), 10, 64)
		d.Lock()
		season := d.season
		d.Unlock()
		n := slices.IndexFunc(season.Items, func(ep publicEpisode) bool { return ep.CID == id })
		if err != nil || id <= 0 || n < 0 || !time.Now().Before(season.Expires) {
			return errors.New("匹配结果已过期，请重新匹配")
		}
		if shareID(it.SeriesId) && it.ParentIndexNumber > 0 && it.IndexNumber > 0 && season.Items[n].Number == it.IndexNumber && !strings.HasPrefix(season.ID, "ep:") {
			binding = publicBinding{it.SeriesId, season.ID, it.ParentIndexNumber}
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
		durationMismatch := false
		for _, ep := range show.Items {
			if want > 0 && ep.Number == want {
				cid = ep.CID
				matches++
				// A full-length film and a short edit can share a name and
				// number. Never silently align two very different timelines.
				if differentCut(it.RunTimeTicks, ep.Duration) {
					durationMismatch = true
				}
			}
		}
		if q.Kind == "select" || matches != 1 || durationMismatch || (it.Type == "Episode" && it.ParentIndexNumber < 1) {
			switch {
			case q.Kind == "select":
				v.Note = "请选择对应集数"
			case durationMismatch:
				v.Note = "片长差异较大，请核对版本和集数"
			default:
				v.Note = "已找到作品，集号未能唯一对应，请选集"
			}
			for _, ep := range show.Items {
				label := ep.Title
				if ep.Number > 0 {
					label = fmt.Sprintf("第 %d 集", ep.Number)
				}
				if ep.Duration > 0 {
					seconds := ep.Duration / 1000
					label += fmt.Sprintf(" · %02d:%02d", seconds/60, seconds%60)
				}
				v.Choices = append(v.Choices, danmuChoice{fmt.Sprintf("cid:%d", ep.CID), label + " · " + show.Label})
			}
			return nil
		}
	}
	b, err := c.publicGet(ctx, fmt.Sprintf("https://comment.bilibili.com/%d.xml", cid), 6*mib)
	if err != nil {
		return err
	}
	v.Lines, err = publicXML(b)
	if err == nil && len(v.Lines) > 0 && q.Kind == "select" {
		d.Lock()
		if ctx.Err() == nil {
			d.manual = binding
		}
		d.Unlock()
	}
	return err
}
