package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type libraryOption struct {
	ID, Source, Name, Label, Quality, Codec, Range, Audio, Sub, Resolution, Container string
	Rate, Size, Position                                                              int64
	Mandarin, Chinese, Current, Original                                              bool
	MirrorID                                                                          string `json:",omitempty"`
}

func languageSummary(rows []track, kind string) (string, bool) {
	var tags []string
	chinese := false
	for _, t := range rows {
		if !strings.EqualFold(t.Type, kind) {
			continue
		}
		tag := language(t.Language)
		desc := strings.ToLower(t.DisplayTitle + " " + t.Title)
		switch {
		case strings.Contains(desc, "粤语") || tag == "yue":
			tag = "粤"
			chinese = chinese || kind == "subtitle"
		case strings.Contains(desc, "繁中") || strings.Contains(desc, "繁体") || tag == "cht":
			tag = "繁中"
			chinese = true
		case strings.Contains(desc, "简中") || strings.Contains(desc, "简体") || tag == "chs":
			tag = "简中"
			chinese = true
		case tag == "chi" || strings.HasPrefix(tag, "zh-") || strings.Contains(desc, "国语") || strings.Contains(desc, "中文") || strings.Contains(desc, "普通话"):
			tag = "中"
			if kind == "audio" {
				tag = "国"
			}
			chinese = true
		case tag == "eng":
			tag = "英"
		case tag == "jpn":
			tag = "日"
		case tag == "ko":
			tag = "韩"
		case tag == "" || tag == "und":
			tag = strings.ToUpper(t.Codec)
		}
		if tag != "" && !slices.Contains(tags, tag) && len(tags) < 5 {
			tags = append(tags, tag)
		}
	}
	if len(tags) == 0 {
		return "未提供", false
	}
	return strings.Join(tags, " / "), chinese
}
func variant(i item, s source, name string) libraryOption {
	v := versionOf(s)
	q := "未提供"
	switch v.Quality {
	case 2160:
		q = "4K"
	case 4320:
		q = "8K"
	case 0:
	default:
		q = strconv.Itoa(v.Quality) + "p"
	}
	tr := s.MediaStreams
	if len(i.MediaSources) == 1 {
		tr = mergeTracks(tr, i.MediaStreams)
	}
	opt := libraryOption{ID: i.Id, Source: s.Id, Name: name, Label: s.Name, Rate: max(0, s.Bitrate), Size: s.Size, Quality: q, Codec: strings.ToUpper(v.Codec), Range: strings.ToUpper(v.Range), Container: strings.ToUpper(s.Container), Position: i.UserData.PlaybackPositionTicks}
	opt.Audio, opt.Mandarin = languageSummary(tr, "audio")
	opt.Sub, opt.Chinese = languageSummary(tr, "subtitle")
	if hasDolbyVision(tr) {
		opt.Range = "杜比视界"
	}
	for _, t := range tr {
		if strings.EqualFold(t.Type, "video") && t.Width > 0 && t.Height > 0 {
			opt.Resolution = fmt.Sprintf("%d × %d", t.Width, t.Height)
			break
		}
	}
	return opt
}

type exploreGroup struct {
	Name, Profile, Notice string
	Items                 []item          `json:"-"`
	Variants              []libraryOption `json:"-"`
	More, Failed          bool
	count                 int
}
type exploreView struct {
	Job      int64
	Pending  int
	More     bool
	Items    []item
	Variants []libraryOption
	Groups   []exploreGroup
}
type exploreJob struct {
	sync.Mutex
	ctx          context.Context
	cancel       context.CancelFunc
	signal       chan struct{}
	token        int64
	groups       []exploreGroup
	accounts     []accountRecord
	base         *client
	anchor, work item
	request      command
	pending      int
}

func (j *exploreJob) notify() {
	select {
	case j.signal <- struct{}{}:
	default:
	}
}
func (j *exploreJob) snapshot() exploreView {
	j.Lock()
	defer j.Unlock()
	v := exploreView{Job: j.token, Pending: j.pending, Groups: slices.Clone(j.groups)}
	seen := map[string]int{}
	for _, g := range j.groups {
		hosts := map[string]bool{}
		for _, it := range g.Items {
			key := it.Type + "." + it.ProviderIds["Tmdb"]
			if it.ProviderIds["Tmdb"] == "" {
				key = "item." + it.Id
			}
			if ix, ok := seen[key]; ok {
				if !hosts[key] {
					v.Items[ix].SourceCount++
					hosts[key] = true
				}
			} else {
				it.ServerLabel = g.Name
				it.SourceCount = 1
				it.CrossKey = key
				seen[key] = len(v.Items)
				hosts[key] = true
				v.Items = append(v.Items, it)
			}
		}
		v.More = v.More || g.More
		v.Variants = append(v.Variants, g.Variants...)
	}
	if j.request.Kind == "search" {
		exactFirst(v.Items, j.request.Text)
	}
	return v
}
func readLibraryItem(ctx context.Context, c *client, id string) (item, error) {
	var i item
	if id == "" {
		return i, errScope
	}
	e := c.call(ctx, c.path()+"/Items/"+url.PathEscape(id)+"?Fields=ProviderIds,MediaSources,MediaStreams,UserData,ProductionYear,Overview,Status", nil, &i)
	if e != nil {
		return i, e
	}
	if i.Id != id || strings.HasPrefix(i.Id, "lp~") {
		return item{}, errScope
	}
	return i, nil
}

// The detail screen has usually just loaded this record. Reuse its immutable
// snapshot without triggering the playback fallback for incomplete metadata.
func pickerAnchor(ctx context.Context, c *client, id string) (item, error) {
	c.pages.Lock()
	r := c.pages.rows[pageKey{kind: "metadata", id: id}]
	fresh := r != nil && (r.expires.IsZero() || time.Now().Before(r.expires))
	c.pages.Unlock()
	if fresh {
		select {
		case <-ctx.Done():
			return item{}, ctx.Err()
		case <-r.done:
			if it, ok := r.data.(item); ok && r.err == nil && it.Id == id {
				return it, nil
			}
		}
	}
	return readLibraryItem(ctx, c, id)
}
func querySearch(ctx context.Context, c *client, term string, offset int) ([]item, bool, error) {
	args := url.Values{"UserId": {c.user}, "IncludeItemTypes": {"Movie,Series"}, "Recursive": {"true"}, "SearchTerm": {term}, "Fields": {"ProviderIds,UserData,ProductionYear"}, "EnableTotalRecordCount": {"true"}, "Limit": {"24"}, "StartIndex": {strconv.Itoa(offset)}}
	var pg itemPage
	if err := c.call(ctx, c.path()+"/Items?"+args.Encode(), nil, &pg); err != nil {
		return nil, false, err
	}
	items := []item{}
	for _, it := range pg.Items[:min(24, len(pg.Items))] {
		if it.Id == "" || strings.HasPrefix(it.Id, "lp~") || it.Type != "Series" && it.Type != "Movie" && it.Type != "Video" {
			continue
		}
		it.MediaSources = nil
		it.MediaStreams = nil
		it.Chapters = nil
		it.People = nil
		it.Overview = ""
		items = append(items, c.present(it))
	}
	return items, offset+len(items) < pg.TotalRecordCount || pg.TotalRecordCount == 0 && len(items) == 24, nil
}
func (j *exploreJob) matched(ctx context.Context, c *client) ([]item, string, error) {
	if c == j.base {
		return []item{j.anchor}, "", nil
	}
	tm := j.work.ProviderIds["Tmdb"]
	if tm == "" || j.work.Type != "Series" && j.work.Type != "Movie" {
		return nil, "缺少作品 ID，未合并", nil
	}
	args := url.Values{"UserId": {c.user}, "Recursive": {"true"}, "IncludeItemTypes": {j.work.Type}, "AnyProviderIdEquals": {"tmdb." + tm}, "Fields": {"ProviderIds,ProductionYear"}, "EnableImages": {"false"}, "Limit": {"12"}}
	var page itemPage
	if e := c.call(ctx, c.path()+"/Items?"+args.Encode(), nil, &page); e != nil {
		return nil, "", e
	}
	var out []item
	reason := "未找到相同作品"
	for _, match := range page.Items[:min(len(page.Items), 12)] {
		if match.Type != j.work.Type || match.Id == "" || strings.HasPrefix(match.Id, "lp~") || match.ProviderIds["Tmdb"] != tm {
			continue
		}
		id := match.Id
		if j.anchor.Type == "Episode" {
			reason = "缺少当前集"
			if j.anchor.ParentIndexNumber <= 0 || j.anchor.IndexNumber <= 0 {
				return nil, "特别篇需手动选集", nil
			}
			target := j.anchor
			// A season can have gaps. Never infer the id from an array index.
			found := ""
			for start := 0; start < 2000; {
				q := url.Values{"UserId": {c.user}, "Season": {strconv.Itoa(target.ParentIndexNumber)}, "EnableImages": {"false"}, "EnableUserData": {"false"}, "Fields": {"SeriesId,ParentIndexNumber,IndexNumber"}, "StartIndex": {strconv.Itoa(start)}, "Limit": {"100"}, "IsMissing": {"false"}}
				var ep itemPage
				if e := c.call(ctx, "/Shows/"+url.PathEscape(id)+"/Episodes?"+q.Encode(), nil, &ep); e != nil {
					return nil, "", e
				}
				for _, t := range ep.Items {
					if (t.SeriesId == "" || t.SeriesId == id) && !t.IsMissing && !t.IsVirtualItem && t.IndexNumber == target.IndexNumber && t.ParentIndexNumber == target.ParentIndexNumber {
						found = t.Id
						break
					}
				}
				start += len(ep.Items)
				if found != "" || len(ep.Items) == 0 || ep.TotalRecordCount > 0 && start >= ep.TotalRecordCount || ep.TotalRecordCount == 0 && len(ep.Items) < 100 {
					break
				}
			}
			if found == "" {
				continue
			}
			id = found
		}
		it, e := readLibraryItem(ctx, c, id)
		if e != nil {
			return nil, "", e
		}
		if it.Type != j.anchor.Type || it.IsMissing || it.IsVirtualItem || it.LocationType == "Virtual" {
			continue
		}
		if it.Type == "Episode" {
			if it.SeriesId != match.Id || it.IndexNumber != j.anchor.IndexNumber || it.ParentIndexNumber != j.anchor.ParentIndexNumber {
				continue
			}
		} else if id := it.ProviderIds["Tmdb"]; id != "" && id != tm {
			continue
		}
		out = append(out, it)
	}
	return out, reason, nil
}
func (j *exploreJob) fetch(ctx context.Context, c *client, g *exploreGroup) error {
	if j.request.Kind == "search" {
		items, more, e := querySearch(ctx, c, j.request.Text, g.count)
		if e != nil {
			return e
		}
		g.count += len(items)
		seen := map[string]bool{}
		for _, it := range g.Items {
			seen[it.Id] = true
		}
		n := len(g.Items)
		for _, it := range items {
			if !seen[it.Id] {
				g.Items = append(g.Items, it)
				seen[it.Id] = true
			}
		}
		g.More = more && len(g.Items) > n
		if len(g.Items) == 0 {
			g.Notice = "无结果"
		}
		return nil
	}
	rows, reason, e := j.matched(ctx, c)
	if e != nil {
		return e
	}
	if len(rows) == 0 {
		g.Notice = reason
		return nil
	}
	seen := map[[2]string]bool{}
	for _, it := range rows {
		for _, src := range it.MediaSources[:min(64, len(it.MediaSources))] {
			key := [2]string{it.Id, src.Id}
			if src.Id == "" || seen[key] {
				continue
			}
			seen[key] = true
			if len(it.MediaSources) == 1 {
				src.MediaStreams = mergeTracks(src.MediaStreams, it.MediaStreams)
			}
			opt := variant(it, src, g.Name)
			opt.ID = c.scopedID(it.Id)
			opt.Current = c.parent == nil
			opt.Original = c == j.base
			if j.base == c.parent && j.anchor.Type == "Episode" && c.allowMirror(it.Id, j.anchor.Id, true) {
				opt.MirrorID = j.anchor.Id
			}
			g.Variants = append(g.Variants, opt)
		}
	}
	if len(g.Variants) == 0 {
		g.Notice = "缺少版本信息"
	}
	return nil
}

var peerSlots = make(chan struct{}, 3)

func (c *client) runExplore(j *exploreJob, index int) {
	j.Lock()
	g := j.groups[index]
	j.Unlock()
	g.Failed = false
	g.Notice = ""
	defer func() { j.Lock(); j.pending--; j.groups[index] = g; j.Unlock(); j.notify() }()
	ctx, cancel := context.WithTimeout(j.ctx, 9*time.Second)
	defer cancel()
	select {
	case peerSlots <- struct{}{}:
		defer func() { <-peerSlots }()
	case <-ctx.Done():
		g.Failed = true
		g.Notice = "等待超时"
		return
	}
	peer, e := c.peerFor(ctx, j.accounts[index])
	if e == nil {
		stop := context.AfterFunc(peer.ctx, cancel)
		defer stop()
		e = j.fetch(ctx, peer, &g)
	}
	if e != nil {
		g.Failed = true
		g.Notice = "查询失败"
		if ctx.Err() != nil {
			g.Notice = "查询超时"
		}
	}
}
func (c *client) explore(q command) (any, error) {
	var j *exploreJob
	if q.Job != 0 {
		c.links.Lock()
		j = c.links.jobs[q.Job]
		if j != nil && q.Kind == "cancel" {
			delete(c.links.jobs, q.Job)
			j.cancel()
		}
		c.links.Unlock()
		if q.Kind == "cancel" {
			return true, nil
		}
		if j == nil || j.ctx.Err() != nil {
			return nil, errScope
		}
		if q.Kind == "next" {
			j.Lock()
			pending := j.pending
			j.Unlock()
			if pending > 0 {
				select {
				case <-j.signal:
				case <-j.ctx.Done():
					return nil, errScope
				}
			}
			return j.snapshot(), nil
		}
		if q.Kind != "more" && q.Kind != "retry" {
			return nil, errScope
		}
	} else {
		if q.Kind != "versions" && q.Kind != "search" {
			return nil, errScope
		}
		q.Text = strings.TrimSpace(q.Text)
		if q.Kind == "search" && (q.Text == "" || len(q.Text) > 512) {
			return nil, errors.New("请先输入片名")
		}
		vaultMu.Lock()
		v, e := loadVault()
		vaultMu.Unlock()
		if e != nil {
			return nil, e
		}
		active := profileKey(c.root.String(), c.user)
		j = &exploreJob{token: seq.Add(1), request: q, signal: make(chan struct{}, 1), base: c}
		j.groups = []exploreGroup{{Name: c.root.Host}}
		j.accounts = []accountRecord{{}}
		for _, a := range v.Accounts {
			title := a.Name
			if title == "" {
				title = a.Server
			}
			if a.ID == active {
				j.groups[0].Name = title
				continue
			}
			j.accounts = append(j.accounts, a)
			j.groups = append(j.groups, exploreGroup{Name: title + " · " + a.User, Profile: a.ID})
		}
		if q.Kind == "versions" {
			j.base, e = c.route(&q)
			if e != nil {
				return nil, e
			}
			ctx, cancel := context.WithTimeout(c.ctx, 7*time.Second)
			defer cancel()
			j.anchor, e = pickerAnchor(ctx, j.base, q.ID)
			if e != nil {
				return nil, e
			}
			j.work = j.anchor
			if j.anchor.Type == "Episode" {
				j.work, e = pickerAnchor(ctx, j.base, j.anchor.SeriesId)
				if e != nil {
					j.work = item{}
				}
			}
		}
		j.ctx, j.cancel = context.WithCancel(c.ctx)
		c.links.Lock()
		if c.links.jobs == nil {
			c.links.jobs = make(map[int64]*exploreJob)
		}
		for id, other := range c.links.jobs {
			if other.request.Kind == q.Kind && other.token > j.token {
				c.links.Unlock()
				j.cancel()
				return nil, context.Canceled
			}
			if other.request.Kind == q.Kind || other.ctx.Err() != nil {
				other.cancel()
				delete(c.links.jobs, id)
			}
		}
		c.links.jobs[j.token] = j
		c.links.Unlock()
	}
	j.Lock()
	if j.pending == 0 {
		for i, g := range j.groups {
			if q.Kind == "more" && !g.More || q.Kind == "retry" && (!g.Failed || q.Profile != "" && q.Profile != g.Profile) {
				continue
			}
			if q.Kind == "versions" && (j.base == c && i == 0 || j.base != c && j.base.scope == c.peerScope(g.Profile)) {
				_ = j.fetch(j.ctx, j.base, &j.groups[i])
				continue
			}
			j.pending++
			go c.runExplore(j, i)
		}
	}
	j.Unlock()
	return j.snapshot(), nil
}
