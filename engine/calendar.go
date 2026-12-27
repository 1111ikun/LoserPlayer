package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Air dates are independent of availability and notification receipts. Keep
// schedule data in a separate account cache, never in the shared following file.
type airEpisode struct {
	season, number      int
	date, clock, source string
}
type airEntry struct {
	season, number                                            int
	ShowID, Title, Day, Date, Time, Episode, Status, Provider string
	Available                                                 bool
}
type airView struct {
	Complete  bool
	CheckInMs int64
	Items     []airEntry
	Week      []airDay
	Posters   map[string]airBadge
	Notice    string
	External  bool
}
type airBadge struct {
	Label, Episode string
	Today          bool
}

// The date strip is a shortcut. Choose each show's first unstocked broadcast
// from the full, chronologically sorted schedule, even across a season break.
func (v *airView) makePosters(now time.Time) {
	v.Posters = make(map[string]airBadge)
	today := now.Format(time.DateOnly)
	tomorrow := now.AddDate(0, 0, 1).Format(time.DateOnly)
	for _, row := range v.Items {
		if _, ok := v.Posters[row.ShowID]; ok || row.Available {
			continue
		}
		if row.Date == "" {
			if row.Status == "常规放送日" {
				v.Posters[row.ShowID] = airBadge{Label: row.Day}
			}
			continue
		}
		if row.Date < today || row.Status == "待入库" {
			continue
		}
		day, err := time.ParseInLocation(time.DateOnly, row.Date, now.Location())
		if err != nil {
			continue
		}
		label := day.Format("1月2日")
		switch {
		case row.Date == today:
			label = "今天"
		case row.Date == tomorrow:
			label = "明天"
		case day.Year() != now.Year():
			label = day.Format("2006/01/02")
		}
		if row.Time != "" {
			label += " " + row.Time
		} else {
			label += "播出"
		}
		v.Posters[row.ShowID] = airBadge{label, row.Episode, row.Date == today}
	}
}

type airDay struct {
	Date, Label, Number string
	Count               int
}

func (v *airView) makeWeek(now time.Time) {
	for i := 0; i < 7; i++ {
		d := now.AddDate(0, 0, i)
		day := airDay{Date: d.Format(time.DateOnly), Label: "周" + string([]rune("日一二三四五六")[d.Weekday()]), Number: d.Format("02")}
		if i == 0 {
			day.Label = "今天"
		} else if i == 1 {
			day.Label = "明天"
		}
		for _, r := range v.Items {
			if r.Date == day.Date {
				day.Count++
			}
		}
		v.Week = append(v.Week, day)
	}
}

type airRecord struct {
	at   time.Time
	rows []airEpisode
}
type airCache struct {
	sync.Mutex
	forecasts  map[string]forecast
	dirty      bool
	records    map[string]airRecord
	generation uint64
	loading    chan struct{}
	server     map[string][]airEpisode
	serverAt   time.Time
}

func (c *client) clearCalendar() {
	a := &c.calendar
	a.Lock()
	a.forecasts = map[string]forecast{}
	a.dirty = false
	_ = os.Remove(forecastPath(c))
	a.records = nil
	a.server = nil
	a.serverAt = time.Time{}
	a.generation++
	a.Unlock()
}

func (e airEpisode) valid() bool {
	_, err := time.Parse(time.DateOnly, e.date)
	return e.season > 0 && e.number > 0 && err == nil
}
func (e airEpisode) entry(t *followed, now time.Time) airEntry {
	row := airEntry{season: e.season, number: e.number, ShowID: t.Show.Id, Title: t.Show.Name, Date: e.date, Time: e.clock, Provider: e.source, Episode: fmt.Sprintf("S%02dE%02d", e.season, e.number)}
	day, _ := time.ParseInLocation(time.DateOnly, e.date, now.Location())
	row.Day = day.Format("01/02") + " 周" + string([]rune("日一二三四五六")[day.Weekday()])
	today := now.Format(time.DateOnly)
	if e.date == today {
		row.Day = "今天 · " + day.Format("01/02")
	} else if e.date == now.AddDate(0, 0, 1).Format(time.DateOnly) {
		row.Day = "明天 · " + day.Format("01/02")
	} else if day.Year() != now.Year() {
		row.Day = day.Format("2006/01/02")
	}
	row.Available = slices.ContainsFunc(t.Episodes, func(i episodeState) bool { return i.Season == e.season && i.Number == e.number })
	switch {
	case row.Available:
		row.Status = "已入库"
	case e.date < today || (e.date == today && e.clock != "" && e.clock <= now.Format("15:04")):
		row.Status = "待入库"
	case e.date == today && e.clock == "":
		row.Status = "今日预计播出"
	default:
		row.Status = "预计播出"
	}
	return row
}

func hasBroadcast(rows []airEpisode, t *followed, now time.Time) bool {
	return slices.ContainsFunc(rows, func(e airEpisode) bool {
		if e.date < now.Format(time.DateOnly) {
			return false
		}
		row := e.entry(t, now)
		return !row.Available && row.Status != "待入库"
	})
}

func (c *client) tmdbAir(ctx context.Context, id, token string) ([]airEpisode, error) {
	type episode struct {
		Air    string `json:"air_date"`
		Season int    `json:"season_number"`
		Number int    `json:"episode_number"`
	}
	var data struct {
		ID   uint64
		Next episode `json:"next_episode_to_air"`
		Last episode `json:"last_episode_to_air"`
	}
	n, err := strconv.ParseUint(id, 10, 32)
	if err != nil || n == 0 || token == "" || c.tmdbAfter.Load() > time.Now().Unix() {
		return nil, errBanner
	}
	select {
	case tmdbSlots <- struct{}{}:
		defer func() { <-tmdbSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if c.tmdbAfter.Load() > time.Now().Unix() {
		return nil, errBanner
	}
	body, _, err := c.tmdbGet(ctx, "https://api.themoviedb.org/3/tv/"+id, token, 2*mib)
	if err != nil || json.Unmarshal(body, &data) != nil || data.ID != n {
		return nil, errBanner
	}
	var rows []airEpisode
	for _, ep := range []episode{data.Next, data.Last} {
		e := airEpisode{ep.Season, ep.Number, ep.Air, "", "TMDB"}
		if e.valid() {
			rows = append(rows, e)
		}
	}
	return rows, nil
}

// Resolve only explicit external identifiers. Never forward Emby headers, follow
// an arbitrary Location or infer that two shows match from a translated name.
func (c *client) mazeAir(ctx context.Context, ids providerIDs) ([]airEpisode, error) {
	const host = "https://api.tvmaze.com"
	const prefix = host + "/shows/"
	key, id := "thetvdb", ids["Tvdb"]
	if id == "" {
		key, id = "imdb", ids["Imdb"]
	}
	if id == "" {
		return nil, nil
	}
	get := func(path string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, "GET", host+path, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", agent)
		return c.http.Do(req)
	}
	resp, err := get("/lookup/shows?" + key + "=" + url.QueryEscape(id))
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	if resp.StatusCode == 404 {
		return nil, nil
	}
	loc := resp.Header.Get("Location")
	n, err := strconv.ParseUint(strings.TrimPrefix(loc, prefix), 10, 32)
	if resp.StatusCode != 301 || !strings.HasPrefix(loc, prefix) || err != nil || n == 0 {
		return nil, errBanner
	}
	return c.mazeEpisodes(ctx, n, key, id)
}

func (c *client) mazeEpisodes(ctx context.Context, n uint64, key, id string) ([]airEpisode, error) {
	b, err := c.publicGet(ctx, fmt.Sprintf("https://api.tvmaze.com/shows/%d?embed%%5B%%5D=nextepisode&embed%%5B%%5D=previousepisode", n), mib)
	type episode struct {
		Season, Number             int
		Airdate, Airstamp, Airtime string
	}
	var data struct {
		ID        uint64
		Externals struct {
			Thetvdb int
			Imdb    string
		}
		Embedded struct{ NextEpisode, PreviousEpisode episode } `json:"_embedded"`
	}
	if err != nil || json.Unmarshal(b, &data) != nil || data.ID != n ||
		key == "thetvdb" && strconv.Itoa(data.Externals.Thetvdb) != id || key == "imdb" && data.Externals.Imdb != id {
		return nil, errBanner
	}
	var rows []airEpisode
	for _, ep := range []episode{data.Embedded.NextEpisode, data.Embedded.PreviousEpisode} {
		e := airEpisode{ep.Season, ep.Number, ep.Airdate, "", "TVmaze"}
		if stamp, err := time.Parse(time.RFC3339, ep.Airstamp); err == nil && ep.Airtime != "" {
			e.date = stamp.Local().Format(time.DateOnly)
			e.clock = stamp.Local().Format("15:04")
		}
		if e.valid() {
			rows = append(rows, e)
		}
	}
	return rows, nil
}

func (c *client) airCalendar(q command) (airView, error) {
	var v airView
	a := &c.calendar
	// Opening the calendar while posters are loading must not report a busy
	// error. Cached reads remain immediate and never wait for the network.
	if q.Kind != "cached" {
		a.Lock()
		for a.loading != nil {
			done := a.loading
			a.Unlock()
			select {
			case <-c.ctx.Done():
				return v, c.ctx.Err()
			case <-done:
			}
			a.Lock()
		}
		a.loading = make(chan struct{})
		a.Unlock()
		defer func() {
			a.Lock()
			close(a.loading)
			a.loading = nil
			a.Unlock()
		}()
	}
	now := time.Now()
	followMu.Lock()
	f, err := readFollowing(c)
	followMu.Unlock()
	if err != nil {
		return v, err
	}
	cached, generation := c.cachedForecasts(f.Shows, now)
	changes := map[string]forecast{}
	defer c.saveForecasts(changes, generation)
	if len(f.Shows) == 0 {
		v.Complete = true
		v.makeWeek(now)
		v.Notice = "先在剧集详情页加入追剧"
		return v, nil
	}
	if q.ID != "" {
		show := f.Shows[q.ID]
		if show == nil {
			return v, errors.New("已不在追剧列表中")
		}
		f.Shows = map[string]*followed{q.ID: show}
	}
	var pending []string
	automatic := q.Kind == "cached" || q.Kind == "auto"
	missing, failed, ongoing := 0, 0, 0
	for id, t := range f.Shows {
		if strings.EqualFold(t.Show.Status, "Ended") {
			continue
		}
		ongoing++
		if r, ok := cached[id]; automatic && ok && (!q.Refresh || q.Kind == "cached") {
			r.appendTo(&v, t, now)
			if r.Empty != "" {
				missing++
			}
			continue
		}
		pending = append(pending, id)
	}
	if automatic && len(pending) == 0 {
		v.scheduleCheck(f.Shows, cached, now)
		v.finishCalendar(now, ongoing, missing, 0, false, false)
		return v, nil
	}
	slices.Sort(pending)
	a.Lock()
	reuseServer := q.Kind == "cached" || len(pending) == 0 ||
		(q.Kind == "auto" && !q.Refresh && now.Sub(a.serverAt) < visitInterval)
	a.Unlock()
	ctx, stop := context.WithTimeout(c.ctx, 12*time.Second)
	defer stop()
	auto := q.Kind == "auto"
	online := auto || q.Kind == "online"
	var week []weeklyTitle
	ready := make(chan struct{})
	if auto && len(pending) > 0 {
		go func() { week = c.weekly(ctx, q.Refresh); close(ready) }()
	} else {
		close(ready)
	}
	var token string
	networkMu.Lock()
	if db, e := loadNetwork(); e == nil {
		token = db.TMDBToken
	}
	networkMu.Unlock()
	serverRows := map[string][]airEpisode{}
	args := url.Values{"UserId": {c.user}, "Fields": {"SeriesId,ParentIndexNumber,IndexNumber,PremiereDate"}, "Limit": {"500"}, "EnableImages": {"false"}}
	var upcoming itemPage
	sub, cancel := context.WithTimeout(ctx, 4*time.Second)
	var serverErr error
	if reuseServer {
		a.Lock()
		serverRows = maps.Clone(a.server)
		a.Unlock()
		if serverRows == nil {
			serverRows = map[string][]airEpisode{}
		}
		if q.Kind == "cached" {
			c.week.Lock()
			if now.Before(c.week.until) {
				week = c.week.rows
			}
			c.week.Unlock()
		}
	} else if len(pending) > 0 {
		serverErr = c.call(sub, "/Shows/Upcoming?"+args.Encode(), nil, &upcoming)
	}
	cancel()
	<-ready
	if serverErr == nil {
		for _, i := range upcoming.Items {
			if i.SeriesId == "" || len(i.PremiereDate) < 10 {
				continue
			}
			e := airEpisode{i.ParentIndexNumber, i.IndexNumber, i.PremiereDate[:10], "", "媒体库"}
			if e.valid() {
				serverRows[i.SeriesId] = append(serverRows[i.SeriesId], e)
			}
		}
	}
	if serverErr != nil {
		a.Lock()
		if a.server != nil {
			serverRows = maps.Clone(a.server)
		}
		a.Unlock()
	} else if !reuseServer {
		a.Lock()
		if generation == a.generation {
			a.server = maps.Clone(serverRows)
			a.serverAt = now
		}
		a.Unlock()
	}
	// Work serially within a bounded visit. Subsequent visits reuse successful
	// lookups so large lists can continue without hammering external providers.
	var nextMaze time.Time
	for _, id := range pending {
		if c.ctx.Err() != nil {
			return v, c.ctx.Err()
		}
		start := len(v.Items)
		t := f.Shows[id]
		ids := t.Show.ProviderIds
		useTMDB := token != "" && ids["Tmdb"] != ""
		platform, subject := matchWeek(t, week)
		if platform != nil && len(platform.Episodes) == 0 {
			platform = nil
		}
		season := 1
		for _, ep := range t.Episodes {
			season = max(season, ep.Season)
		}
		if platform != nil {
			serverRows[id] = append(slices.Clone(serverRows[id]), platform.Episodes...)
			v.External = true
		}
		var mapped int64
		if auto && ids["Tmdb"] != "" {
			mapped = seriesIndex().Maze[ids["Tmdb"]]
		}
		key := id + "|" + ids["Tmdb"] + "|" + ids["Tvdb"] + "|" + ids["Imdb"] + strconv.FormatBool(useTMDB)
		a.Lock()
		record, ok := a.records[key]
		a.Unlock()
		if ok && now.Sub(record.at) > 24*time.Hour {
			ok = false
			record = airRecord{}
		}
		hasMaze := ids["Tvdb"] != "" || ids["Imdb"] != "" || mapped > 0
		canQuery := useTMDB || hasMaze || subject != nil
		lookupFailed := false
		// An entry on a weekly feed can be just the previous episode. Still
		// check the episode guides for a later date, including a new season.
		needGuide := platform == nil || !hasBroadcast(platform.Episodes, t, now)
		if online && canQuery && needGuide && (!ok || now.Sub(record.at) > 4*time.Hour || (q.Refresh || auto && !hasBroadcast(record.rows, t, now)) && now.Sub(record.at) > time.Minute) {
			sub, cancel := context.WithTimeout(ctx, 5*time.Second)
			var rows []airEpisode
			e := sub.Err()
			if subject != nil && e == nil {
				rows, e = c.subjectDates(sub, subject.Subject, season)
			}
			if useTMDB && !hasBroadcast(rows, t, now) && sub.Err() == nil {
				extra, err := c.tmdbAir(sub, ids["Tmdb"], token)
				if len(extra) != 0 || len(rows) == 0 {
					rows, e = append(rows, extra...), err
				}
			}
			if !hasBroadcast(rows, t, now) && sub.Err() == nil && hasMaze {
				if wait := time.Until(nextMaze); wait > 0 {
					select {
					case <-time.After(wait):
					case <-sub.Done():
					}
				}
				if sub.Err() == nil {
					nextMaze = time.Now().Add(1200 * time.Millisecond)
					var extra []airEpisode
					var err error
					if mapped > 0 && ids["Tvdb"] == "" && ids["Imdb"] == "" {
						extra, err = c.mazeEpisodes(sub, uint64(mapped), "", "")
					} else {
						extra, err = c.mazeAir(sub, ids)
					}
					if len(extra) != 0 || len(rows) == 0 {
						rows, e = append(rows, extra...), err
					}
				} else if len(rows) == 0 {
					e = sub.Err()
				}
			}
			cancel()
			if e != nil {
				lookupFailed = true
				failed++
			} else {
				record = airRecord{now, rows}
				a.Lock()
				if generation == a.generation {
					if a.records == nil {
						a.records = map[string]airRecord{}
					}
					a.records[key] = record
				}
				a.Unlock()
			}
		}
		if len(record.rows) > 0 {
			v.External = true
		}
		entries := map[[2]int]airEpisode{}
		for _, e := range append(slices.Clone(record.rows), serverRows[id]...) {
			k := [2]int{e.season, e.number}
			if e.date < now.AddDate(0, 0, -7).Format(time.DateOnly) {
				continue
			}
			if entries[k].clock == "" {
				entries[k] = e
			}
		}
		hasUpcoming := false
		for _, e := range entries {
			row := e.entry(t, now)
			v.Items = append(v.Items, row)
			if !row.Available && row.Status != "待入库" {
				hasUpcoming = true
			}
		}
		if subject != nil && !hasUpcoming {
			v.External = true
			v.Items = append(v.Items, airEntry{Title: t.Show.Name, ShowID: id, Day: "每周" + string([]rune("日一二三四五六")[subject.Weekday%7]), Status: "常规放送日", Provider: "Bangumi"})
		} else if len(entries) == 0 {
			missing++
			status := "暂未公布排期"
			if lookupFailed {
				status = "排期查询失败"
			} else if auto && !canQuery {
				status = "未匹配到排期"
			} else if !canQuery {
				status = "缺少剧集编号"
			} else if !online && !ok {
				status = "暂无本服排期"
			}
			v.Items = append(v.Items, airEntry{Title: t.Show.Name, ShowID: id, Day: "暂无排期", Status: status})
		}
		if auto {
			r := newForecast(t, v.Items[start:], now, lookupFailed || serverErr != nil || len(week) == 0)
			if old, ok := cached[id]; ok && r.Empty != "" && (serverErr != nil || lookupFailed || len(week) == 0) && len(old.Dates) > 0 {
				v.Items = v.Items[:start]
				old.appendTo(&v, t, now)
				missing--
			} else if ctx.Err() == nil || len(r.Dates) > 0 || lookupFailed {
				changes[id] = r
			}
		}
	}
	if auto {
		maps.Copy(cached, changes)
		v.scheduleCheck(f.Shows, cached, now)
	}
	v.finishCalendar(now, ongoing, missing, failed, auto && len(week) == 0, serverErr != nil && !online)
	return v, nil
}

func (v *airView) finishCalendar(now time.Time, ongoing, missing, failed int, noFeed, serverFailed bool) {
	slices.SortFunc(v.Items, func(a, b airEntry) int {
		rank := func(x airEntry) int {
			if x.Date == "" {
				if x.Provider == "" {
					return 3
				}
				return 2
			}
			if x.Date < now.Format(time.DateOnly) {
				return 1
			}
			return 0
		}
		if d := rank(a) - rank(b); d != 0 {
			return d
		}
		if a.Date != b.Date && rank(a) == 1 {
			return strings.Compare(b.Date, a.Date)
		}
		return strings.Compare(a.Date+a.Day+a.Time+a.Title+a.Episode, b.Date+b.Day+b.Time+b.Title+b.Episode)
	})
	v.makeWeek(now)
	v.makePosters(now)
	switch {
	case ongoing == 0:
		v.Notice = "已完结的剧集无需预告"
	case failed > 0:
		v.Notice = fmt.Sprintf("%d 部暂时无法更新，已保留可用排期，请稍后重试", failed)
	case noFeed && !v.External && missing > 0:
		v.Notice = "公开时间表暂时无法访问，稍后可再刷新"
	case serverFailed && !v.External:
		v.Notice = "媒体库暂时没有返回排期"
	case missing > 0:
		v.Notice = fmt.Sprintf("%d 部暂无排期，新集提醒以入库为准", missing)
	default:
		v.Notice = "新集提醒以实际入库为准。"
	}
}
