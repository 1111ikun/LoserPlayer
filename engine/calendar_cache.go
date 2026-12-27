package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Store dates, never relative labels, on this device only. No media titles,
// access tokens or playback positions are needed to rebuild the posters.
type airStamp struct {
	Season, Number       int
	Date, Time, Provider string
}
type forecast struct {
	Identity     string
	Saved, Until time.Time
	Dates        []airStamp
	Weekday      string `json:",omitempty"`
	Empty        string `json:",omitempty"`
}

func forecastPath(c *client) string {
	return filepath.Join(filepath.Dir(displayPath(c)), "schedule-"+ownerID(c)+".json")
}
func forecastIdentity(t *followed) string {
	ids := t.Show.ProviderIds
	var b strings.Builder
	for _, key := range []string{t.Show.Name, ids["Tmdb"], ids["Tvdb"], ids["Imdb"], strconv.FormatInt(t.Added, 10)} {
		b.WriteString(key)
		b.WriteByte(0)
	}
	for _, e := range t.Episodes {
		b.WriteString(strconv.Itoa(e.Season))
		b.WriteByte('/')
		b.WriteString(strconv.Itoa(e.Number))
		b.WriteByte(',')
	}
	return digest(b.String())
}

func (c *client) cachedForecasts(shows map[string]*followed, now time.Time) (map[string]forecast, uint64) {
	a := &c.calendar
	a.Lock()
	defer a.Unlock()
	if a.forecasts == nil {
		var data map[string]forecast
		if b, err := os.ReadFile(forecastPath(c)); err == nil && len(b) < 8*mib && json.Unmarshal(b, &data) == nil {
			a.forecasts = data
		}
		if a.forecasts == nil {
			a.forecasts = map[string]forecast{}
		}
	}
	hits := make(map[string]forecast)
	for id, r := range a.forecasts {
		t := shows[id]
		if t == nil || strings.EqualFold(t.Show.Status, "Ended") || now.Before(r.Saved) || !now.Before(r.Until) || now.Sub(r.Saved) > 24*time.Hour || r.Identity != forecastIdentity(t) {
			delete(a.forecasts, id)
			a.serverAt = time.Time{}
			a.dirty = true
			continue
		}
		hits[id] = r
	}
	return hits, a.generation
}

func (c *client) saveForecasts(changes map[string]forecast, generation uint64) {
	a := &c.calendar
	a.Lock()
	defer a.Unlock()
	if generation != a.generation || c.ctx.Err() != nil {
		return
	}
	for id, r := range changes {
		a.forecasts[id] = r
		a.dirty = true
	}
	if a.dirty {
		if b, err := json.Marshal(a.forecasts); err == nil && atomicSave(forecastPath(c), b) == nil {
			a.dirty = false
		}
	}
}

func newForecast(t *followed, rows []airEntry, now time.Time, failed bool) forecast {
	r := forecast{Identity: forecastIdentity(t), Saved: now, Until: now.Add(24 * time.Hour)}
	upcoming := false
	for _, row := range rows {
		if row.Date == "" {
			if row.Status == "常规放送日" {
				r.Weekday = row.Day
			} else {
				r.Empty = row.Status
			}
			continue
		}
		r.Dates = append(r.Dates, airStamp{row.season, row.number, row.Date, row.Time, row.Provider})
		if row.Available || row.Status == "待入库" {
			continue
		}
		// A date-only listing is valid all day in the viewer's timezone.
		until, err := time.ParseInLocation(time.DateOnly, row.Date, now.Location())
		if err != nil {
			continue
		}
		if row.Time == "" {
			until = until.AddDate(0, 0, 1)
		} else {
			until, err = time.ParseInLocation("2006-01-02 15:04", row.Date+" "+row.Time, now.Location())
			if err != nil {
				continue
			}
		}
		if until.After(now) {
			upcoming = true
			if until.Before(r.Until) {
				r.Until = until
			}
		}
	}
	if !upcoming {
		r.Until = now.Add(30 * time.Minute)
		if failed {
			r.Until = now.Add(2 * time.Minute)
		}
	}
	return r
}

func (r forecast) appendTo(v *airView, t *followed, now time.Time) {
	for _, d := range r.Dates {
		ep := airEpisode{d.Season, d.Number, d.Date, d.Time, d.Provider}
		if !ep.valid() || ep.date < now.AddDate(0, 0, -7).Format(time.DateOnly) {
			continue
		}
		v.Items = append(v.Items, ep.entry(t, now))
		v.External = v.External || d.Provider != "媒体库"
	}
	if r.Weekday != "" {
		v.External = true
		v.Items = append(v.Items, airEntry{Title: t.Show.Name, ShowID: t.Show.Id, Day: r.Weekday, Status: "常规放送日", Provider: "Bangumi"})
	} else if r.Empty != "" {
		v.Items = append(v.Items, airEntry{Title: t.Show.Name, ShowID: t.Show.Id, Day: "暂无排期", Status: r.Empty})
	}
}

// Midnight changes relative labels even if none of the forecasts expire.
// The visible page needs one wake-up, not a request on every redraw.
func (v *airView) scheduleCheck(shows map[string]*followed, cached map[string]forecast, now time.Time) {
	v.Complete = true
	due := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, now.Location())
	active := false
	for id, t := range shows {
		if strings.EqualFold(t.Show.Status, "Ended") {
			continue
		}
		active = true
		r, ok := cached[id]
		until := r.Until
		if !ok {
			v.Complete = false
			until = now.Add(2 * time.Minute)
		}
		if until.Before(due) {
			due = until
		}
	}
	if active {
		v.CheckInMs = max(1000, time.Until(due).Milliseconds())
	}
}
