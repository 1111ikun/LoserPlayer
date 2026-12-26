package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

func calendarResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func TestAirPosterAcrossBreaksAndSeasonBoundaries(t *testing.T) {
	now := time.Date(2026, 12, 31, 19, 30, 0, 0, time.FixedZone("local", 8*3600))
	show := &followed{Show: item{Id: "a"}, Episodes: []episodeState{{ID: "1", Season: 1, Number: 1}}}
	v := airView{}
	for i, ep := range []airEpisode{
		{1, 1, "2026-12-31", "21:00", "本服"},
		{1, 2, "2026-12-31", "19:30", "平台"},
		{2, 1, "2027-02-10", "", "Bangumi"},
		{2, 2, "2027-02-17", "", "Bangumi"},
		{1, 7, "2026-12-31", "21:30", "平台"},
	} {
		if i == 4 {
			show.Show.Id = "b"
		}
		v.Items = append(v.Items, ep.entry(show, now))
	}
	v.Items = append(v.Items, airEntry{ShowID: "c", Date: "2026-10-10"}, airEntry{ShowID: "d", Status: "暂无排期"})
	v.makePosters(now)
	if len(v.Posters) != 2 || v.Posters["a"] != (airBadge{"2027/02/10播出", "S02E01", false}) || v.Posters["b"] != (airBadge{"今天 21:30", "S01E07", true}) {
		t.Fatal(v.Posters)
	}
	v.makePosters(now.AddDate(0, 2, 0))
	if len(v.Posters) != 0 {
		t.Fatal("old labels survived a refresh")
	}
}

func TestFollowingKeepsCaughtUpTitlesAndResumesWhenNewEpisodesArrive(t *testing.T) {
	c := discoveryClient(t, "https://library.invalid")
	show := &followed{Show: item{Id: "a", Type: "Series"}, Read: true}
	f := followFile{Shows: map[string]*followed{"a": show}}
	now := time.Now().UnixMilli()
	watched := episodeState{ID: "one", Season: 1, Number: 1, Played: true}
	show.merge([]episodeState{watched}, now)
	for _, status := range []string{"Continuing", "Ended"} {
		show.Show.Status = status
		v := c.followList(f)
		if len(v.Items) != 1 || !v.Items[0].Caught || v.Items[0].Ended != (status == "Ended") || v.Unread != 0 {
			t.Fatal(v)
		}
	}
	show.Show.Status = "Continuing"
	show.merge([]episodeState{watched, {ID: "two", Season: 2, Number: 1}}, now+1000)
	v := c.followList(f)
	if len(v.Items) != 1 || v.Items[0].Caught || v.Items[0].New != 1 || v.Items[0].Next.Id != "two" || v.Unread != 1 {
		t.Fatal(v)
	}
}

func TestAirCalendarDoesNotChangeFollowingOrNotifications(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	c := discoveryClient(t, "https://library.invalid")
	if err := writeFollowing(c, followFile{System: true, Shows: map[string]*followed{
		"s":       {Show: item{Id: "s", Type: "Series", Name: "剧", ProviderIds: providerIDs{"Tmdb": "73"}}, Episodes: []episodeState{{ID: "e", Season: 1, Number: 1, New: true}}},
		"ended":   {Show: item{Id: "ended", Status: "Ended", ProviderIds: providerIDs{"Tmdb": "42"}}},
		"unknown": {Show: item{Id: "unknown"}},
	}}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(followPath(c))
	if err != nil {
		t.Fatal(err)
	}
	token := strings.Repeat("a", 32)
	if _, err = networkCommand(command{Kind: "tmdb", Server: c.root.String(), Password: token}); err != nil {
		t.Fatal(err)
	}
	today := time.Now().Format(time.DateOnly)
	tomorrow := time.Now().AddDate(0, 0, 1).Format(time.DateOnly)
	extra := 0
	c.http.Transport = edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "library.invalid":
			if r.URL.Path != "/emby/Shows/Upcoming" || r.Header.Get("X-Emby-Token") != c.token {
				t.Fatal("wrong media request")
			}
			return calendarResponse(200, fmt.Sprintf(`{"Items":[
                {"SeriesId":"s","ParentIndexNumber":1,"IndexNumber":1,"PremiereDate":"%sT00:00:00Z"},
                {"SeriesId":"s","ParentIndexNumber":0,"IndexNumber":99,"PremiereDate":"%s"},
                {"SeriesId":"s","ParentIndexNumber":1,"IndexNumber":3,"PremiereDate":"bad date"},
                {"SeriesId":"other","ParentIndexNumber":1,"IndexNumber":5,"PremiereDate":"%s"}]}`, today, today, tomorrow)), nil
		case "api.themoviedb.org":
			extra++
			if r.URL.Path != "/3/tv/73" || r.URL.Query().Get("api_key") != token || r.Header.Get("X-Emby-Token") != "" || r.Header.Get("X-Emby-Authorization") != "" {
				t.Fatal("wrong external request")
			}
			return calendarResponse(200, fmt.Sprintf(`{"id":73,"next_episode_to_air":{"season_number":1,"episode_number":2,"air_date":"%s"},"last_episode_to_air":{"season_number":1,"episode_number":1,"air_date":"%s"}}`, tomorrow, today)), nil
		default:
			t.Fatal("unexpected host")
			return nil, nil
		}
	})
	v, err := c.airCalendar(command{})
	if err != nil || extra != 0 || len(v.Items) != 2 || !v.Items[0].Available || v.Items[0].Status != "已入库" || v.Items[0].Time != "" || v.Items[1].Status != "缺少剧集编号" {
		t.Fatalf("local: %+v %v", v, err)
	}
	one, err := c.airCalendar(command{ID: "unknown", Kind: "online"})
	if err != nil || extra != 0 || len(one.Items) != 1 || one.Items[0].ShowID != "unknown" {
		t.Fatalf("single show fetched unrelated titles: %+v %v", one, err)
	}
	for _, kind := range []string{"online", "library", "online"} {
		v, err = c.airCalendar(command{Kind: kind})
		if err != nil || extra != 1 || !v.External || len(v.Items) != 3 || v.Items[0].Provider != "媒体库" {
			t.Fatalf("online: %+v %v", v, err)
		}
		ep := v.Items[1]
		if ep.Episode != "S01E02" || ep.Date != tomorrow || ep.Provider != "TMDB" || ep.Status != "预计播出" || ep.Available || ep.Time != "" {
			t.Fatal(ep)
		}
	}
	after, err := os.ReadFile(followPath(c))
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("calendar changed follow file")
	}
}

func TestAirScheduleClockAndIdentity(t *testing.T) {
	now := time.Date(2026, 12, 31, 19, 30, 0, 0, time.FixedZone("local", 8*3600))
	for _, x := range []struct{ date, clock, status string }{
		{"2026-12-31", "19:31", "预计播出"}, {"2026-12-31", "19:30", "待入库"},
		{"2026-12-31", "", "今日预计播出"}, {"2026-12-30", "", "待入库"}, {"2027-01-01", "", "预计播出"},
	} {
		got := airEpisode{1, 1, x.date, x.clock, "source"}.entry(&followed{}, now)
		if got.Status != x.status || (x.date == "2027-01-01" && !strings.HasPrefix(got.Day, "明天")) {
			t.Fatal(got)
		}
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	c := discoveryClient(t, "https://library.invalid")
	stamp := "2026-12-31T21:30:00+00:00"
	loc := "https://api.tvmaze.com/shows/8"
	c.http.Transport = edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("X-Emby-Token") != "" || r.Header.Get("Authorization") != "" {
			t.Fatal("leaked credentials")
		}
		switch r.URL.Path {
		case "/lookup/shows":
			res := calendarResponse(301, "")
			res.Header.Set("Location", loc)
			return res, nil
		case "/shows/8":
			if r.URL.Host != "api.tvmaze.com" || len(r.URL.Query()["embed[]"]) != 2 {
				t.Fatal(r.URL)
			}
			return calendarResponse(200, fmt.Sprintf(`{"id":8,"externals":{"thetvdb":42},"_embedded":{"nextepisode":{"season":1,"number":2,"airdate":"2026-12-31","airtime":"21:30","airstamp":"%s"},"previousepisode":{"season":1,"number":1,"airdate":"2026-12-30","airtime":"","airstamp":"2026-12-30T00:00:00Z"}}}`, stamp)), nil
		case "/3/tv/73":
			return calendarResponse(200, `{"id":71,"next_episode_to_air":{"season_number":2,"episode_number":7,"air_date":"2026-07-01"}}`), nil
		default:
			t.Fatal("unexpected request")
			return nil, nil
		}
	})
	rows, err := c.mazeAir(t.Context(), providerIDs{"Tvdb": "42"})
	instant, _ := time.Parse(time.RFC3339, stamp)
	if err != nil || len(rows) != 2 || rows[0].date != instant.Local().Format(time.DateOnly) || rows[0].clock != instant.Local().Format("15:04") || rows[1].clock != "" || rows[1].date != "2026-12-30" {
		t.Fatalf("rows %+v %v", rows, err)
	}
	if _, err = c.mazeAir(t.Context(), providerIDs{"Tvdb": "43"}); err == nil {
		t.Fatal("accepted unrelated tvdb id")
	}
	loc = "https://other.invalid/shows/8"
	if _, err = c.mazeAir(t.Context(), providerIDs{"Tvdb": "42"}); err == nil {
		t.Fatal("followed foreign redirect")
	}
	if _, err = c.tmdbAir(t.Context(), "73", "key"); err == nil {
		t.Fatal("accepted unrelated tmdb id")
	}
}
