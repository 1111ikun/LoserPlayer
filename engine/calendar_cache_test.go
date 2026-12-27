package main

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"
)

func TestForecastCacheSurvivesRestartAndInvalidatesPerAccount(t *testing.T) {
	isolate(t)
	const endpoint = "https://library.invalid"
	show := &followed{Show: item{Id: "a", Type: "Series", Name: "不保存的片名"}, Added: 12345}
	f := followFile{Shows: map[string]*followed{"a": show}}
	tomorrow := time.Now().AddDate(0, 0, 1).Format(time.DateOnly)
	calls := 0
	open := func() *client {
		c := discoveryClient(t, endpoint)
		c.week.until = time.Now().Add(time.Hour)
		c.week.checked = time.Now()
		c.http.Transport = edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host != "library.invalid" || r.URL.Path != "/emby/Shows/Upcoming" {
				t.Errorf("unexpected request: %s", r.URL.Host)
				return calendarResponse(404, ""), nil
			}
			calls++
			return calendarResponse(200, fmt.Sprintf(`{"Items":[{"SeriesId":"a","ParentIndexNumber":1,"IndexNumber":2,"PremiereDate":"%sT00:00:00Z"},{"SeriesId":"a","ParentIndexNumber":1,"IndexNumber":3,"PremiereDate":"%sT00:00:00Z"}]}`, tomorrow, tomorrow)), nil
		})
		return c
	}
	c := open()
	if e := writeFollowing(c, f); e != nil {
		t.Fatal(e)
	}
	auto := command{Kind: "auto"}
	v, err := c.airCalendar(auto)
	if err != nil || calls != 1 || !v.Complete || v.CheckInMs < 1000 || v.Posters["a"].Episode != "S01E02" {
		t.Fatalf("%+v %v calls %d", v, err, calls)
	}
	raw, err := os.ReadFile(forecastPath(c))
	if err != nil || bytes.Contains(raw, []byte(show.Show.Name)) || bytes.Contains(raw, []byte(c.token)) || bytes.Contains(raw, []byte("明天")) {
		t.Fatal("unexpected schedule data", err)
	}
	c.cancel()
	c = open()
	c.week.until = time.Time{}
	for _, q := range []command{{Kind: "cached"}, auto, {Kind: "auto", ID: "a"}} {
		v, err = c.airCalendar(q)
		if err != nil || !v.Complete || calls != 1 || v.Posters["a"].Label != "明天播出" {
			t.Fatal(err, v.Posters, calls)
		}
	}
	other := open()
	other.user = "another"
	if forecastPath(other) == forecastPath(c) {
		t.Fatal("account collision")
	}
	if e := writeFollowing(other, f); e != nil {
		t.Fatal(e)
	}
	if v, e := other.airCalendar(command{Kind: "cached"}); e != nil || v.Complete || len(v.Posters) != 0 {
		t.Fatal("different account saw cached dates", v, e)
	}
	c.week.until = time.Now().Add(time.Hour)
	if _, e := c.airCalendar(command{Kind: "auto", Refresh: true}); e != nil || calls != 2 {
		t.Fatal("manual refresh", e, calls)
	}
	show.Episodes = []episodeState{{ID: "ep2", Season: 1, Number: 2}}
	if e := writeFollowing(c, f); e != nil {
		t.Fatal(e)
	}
	v, err = c.airCalendar(auto)
	if err != nil || calls != 3 || v.Posters["a"].Episode != "S01E03" {
		t.Fatal("new episode", err, calls, v.Posters)
	}
	c.clearCalendar()
	if _, e := os.Stat(forecastPath(c)); !os.IsNotExist(e) {
		t.Fatal("did not clear cache", e)
	}
}

func TestForecastDeadlineAndLabels(t *testing.T) {
	isolate(t)
	c := discoveryClient(t, "https://library.invalid")
	show := &followed{Show: item{Id: "s", Name: "剧集"}}
	shows := map[string]*followed{"s": show}
	now := time.Date(2026, 12, 31, 19, 30, 0, 0, time.FixedZone("CST", 8*3600))
	for _, tc := range []struct {
		date, clock string
		wait        time.Duration
	}{
		{"2026-12-31", "19:35", 5 * time.Minute},
		{"2026-12-31", "", 4*time.Hour + 30*time.Minute},
		{"2027-01-01", "08:30", 13 * time.Hour},
		{"2027-02-11", "", 24 * time.Hour},
	} {
		e := airEpisode{2, 5, tc.date, tc.clock, "测试"}
		r := newForecast(show, []airEntry{e.entry(show, now)}, now, false)
		if r.Until.Sub(now) != tc.wait {
			t.Fatal(tc, r.Until)
		}
		c.calendar.forecasts = map[string]forecast{"s": r}
		if hit, _ := c.cachedForecasts(shows, r.Until.Add(-time.Second)); len(hit) != 1 {
			t.Fatal("expired early")
		}
		if hit, _ := c.cachedForecasts(shows, r.Until); len(hit) != 0 {
			t.Fatal("kept expired schedule")
		}
		if tc.clock == "08:30" {
			var v airView
			after := now.Add(6 * time.Hour)
			r.appendTo(&v, show, after)
			v.makePosters(after)
			if v.Posters["s"].Label != "今天 08:30" {
				t.Fatal(v.Posters)
			}
		}
	}
	if r := newForecast(show, nil, now, false); r.Until.Sub(now) != 30*time.Minute {
		t.Fatal(r)
	}
	if r := newForecast(show, nil, now, true); r.Until.Sub(now) != 2*time.Minute {
		t.Fatal(r)
	}
}
