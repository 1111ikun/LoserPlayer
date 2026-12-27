package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Keep the account's tracking list separate from favorites and playback
// history. No stream URL, device token or per-episode plot is written here.
type episodeState struct {
	ID                            string
	Season, Number                int
	Length, Position, Local       int64 `json:",omitempty"`
	Played, Hidden, New, Notified bool  `json:",omitempty"`
}
type followed struct {
	Show                             item
	Episodes                         []episodeState
	Last                             string
	Added, Updated, Watched, Checked int64
	Muted, Pinned, Read              bool
	PinnedAt, MutedAt, ReadAt        int64 `json:",omitempty"`
}
type followFile struct {
	Shows                       map[string]*followed
	Removed                     map[string]int64 `json:",omitempty"`
	ShowSpoilers, Quiet, System bool
	Sort                        int
	Checked                     int64
}
type followCard struct {
	Show, Next                                                                     item
	Watched, Total, New, From, To, FirstSeason, Season, SeasonWatched, SeasonTotal int
	Read, Muted, Pinned, Caught, Ended                                             bool
	LastWatch, Added, Updated                                                      int64
	Strip                                                                          []episodeState
}
type followView struct {
	Alert                       followAlert
	Items                       []followCard
	Unread, Sort                int
	ShowSpoilers, Quiet, System bool
	Warning                     string `json:",omitempty"`
}

const visitInterval = 15 * time.Minute
const alertInterval = 2 * time.Hour

var followMu sync.Mutex
var followSlots = make(chan struct{}, 2)

func followPath(c *client) string {
	return filepath.Join(filepath.Dir(displayPath(c)), "following-"+ownerID(c)+".json")
}
func dropFollowing(c *client) {
	if a := current.Load(); a != nil && ownerID(a) == ownerID(c) {
		a.stopSharing()
	}
	followMu.Lock()
	defer followMu.Unlock()
	_ = os.Remove(followPath(c))
	_ = os.Remove(sharePath(c))
}
func readFollowing(c *client) (followFile, error) {
	f := followFile{Shows: map[string]*followed{}}
	b, e := os.ReadFile(followPath(c))
	if os.IsNotExist(e) {
		return f, nil
	}
	if e != nil || json.Unmarshal(b, &f) != nil || f.Shows == nil {
		return f, errors.New("无法读取追剧记录，请检查配置目录")
	}
	return f, nil
}
func writeFollowing(c *client, f followFile) error {
	b, e := json.Marshal(f)
	if e != nil {
		return e
	}
	path := followPath(c)
	if os.MkdirAll(filepath.Dir(path), 0700) != nil || atomicSave(path, b) != nil {
		return errors.New("追剧记录保存失败")
	}
	if s := c.sharing.Load(); s != nil {
		s.wake()
	}
	return nil
}
func (t *followed) pick() followCard {
	card := followCard{Show: t.Show, Total: len(t.Episodes), LastWatch: t.Watched, Added: t.Added, Updated: t.Updated, Read: t.Read, Pinned: t.Pinned, Muted: t.Muted, Ended: strings.EqualFold(t.Show.Status, "Ended")}
	if card.Total == 0 {
		return card
	}
	last := -1
	partial := -1
	for n, e := range t.Episodes {
		if e.ID == t.Last {
			last = n
		}
		if e.Played {
			card.Watched++
		} else {
			if e.Position > 0 && (partial < 0 || e.ID == t.Last) {
				partial = n
			}
			if e.New {
				card.New++
				if card.From == 0 {
					card.From = e.Number
					card.FirstSeason = e.Season
				}
				card.To = e.Number
			}
		}
	}
	next := partial
	card.Caught = card.Watched == card.Total
	if next < 0 {
		for k := 0; k < card.Total; k++ {
			n := (last + 1 + k) % card.Total
			if !t.Episodes[n].Played {
				next = n
				break
			}
		}
	}
	if next < 0 {
		next = card.Total - 1
	}
	e := t.Episodes[next]
	card.Season = e.Season
	card.Next = item{Type: "Episode", Id: e.ID, SeriesId: t.Show.Id, SeriesName: t.Show.Name, Name: fmt.Sprintf("第 %d 集", e.Number), IndexNumber: e.Number, ParentIndexNumber: e.Season, RunTimeTicks: e.Length, ParentBackdropItemId: t.Show.Id, ParentBackdropImageTags: t.Show.BackdropImageTags, SeriesPrimaryImageTag: t.Show.ImageTags["Primary"]}
	card.Next.UserData.PlaybackPositionTicks = e.Position
	card.Next.UserData.Played = e.Played
	card.Next.UserData.HideFromResume = e.Hidden
	var same []episodeState
	pos := 0
	for _, r := range t.Episodes {
		if r.Season == e.Season {
			if r.Played {
				card.SeasonWatched++
			}
			if r.ID == e.ID {
				pos = len(same)
			}
			same = append(same, r)
		}
	}
	card.SeasonTotal = len(same)
	start := max(0, min(pos-4, len(same)-9))
	card.Strip = same[start:min(start+9, len(same))]
	return card
}
func (c *client) followList(f followFile) followView {
	v := followView{ShowSpoilers: f.ShowSpoilers, Sort: f.Sort, Quiet: f.Quiet, System: f.System, Alert: f.alert()}
	for _, show := range f.Shows {
		t := show.pick()
		if t.New > 0 && !t.Muted && !t.Read && !v.Quiet {
			v.Unread++
		}
		t.Show = c.present(t.Show)
		t.Next = c.present(t.Next)
		for n := range t.Strip {
			t.Strip[n].ID = c.scopedID(t.Strip[n].ID)
		}
		v.Items = append(v.Items, t)
	}
	slices.SortStableFunc(v.Items, func(a, b followCard) int {
		if a.Pinned != b.Pinned {
			if a.Pinned {
				return -1
			}
			return 1
		}
		x, y := max(a.LastWatch, a.Added), max(b.LastWatch, b.Added)
		switch v.Sort {
		case 1:
			x, y = a.Updated, b.Updated
		case 2:
			x, y = a.Added, b.Added
		case 3:
			x, y = 0, 0
		}
		if x != y {
			if x > y {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Show.Name, b.Show.Name)
	})
	return v
}

type seriesEpisode struct {
	episodeState
	SeasonID string
	End      int
}

func (c *client) seriesEpisodes(ctx context.Context, id string) ([]seriesEpisode, error) {
	var episodes []seriesEpisode
	seen := map[string]bool{}
	for at := 0; at < 20000; {
		q := url.Values{"UserId": {c.user}, "Fields": {"UserData,SeriesId,SeasonId,RunTimeTicks,IndexNumber,IndexNumberEnd,ParentIndexNumber"}, "EnableImages": {"false"}, "EnableTotalRecordCount": {"true"}, "IsMissing": {"false"}, "StartIndex": {strconv.Itoa(at)}, "Limit": {"200"}}
		var p itemPage
		if err := c.call(ctx, "/Shows/"+url.PathEscape(id)+"/Episodes?"+q.Encode(), nil, &p); err != nil {
			return nil, err
		}
		before := len(seen)
		for _, i := range p.Items {
			if i.Id == "" || seen[i.Id] {
				continue
			}
			seen[i.Id] = true
			if i.SeriesId != "" && i.SeriesId != id || i.IsMissing || i.IsVirtualItem || i.LocationType == "Virtual" || i.Type != "" && i.Type != "Episode" {
				continue
			}
			episodes = append(episodes, seriesEpisode{SeasonID: i.SeasonId, End: max(i.IndexNumber, i.IndexNumberEnd), episodeState: episodeState{ID: i.Id, Season: i.ParentIndexNumber, Number: i.IndexNumber, Length: i.RunTimeTicks, Position: max(0, i.UserData.PlaybackPositionTicks), Played: i.UserData.Played, Hidden: i.UserData.HideFromResume}})
		}
		at += len(p.Items)
		if p.TotalRecordCount > 0 && at >= p.TotalRecordCount || p.TotalRecordCount <= 0 && len(p.Items) < 200 {
			return episodes, nil
		}
		if before == len(seen) {
			return nil, errors.New("服务器未返回下一页剧集")
		}
	}
	return nil, errors.New("剧集列表过长，未能读取全部分集")
}
func (c *client) readEpisodes(ctx context.Context, id string) ([]episodeState, error) {
	all, err := c.seriesEpisodes(ctx, id)
	if err != nil {
		return nil, err
	}
	episodes := make([]episodeState, 0, len(all))
	for _, e := range all {
		if e.Season > 0 && e.Number > 0 {
			episodes = append(episodes, e.episodeState)
		}
	}
	if len(episodes) == 0 {
		return nil, errors.New("没有可追看的正片集数")
	}
	slices.SortStableFunc(episodes, func(a, b episodeState) int {
		if a.Season == b.Season {
			return a.Number - b.Number
		}
		return a.Season - b.Season
	})
	// Multiple encodes of one episode count only once.
	kept := episodes[:0]
	for _, e := range episodes {
		if n := len(kept); n > 0 && e.Season == kept[n-1].Season && e.Number == kept[n-1].Number {
			if !kept[n-1].Played && (e.Played || e.Position > kept[n-1].Position) {
				kept[n-1] = e
			}
		} else {
			kept = append(kept, e)
		}
	}
	return kept, nil
}
func (t *followed) merge(rows []episodeState, now int64) {
	old := make(map[[2]int]episodeState, len(t.Episodes))
	for _, e := range t.Episodes {
		old[[2]int{e.Season, e.Number}] = e
	}
	for j, r := range rows {
		if before, ok := old[[2]int{r.Season, r.Number}]; ok {
			if t.Last == before.ID {
				t.Last = r.ID
			}
			if before.Local > now-120000 {
				rows[j].Position = before.Position
				rows[j].Played = before.Played
				rows[j].Hidden = before.Hidden
				rows[j].Local = before.Local
			}
			rows[j].Notified = before.Notified
			rows[j].New = before.New && !rows[j].Played
		} else if len(old) > 0 && !r.Played {
			rows[j].New = true
			t.Read = false
			t.ReadAt = now
			t.Updated = now
		}
	}
	t.Episodes = rows
	t.Checked = now
}
func (c *client) fetchSeries(id string, initial bool) error {
	select {
	case <-c.ctx.Done():
		return c.ctx.Err()
	case followSlots <- struct{}{}:
		defer func() { <-followSlots }()
	}
	ctx, stop := context.WithTimeout(c.ctx, 15*time.Second)
	defer stop()
	series, e := readLibraryItem(ctx, c, id)
	if e != nil {
		return e
	}
	if series.Type != "Series" {
		return errors.New("请选择电视剧")
	}
	series.MediaSources = nil
	series.MediaStreams = nil
	series.People = nil
	series.Chapters = nil
	series.Overview = ""
	rows, e := c.readEpisodes(ctx, id)
	if e != nil {
		return e
	}
	followMu.Lock()
	defer followMu.Unlock()
	if c.ctx.Err() != nil {
		return c.ctx.Err()
	}
	f, e := readFollowing(c)
	if e != nil {
		return e
	}
	now := time.Now().UnixMilli()
	t := f.Shows[id]
	if t == nil {
		if !initial {
			return nil
		}
		now = max(now, f.Removed[id]+1)
		t = &followed{Added: now, Read: true}
		f.Shows[id] = t
	}
	t.Show = series
	t.merge(rows, now)
	c.lists.reset()
	return writeFollowing(c, f)
}

// Triggered by foreground visits or an opt-in scheduled check. A single latest page identifies
// candidates; an explicit refresh reconciles all followed series, even older imports.
func (c *client) refreshFollowing(f followFile, force bool) string {
	now := time.Now().UnixMilli()
	if len(f.Shows) == 0 {
		return ""
	}
	ids := map[string]bool{}
	if force {
		for id := range f.Shows {
			ids[id] = true
		}
	} else {
		ctx, stop := context.WithTimeout(c.ctx, 6*time.Second)
		defer stop()
		var raw json.RawMessage
		if c.call(ctx, c.path()+"/Items/Latest?IncludeItemTypes=Episode&GroupItems=false&Fields=SeriesId,UserData&EnableImages=false&Limit=64", nil, &raw) != nil {
			return "检查更新失败，已保留上次进度"
		}
		var p itemPage
		if json.Unmarshal(raw, &p) != nil && json.Unmarshal(raw, &p.Items) != nil {
			return "无法读取最新剧集"
		}
		for _, i := range p.Items {
			id := i.SeriesId
			if i.Type == "Series" {
				id = i.Id
			}
			if t := f.Shows[id]; t != nil && (i.Type == "Series" && now-t.Checked > visitInterval.Milliseconds() || i.Type == "Episode" && !slices.ContainsFunc(t.Episodes, func(e episodeState) bool { return e.ID == i.Id })) {
				ids[id] = true
			}
		}
		// Reconcile at most one stale entry as a fallback for servers with a
		// grouped or truncated latest page. Never scan the library in the background.
		var oldest string
		for id, t := range f.Shows {
			if now-t.Checked > visitInterval.Milliseconds() && (oldest == "" || t.Checked < f.Shows[oldest].Checked) {
				oldest = id
			}
		}
		if oldest != "" {
			ids[oldest] = true
		}
	}
	var failed int
	for id := range ids {
		if c.ctx.Err() != nil {
			break
		}
		if c.fetchSeries(id, false) != nil {
			failed++
		}
	}
	if failed > 0 {
		return fmt.Sprintf("%d 部剧集更新失败，已保留原进度", failed)
	}
	return ""
}
func (c *client) updateFollowing(id, op string, pos int64) {
	if id == "" || c.user == "" {
		return
	}
	followMu.Lock()
	defer followMu.Unlock()
	f, e := readFollowing(c)
	if e != nil {
		return
	}
	for _, t := range f.Shows {
		for n := range t.Episodes {
			r := &t.Episodes[n]
			if r.ID != id {
				continue
			}
			r.Local = time.Now().UnixMilli()
			switch op {
			case "hide-resume":
				r.Hidden = true
			case "show-resume":
				r.Hidden = false
			case "mark-unplayed":
				r.Played = false
				r.Position = 0
			default:
				r.Hidden = false
				t.Last = id
				t.Watched = r.Local
				r.Position = pos
				r.Played = op == "mark-played"
				if r.Played {
					r.New = false
					r.Position = 0
				}
			}
			_ = writeFollowing(c, f)
			return
		}
	}
}
func (c *client) markThrough(q command) error {
	if q.ID == "" || q.Series == "" || !q.Save {
		return errors.New("请确认要标记的范围")
	}
	ctx, stop := context.WithTimeout(c.ctx, 45*time.Second)
	defer stop()
	rows, e := c.readEpisodes(ctx, q.Series)
	if e != nil {
		return e
	}
	at := slices.IndexFunc(rows, func(t episodeState) bool { return t.ID == q.ID })
	if at < 0 {
		return errors.New("该集已不可用")
	}
	var ids []string
	for _, r := range rows[:at+1] {
		if r.Season != rows[at].Season || r.Played {
			continue
		}
		if c.postWatched(ctx, r.ID) != nil {
			c.recordWatched(q.Series, ids)
			return fmt.Errorf("已标记 %d 集，后续标记失败，请刷新后重试", len(ids))
		}
		ids = append(ids, r.ID)
	}
	c.recordWatched(q.Series, ids)
	return nil
}
func (c *client) follow(q command) (any, error) {
	if q.Kind == "add" {
		if err := c.fetchSeries(q.ID, true); err != nil {
			return nil, err
		}
		q.Kind = "list"
	}
	if q.Kind == "through" {
		if e := c.markThrough(q); e != nil {
			return nil, e
		}
		q.Kind = "list"
	}
	var notice string
	if q.Kind == "refresh" || q.Kind == "scheduled" {
		interval := visitInterval
		scheduled := q.Kind == "scheduled"
		if scheduled {
			interval = alertInterval
		}
		followMu.Lock()
		f, e := readFollowing(c)
		elapsed := time.Since(time.UnixMilli(f.Checked))
		due := len(f.Shows) > 0 && (q.Refresh || elapsed < 0 || elapsed >= interval) && (!scheduled || f.enabled())
		if e == nil && due {
			next := f
			next.Checked = time.Now().UnixMilli()
			e = writeFollowing(c, next)
		}
		followMu.Unlock()
		if e != nil {
			return nil, e
		}
		if due {
			if scheduled {
				for id, s := range f.Shows {
					if s.Muted {
						delete(f.Shows, id)
					}
				}
			}
			notice = c.refreshFollowing(f, q.Refresh)
		}
		q.Kind = "list"
	}
	followMu.Lock()
	defer followMu.Unlock()
	f, e := readFollowing(c)
	if e != nil {
		return nil, e
	}
	t := f.Shows[q.ID]
	switch q.Kind {
	case "list", "":
	case "sort":
		f.Sort = max(0, min(3, q.Offset))
	case "shield":
		f.ShowSpoilers = !f.ShowSpoilers
	case "system":
		f.System = q.Save
		f.markNotified("")
	case "ack":
		if q.Text == "" || f.alert().Token != q.Text {
			return true, nil
		}
		f.markNotified("")
		return true, writeFollowing(c, f)
	case "quiet":
		f.markNotified("")
		f.Quiet = !f.Quiet
	case "read-all":
		f.markNotified("")
		for _, s := range f.Shows {
			s.Read = true
			s.ReadAt = max(time.Now().UnixMilli(), s.ReadAt+1)
		}
	case "remove":
		if t != nil {
			if f.Removed == nil {
				f.Removed = map[string]int64{}
			}
			f.Removed[q.ID] = max(time.Now().UnixMilli(), t.Added+1)
			delete(f.Shows, q.ID)
		}
	case "pin", "mute", "read":
		if t == nil {
			return nil, errors.New("该剧没有加入追剧")
		}
		if q.Kind == "pin" {
			t.Pinned = !t.Pinned
			t.PinnedAt = max(time.Now().UnixMilli(), t.PinnedAt+1)
		} else if q.Kind == "mute" {
			f.markNotified(q.ID)
			t.Muted = !t.Muted
			t.MutedAt = max(time.Now().UnixMilli(), t.MutedAt+1)
		} else {
			f.markNotified(q.ID)
			t.Read = true
			t.ReadAt = max(time.Now().UnixMilli(), t.ReadAt+1)
		}
	default:
		return nil, errors.New("未知追剧操作")
	}
	if q.Kind != "list" && q.Kind != "" {
		if e := writeFollowing(c, f); e != nil {
			return nil, e
		}
	}
	result := c.followList(f)
	result.Warning = notice
	return result, nil
}
