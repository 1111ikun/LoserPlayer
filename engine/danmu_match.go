package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Match centrally so all enabled providers see the same episode information.
// A typed query still works when the media server is temporarily unavailable.
func (c *client) dmItem(ctx context.Context, q command, custom bool) (item, error) {
	if q.Kind == "search" && q.Text != "" {
		sub, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		defer cancel()
		it, _ := cachedAnchor(sub, c, q.ID)
		return commentItem(it), nil
	}
	if q.Kind == "select" {
		if !strings.HasPrefix(q.Source, "cid:") && !strings.HasPrefix(q.Source, "iq:") {
			return item{}, nil
		}
		sub, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
		defer cancel()
		it, _ := pickerAnchor(sub, c, q.ID)
		return commentItem(it), nil
	}
	it, err := pickerAnchor(ctx, c, q.ID)
	if err != nil {
		return item{}, errors.New("暂时无法读取影片信息，请按片名搜索")
	}
	it = commentItem(it)
	if it.Type == "Episode" && custom {
		// Episode IDs and original titles do not identify the show.
		it.ProviderIds, it.OriginalTitle = nil, ""
	}
	if it.Type == "Episode" && shareID(it.SeriesId) && (it.SeriesName == "" || custom) {
		// Premiere year belongs to the show. Use the already open detail
		// snapshot, or a single bounded lookup shared by all sources.
		sub, stop := context.WithTimeout(ctx, 850*time.Millisecond)
		defer stop()
		if show, err := pickerAnchor(sub, c, it.SeriesId); err == nil && show.Type == "Series" {
			if it.SeriesName == "" {
				it.SeriesName = commentTitle(show.Name)
			}
			if it.SeriesName == "" {
				it.SeriesName = commentTitle(show.OriginalTitle)
			}
			if custom {
				it.ProviderIds = show.ProviderIds
				it.OriginalTitle = commentTitle(show.OriginalTitle)
				it.Genres = slices.Concat(it.Genres, show.Genres)
			}
			if show.ProductionYear > 0 && it.ParentIndexNumber == 1 {
				it.ProductionYear = show.ProductionYear
			}
		}
	}
	return it, nil
}

func (c *client) customComments(ctx context.Context, q command, s dmProvider, it item, legacy bool, v *danmuView) error {
	var err error
	switch {
	case q.Kind != "select":
		lookup := newDMLookup(c, s, commentItem(it), v)
		err = lookup.resolve(ctx, q)
	case strings.HasPrefix(q.Source, "a"):
		var hits []dmHit
		hits, err = c.dmDetails(ctx, s, dmWork{AnimeID: json.Number(q.Source[1:])})
		v.Choices = dmChoices(hits)
	default:
		// Never replace a user's explicit choice with a different cut.
		v.Lines, err = c.dmDownload(ctx, s, q.Source, 0)
	}
	for i := range v.Choices {
		if !legacy || q.Kind == "select" || strings.HasPrefix(v.Choices[i].ID, "a") {
			v.Choices[i].ID = "ext:" + s.ID + ":" + v.Choices[i].ID
		}
	}
	return err
}

type dmResult struct {
	index int
	view  danmuView
	err   error
}

func (c *client) parallelComments(ctx context.Context, q command, all []dmProvider, legacy bool, v *danmuView) error {
	want := v.Selected
	switch q.Kind {
	case "select":
		switch {
		case strings.HasPrefix(q.Source, "ext:"):
			var ok bool
			want, q.Source, ok = strings.Cut(q.Source[4:], ":")
			if !ok || len(want) != 32 {
				return errors.New("无效的弹幕来源")
			}
		case strings.HasPrefix(q.Source, "iq:"):
			want = iqSource
		case strings.HasPrefix(q.Source, "ss:") || strings.HasPrefix(q.Source, "md:") || strings.HasPrefix(q.Source, "ep:") || strings.HasPrefix(q.Source, "cid:"):
			want = biliSource
		default:
			if !legacy || len(all) != 1 {
				return errors.New("请选择正确的弹幕库")
			}
			if n, e := strconv.ParseUint(q.Source, 10, 64); e != nil || n == 0 {
				return errors.New("请选择正确的弹幕库")
			}
			want = all[0].ID
		}
	case "search":
		if publicCode(q.Text) != "" {
			want = biliSource
		} else if strings.Contains(q.Text, "://") || strings.ContainsAny(q.Text, "\\\r\n") || strings.HasPrefix(q.Text, "/") {
			return errors.New("请使用片名搜索，公开分集链接请用链接匹配")
		}
	}
	if want != "" {
		at := slices.IndexFunc(all, func(s dmProvider) bool { return s.ID == want })
		if at < 0 {
			return errors.New("来源已停用或移除，请重新搜索")
		}
		all = all[at : at+1]
	}
	if len(all) == 0 {
		return errors.New("未启用在线来源，可在弹幕源设置中开启")
	}
	custom := slices.ContainsFunc(all, func(p dmProvider) bool { return p.Base != "" })
	it, e := c.dmItem(ctx, q, custom)
	if e != nil {
		return e
	}
	if q.Kind == "auto" && len(all) > 1 {
		d := &c.danmu
		d.Lock()
		binding := d.manual
		d.Unlock()
		if binding.source != "" && binding.series == it.SeriesId && binding.season == it.ParentIndexNumber {
			id := biliSource
			if strings.HasPrefix(binding.source, "iq:") {
				id = iqSource
			}
			if n := slices.IndexFunc(all, func(s dmProvider) bool { return s.ID == id }); n > 0 {
				all[0], all[n] = all[n], all[0]
			}
		}
	}
	// A slow service cannot tie up the other workers. Give a higher-priority
	// match a short grace period, then use the first successful fallback.
	timeout := 12 * time.Second
	if custom {
		timeout = dmFetchTimeout
		if q.Kind == "select" || q.Kind == "search" {
			timeout = 18 * time.Second
		}
	}
	sub, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	results := make(chan dmResult, len(all))
	for i, s := range all {
		go func() {
			r := dmResult{index: i}
			r.view.Origin = s.Name
			switch s.ID {
			case biliSource:
				r.err = c.builtInComments(sub, q, it, &r.view)
			case iqSource:
				r.err = c.iqComments(sub, q, it, &r.view)
			default:
				r.err = c.customComments(sub, q, s, it, legacy, &r.view)
			}
			results <- r
		}()
	}
	replies := make([]*dmResult, len(all))
	best := len(all)
	var grace <-chan time.Time
wait:
	for range all {
		select {
		case <-sub.Done():
			break wait
		case <-grace:
			break wait
		case r := <-results:
			replies[r.index] = &r
			if len(r.view.Lines) > 0 && r.index < best {
				best = r.index
				if grace == nil {
					grace = time.After(1100 * time.Millisecond)
				}
			}
			if best < len(all) && !slices.Contains(replies[:best], nil) {
				break wait
			}
		}
	}
	if best < len(all) {
		v.Origin = all[best].Name
		v.Lines = replies[best].view.Lines
		return nil
	}
	var failed int
	var reason string
	for _, r := range replies {
		if r == nil || r.err != nil {
			failed++
			continue
		}
		if reason == "" {
			reason = r.view.Note
		}
	}
	// Interleave services so an API returning hundreds of episodes cannot
	// push every other provider off the menu. The key stays source-specific.
	for n := 0; len(v.Choices) < 200; n++ {
		size := len(v.Choices)
		for i, r := range replies {
			if r == nil || n >= len(r.view.Choices) || len(v.Choices) >= 200 {
				continue
			}
			option := r.view.Choices[n]
			if len(all) > 1 {
				option.Label = all[i].Name + " · " + option.Label
			}
			v.Choices = append(v.Choices, option)
		}
		if len(v.Choices) == size {
			break
		}
	}
	if len(all) == 1 {
		v.Origin = all[0].Name
		if replies[0] == nil {
			return context.DeadlineExceeded
		}
		if replies[0].err != nil {
			return replies[0].err
		}
	}
	switch {
	case len(v.Choices) > 0:
		v.Note = "请选择作品或分集"
		for _, r := range replies {
			if r != nil && len(r.view.Choices) > 0 && r.view.Note != "" {
				v.Note = r.view.Note
				break
			}
		}
	case failed == len(all):
		v.Note = "弹幕源暂时不可用，请稍后再试"
	case reason != "":
		v.Note = reason
	case q.Kind != "select":
		v.Note = "未找到弹幕，可换译名或切换来源"
	}
	if failed > 0 && failed < len(all) {
		v.Note += fmt.Sprintf(" · %d 个来源未响应", failed)
	}
	return nil
}
