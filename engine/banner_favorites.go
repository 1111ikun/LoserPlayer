package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// Scoped to one client (server + user). Invalidate list snapshots on writes,
// but retain confirmed hearts through page resets and carousel replacement.
type heartState struct {
	on               bool
	updated, written time.Time
}

func (p *pageCache) rememberHeart(id string, on, write bool) bool {
	p.Lock()
	defer p.Unlock()
	now := time.Now()
	if p.hearts == nil {
		p.hearts = make(map[string]heartState)
	}
	if _, exists := p.hearts[id]; !exists && len(p.hearts) >= 256 {
		var oldest string
		for k, v := range p.hearts {
			if oldest == "" || v.updated.Before(p.hearts[oldest].updated) {
				oldest = k
			}
		}
		delete(p.hearts, oldest)
	}
	h := p.hearts[id]
	if write {
		h.written = now
	} else if now.Sub(h.written) < 30*time.Second {
		// A query started before the POST/DELETE (or served from an
		// upstream cache) cannot roll back the acknowledged operation.
		return h.on
	}
	h.on, h.updated = on, now
	p.hearts[id] = h
	return on
}

func (p *pageCache) applyFavorite(it *item) {
	p.Lock()
	defer p.Unlock()
	if h, ok := p.hearts[it.Id]; ok && time.Since(h.written) < 30*time.Second {
		it.UserData.IsFavorite = h.on
	}
}

func (p *pageCache) withHearts(page itemPage) *itemPage {
	page.Items = slices.Clone(page.Items)
	p.Lock()
	defer p.Unlock()
	for i := range page.Items {
		r := &page.Items[i]
		r.BannerFavorite = nil
		target := r.Id
		if r.Type == "Episode" || r.Type == "Season" {
			target = r.SeriesId
		}
		if r.Type == "Series" && r.UserData.IsFavorite {
			// A positive result is usable while checking the parent. Grouped
			// MG rows can return false even when the series is a favorite.
			r.BannerFavorite = &r.UserData.IsFavorite
		}
		if h, ok := p.hearts[target]; ok && time.Since(h.updated) < 10*time.Minute {
			if target == r.Id && time.Since(h.written) < 30*time.Second {
				r.UserData.IsFavorite = h.on
			}
			if r.Type == "Series" || target != r.Id || time.Since(h.written) < 30*time.Second {
				r.BannerFavorite = &h.on
			}
		}
	}
	return &page
}

func (c *client) setFavorite(id string, on bool) (bool, error) {
	if !shareID(id) {
		return false, errors.New("收藏编号无效")
	}
	method := "DELETE"
	if on {
		method = "POST"
	}
	var body json.RawMessage
	if err := c.request(c.ctx, c.path()+"/FavoriteItems/"+url.PathEscape(id), nil, &body, method); err != nil {
		return false, err
	}
	// Emby and MG return UserData. A compatible server may return 204.
	var ack struct{ IsFavorite *bool }
	if len(body) > 0 && (json.Unmarshal(body, &ack) != nil || ack.IsFavorite != nil && *ack.IsFavorite != on) {
		return false, errors.New("服务器未确认收藏变更")
	}
	c.pages.rememberHeart(id, on, true)
	c.pages.reset()
	return true, nil
}

type seriesHeart struct {
	Id, Type string
	UserData struct{ IsFavorite *bool }
}

// MG can return a virtual Series with default UserData in grouped Latest.
// Emby can return an Episode or Season. Reconcile all three with the same
// per-user Series query. A missing field is unknown, never a negative vote.
func (c *client) bannerSeries(ids string) (*itemPage, error) {
	list := strings.Split(ids, ",")
	if len(list) > 10 {
		return nil, errors.New("轮播剧集过多")
	}
	need := make(map[string]bool, len(list))
	for _, id := range list {
		if !shareID(id) {
			return nil, errors.New("轮播剧集编号无效")
		}
		need[id] = true
	}
	ctx, cancel := context.WithTimeout(c.ctx, 9*time.Second)
	defer cancel()
	values := make(map[string]bool, len(need))
	accept := func(r seriesHeart) {
		if need[r.Id] && r.Type == "Series" && r.UserData.IsFavorite != nil {
			values[r.Id] = *r.UserData.IsFavorite
			delete(need, r.Id)
		}
	}
	args := url.Values{"UserId": {c.user}, "Fields": {"UserData"}, "EnableUserData": {"true"}}
	if len(need) > 1 {
		params := url.Values{"Ids": {ids}, "Recursive": {"true"}, "IncludeItemTypes": {"Series"}, "Limit": {"10"}, "EnableImages": {"false"}, "EnableTotalRecordCount": {"false"}}
		var page struct{ Items []seriesHeart }
		batch, stop := context.WithTimeout(ctx, 5*time.Second)
		err := c.call(batch, c.path()+"/Items?"+args.Encode()+"&"+params.Encode(), nil, &page)
		stop()
		if err == nil {
			for _, row := range page.Items {
				accept(row)
			}
		} else if err != apiStatus(400) && err != apiStatus(404) && err != apiStatus(405) && err != apiStatus(501) {
			return nil, err
		}
	}
	// Some compatible servers ignore Ids or omit UserData on list rows.
	// Keep usable results even if one virtual parent is slow or missing.
	replies := make(chan seriesHeart, len(need))
	limit := make(chan struct{}, 3)
	var wg sync.WaitGroup
	for id := range need {
		wg.Go(func() {
			limit <- struct{}{}
			defer func() { <-limit }()
			var row seriesHeart
			if c.call(ctx, c.path()+"/Items/"+url.PathEscape(id)+"?"+args.Encode(), nil, &row) == nil && row.Id == id {
				replies <- row
			}
		})
	}
	wg.Wait()
	close(replies)
	for row := range replies {
		accept(row)
	}
	result := &itemPage{}
	for _, id := range list {
		if on, ok := values[id]; ok {
			row := item{Id: id, Type: "Series"}
			row.UserData.IsFavorite = c.pages.rememberHeart(id, on, false)
			result.Items = append(result.Items, row)
			delete(values, id)
		}
	}
	result.TotalRecordCount = len(result.Items)
	if result.TotalRecordCount == 0 {
		return nil, errors.New("暂时无法读取整剧收藏状态")
	}
	return result, nil
}
