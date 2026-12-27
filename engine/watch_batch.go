package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// A confirmation belongs to this account and this exact preview. The UI never
// supplies the IDs to write, and a double tap cannot start a second batch.
type watchBatch struct {
	sync.Mutex
	plan   *watchPlan
	active atomic.Pointer[watchPlan]
}
type watchPlan struct {
	series              string
	job                 int64
	created             time.Time
	label               string
	next                *item
	ordinal, seasonSize int
	scope               commandRange
	selected            []seriesEpisode
	groups              []watchGroup
	done                atomic.Int64
	stop                atomic.Bool
}

// Keep only the confirmed bounds, never the rest of the request.
type commandRange struct {
	kind                                         string
	fromSeason, fromEpisode, toSeason, toEpisode int
}
type watchGroup struct {
	id  string
	ids []string
}
type watchResult struct {
	Job                       int64
	Label, Note               string
	Total, Pending, Completed int
	IDs                       []string `json:",omitempty"`
	Next                      *item    `json:",omitempty"`
	NextIndex, NextCount      int      `json:",omitempty"`
}

func (c *client) batchWatch(q command) (watchResult, error) {
	b := &c.batch
	if q.Kind == "status" || q.Kind == "stop" {
		if p := b.active.Load(); p != nil && p.job == q.Job && p.series == q.ID {
			if q.Kind == "stop" {
				p.stop.Store(true)
			}
			return watchResult{Job: p.job, Completed: int(p.done.Load())}, nil
		}
		return watchResult{}, nil
	}
	if !b.TryLock() {
		return watchResult{}, errors.New("正在处理上次标记，请稍候")
	}
	defer b.Unlock()
	if !shareID(q.ID) {
		return watchResult{}, errors.New("请选择当前服务器的电视剧")
	}
	if q.Save {
		p := b.plan
		if p == nil || p.series != q.ID || p.job != q.Job || time.Since(p.created) > 2*time.Minute {
			return watchResult{}, errors.New("预览已失效，请重新核对集数")
		}
		b.plan = nil
		b.active.Store(p)
		defer b.active.Store(nil)
		return c.applyWatch(p), nil
	}
	b.plan = nil
	ctx, cancel := context.WithTimeout(c.ctx, 30*time.Second)
	defer cancel()
	all, err := c.seriesEpisodes(ctx, q.ID)
	if err != nil {
		return watchResult{}, err
	}
	p, err := planWatch(q, all)
	if err != nil {
		return watchResult{}, err
	}
	v := watchResult{Label: p.label, Total: len(p.selected)}
	for _, g := range p.groups {
		v.Pending += len(g.ids)
	}
	if v.Pending == 0 {
		v.Note = fmt.Sprintf("范围内 %d 集均已看，无需重复标记。", v.Total)
		return v, nil
	}
	v.Note = fmt.Sprintf("选中 %d 集，其中 %d 集已看。将标记剩余 %d 集并清除其续播进度。", v.Total, v.Total-v.Pending, v.Pending)
	p.created = time.Now()
	p.job = seq.Add(1)
	v.Job = p.job
	b.plan = p
	return v, nil
}

func planWatch(q command, all []seriesEpisode) (*watchPlan, error) {
	p := &watchPlan{series: q.ID, scope: commandRange{q.Kind, q.FromSeason, q.FromEpisode, q.ToSeason, q.ToEpisode}}
	whole := q.Kind == "series"
	if whole {
		p.label = "整部剧（含已入库特别篇）"
	} else {
		if q.Kind != "range" || min(q.FromSeason, q.FromEpisode, q.ToSeason, q.ToEpisode) < 1 {
			return nil, errors.New("季和集请填写正整数")
		}
		if q.FromSeason > q.ToSeason || q.FromSeason == q.ToSeason && q.FromEpisode > q.ToEpisode {
			return nil, errors.New("结束集不能早于开始集")
		}
		p.label = fmt.Sprintf("第 %d 季第 %d 集 至 第 %d 季第 %d 集", q.FromSeason, q.FromEpisode, q.ToSeason, q.ToEpisode)
	}
	// A season ID is safe only if *every* item in that season is selected,
	// including unnumbered items, and the ID unambiguously identifies it.
	seasonIDs := map[int]string{}
	owners := map[string]int{}
	split := map[int]bool{}
	slices.SortStableFunc(all, func(a, b seriesEpisode) int {
		if a.Season != b.Season {
			return a.Season - b.Season
		}
		return a.Number - b.Number
	})
	seasonSize := map[int]int{}
	start, end := false, false
	for _, e := range all {
		s := e.Season
		seasonSize[s]++
		if !whole {
			if p.next == nil && !e.Played && e.Number > 0 && (s > q.ToSeason || s == q.ToSeason && e.Number > q.ToEpisode) {
				p.next = &item{Id: e.ID, Type: "Episode", SeriesId: q.ID, SeasonId: e.SeasonID, ParentIndexNumber: s, IndexNumber: e.Number}
				p.ordinal = seasonSize[s] - 1
			}
			if other, ok := owners[e.SeasonID]; ok && other != s {
				split[other] = true
				split[s] = true
			}
			owners[e.SeasonID] = s
			if prev, ok := seasonIDs[s]; ok && prev != e.SeasonID || !shareID(e.SeasonID) || e.SeasonID == q.ID {
				split[s] = true
			}
			seasonIDs[s] = e.SeasonID
			if s < q.FromSeason || s > q.ToSeason || e.Number < 1 || s == q.FromSeason && e.End < q.FromEpisode || s == q.ToSeason && e.Number > q.ToEpisode {
				split[s] = true
				continue
			}
			if s == q.FromSeason && e.Number < q.FromEpisode || s == q.ToSeason && e.End > q.ToEpisode {
				return nil, fmt.Errorf("第 %d 季 %d–%d 集是合并视频，请选完整范围", s, e.Number, e.End)
			}
			start = start || s == q.FromSeason && e.Number == q.FromEpisode
			end = end || s == q.ToSeason && e.End == q.ToEpisode
		}
		if !shareID(e.ID) || e.ID == q.ID {
			return nil, errors.New("服务器返回了无效的分集编号")
		}
		p.selected = append(p.selected, e)
	}
	if p.next != nil {
		p.seasonSize = seasonSize[p.next.ParentIndexNumber]
	}
	if !whole && !(start && end) {
		return nil, errors.New("起止集尚未入库或集号有误，请检查季和集")
	}
	if len(p.selected) == 0 {
		return nil, errors.New("没有已入库的剧集")
	}

	for _, e := range p.selected {
		if e.Played {
			continue
		}
		group := ""
		if whole {
			group = q.ID
		} else if !split[e.Season] {
			group = e.SeasonID
		}
		n := len(p.groups)
		if n == 0 || p.groups[n-1].id != group {
			p.groups = append(p.groups, watchGroup{id: group})
		}
		g := &p.groups[len(p.groups)-1]
		g.ids = append(g.ids, e.ID)
	}
	return p, nil
}

func (c *client) postWatched(ctx context.Context, id string) error {
	return c.request(ctx, c.path()+"/PlayedItems/"+url.PathEscape(id), nil, nil, "POST")
}

func (c *client) applyWatch(p *watchPlan) watchResult {
	ctx, cancel := context.WithTimeout(c.ctx, 5*time.Minute)
	defer cancel()
	v := watchResult{Label: p.label, Total: len(p.selected)}
	// A newly added episode outside the confirmed range must not be swept
	// into a full-season write while the user was reviewing the preview.
	if slices.ContainsFunc(p.groups, func(g watchGroup) bool { return g.id != "" }) {
		all, err := c.seriesEpisodes(ctx, p.series)
		if err != nil {
			v.Note = "无法核对最新分集，未执行标记。请稍后重试。"
			return v
		}
		a := p.scope
		latest, err := planWatch(command{ID: p.series, Kind: a.kind, FromSeason: a.fromSeason, ToSeason: a.toSeason, FromEpisode: a.fromEpisode, ToEpisode: a.toEpisode}, all)
		if err != nil || !slices.EqualFunc(p.selected, latest.selected, func(x, y seriesEpisode) bool {
			return x.ID == y.ID && x.Played == y.Played && x.Season == y.Season && x.Number == y.Number && x.End == y.End && x.SeasonID == y.SeasonID
		}) {
			v.Note = "分集或已看状态已变化，未执行标记。请重新预览。"
			return v
		}
		p.groups = latest.groups
		p.next, p.ordinal, p.seasonSize = latest.next, latest.ordinal, latest.seasonSize
	}
	done := make(map[string]bool)
	var failure error
	var verify []string
	for _, g := range p.groups {
		if p.stop.Load() {
			failure = errors.New("已停止")
			break
		}
		if g.id != "" {
			err := c.postWatched(ctx, g.id)
			switch err {
			case nil:
				verify = append(verify, g.ids...)
				continue
			case apiStatus(400), apiStatus(404), apiStatus(405), apiStatus(501):
				// This server only supports individual episodes.
			default:
				failure = err
			}
		}
		if failure != nil {
			break
		}
		if failure = c.postEpisodes(ctx, p, g.ids, done); failure != nil {
			break
		}
	}
	// Check every completed season in one pass, even if a later group
	// failed. Some servers update only the parent despite returning 200.
	if len(verify) > 0 {
		remaining, err := c.verifyWatched(ctx, p, verify, done)
		if failure == nil {
			failure = err
			if failure == nil && len(remaining) > 0 {
				failure = c.postEpisodes(ctx, p, remaining, done)
			}
		}
	}
	for _, e := range p.selected {
		if !e.Played {
			v.Pending++
		}
		if done[e.ID] {
			v.IDs = append(v.IDs, e.ID)
		}
	}
	v.Completed = len(v.IDs)
	c.recordWatched(p.series, v.IDs)
	if failure == nil {
		v.Note = fmt.Sprintf("已新增标记 %d 集，原有 %d 集已看。", v.Completed, v.Total-v.Pending)
		if p.next != nil {
			v.Next, v.NextIndex, v.NextCount = p.next, p.ordinal, p.seasonSize
			v.Note += fmt.Sprintf("下一集为第 %d 季第 %d 集。", p.next.ParentIndexNumber, p.next.IndexNumber)
		}
	} else {
		v.Note = fmt.Sprintf("已确认 %d 集，余下 %d 集未确认。%s。重新预览可跳过已看集数。", v.Completed, v.Pending-v.Completed, failure)
	}
	return v
}

func (c *client) verifyWatched(ctx context.Context, p *watchPlan, ids []string, done map[string]bool) ([]string, error) {
	all, err := c.seriesEpisodes(ctx, p.series)
	if err != nil {
		return nil, errors.New("服务器已接收，但无法核实分集状态")
	}
	played := make(map[string]bool, len(all))
	for _, e := range all {
		played[e.ID] = e.Played
	}
	var missing []string
	for _, id := range ids {
		if ok, found := played[id]; !found {
			err = errors.New("分集列表已变更，请重新核对")
		} else if ok {
			done[id] = true
			p.done.Add(1)
		} else {
			missing = append(missing, id)
		}
	}
	return missing, err
}

// Limit concurrent writes even on a long season. Stop assigning work on the
// first failure, but account for every successful request already in flight.
func (c *client) postEpisodes(ctx context.Context, p *watchPlan, ids []string, done map[string]bool) error {
	var mu sync.Mutex
	var wg sync.WaitGroup
	var failure error
	for range min(3, len(ids)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				mu.Lock()
				if failure != nil || len(ids) == 0 {
					mu.Unlock()
					return
				}
				if p.stop.Load() {
					failure = errors.New("已停止")
					mu.Unlock()
					return
				}
				id := ids[0]
				ids = ids[1:]
				mu.Unlock()
				err := c.postWatched(ctx, id)
				mu.Lock()
				if err == nil {
					done[id] = true
					p.done.Add(1)
				} else if failure == nil {
					failure = err
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return failure
}

func (c *client) recordWatched(series string, ids []string) {
	c.pages.reset()
	if len(ids) == 0 {
		return
	}
	c.clearPending(ids...)
	marked := make(map[string]bool, len(ids))
	c.pages.Lock()
	for _, id := range ids {
		marked[id] = true
		delete(c.pages.hidden, id)
	}
	c.pages.Unlock()
	followMu.Lock()
	defer followMu.Unlock()
	f, err := readFollowing(c)
	if err != nil {
		return
	}
	t := f.Shows[series]
	if t == nil {
		return
	}
	now := time.Now().UnixMilli()
	for i := range t.Episodes {
		e := &t.Episodes[i]
		if !marked[e.ID] {
			continue
		}
		e.Played, e.New, e.Hidden, e.Position, e.Local = true, false, false, 0, now
		t.Last, t.Watched = e.ID, now
	}
	_ = writeFollowing(c, f)
}
