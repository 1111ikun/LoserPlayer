package main

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPublicCalendarWeekAndExactMapping(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	c := discoveryClient(t, "https://library.invalid")
	if err := writeFollowing(c, followFile{Shows: map[string]*followed{
		"a": {Show: item{Id: "a", Name: "公开番剧", Type: "Series"}, Episodes: []episodeState{{ID: "ep", Season: 1, Number: 1}}},
		"b": {Show: item{Id: "b", Name: "本地剧名", Type: "Series", ProviderIds: providerIDs{"Tmdb": "1396"}}},
		"c": {Show: item{Id: "c", Name: "收藏动画", Type: "Series"}},
	}}); err != nil {
		t.Fatal(err)
	}
	var week, external atomic.Int32
	next := time.Now().AddDate(0, 0, 1)
	stamp := time.Date(next.Year(), next.Month(), next.Day(), 12, 30, 0, 0, next.Location())
	c.http.Transport = edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "library.invalid" {
			return calendarResponse(200, `{"Items":[]}`), nil
		}
		external.Add(1)
		if r.Header.Get("X-Emby-Token") != "" || r.Header.Get("X-Emby-Authorization") != "" || r.Header.Get("Authorization") != "" || r.URL.Query().Has("q") || r.URL.Query().Has("keyword") {
			t.Error("sent library data")
		}
		switch r.URL.Path {
		case "/pgc/web/timeline":
			week.Add(1)
			if r.URL.Query().Get("types") == "4" {
				return calendarResponse(200, fmt.Sprintf(`{"code":0,"result":[{"episodes":[{"title":"公开番剧","season_id":20,"pub_index":"第2话","pub_time":"12:30","pub_ts":%d},{"title":"公开番剧","season_id":20,"pub_index":"第3话","delay":1,"pub_time":"12:30","pub_ts":%d}]}]}`, stamp.Unix(), stamp.Unix())), nil
			}
			if r.URL.Query().Get("types") == "5" {
				return calendarResponse(200, `{"code":0,"result":[{"episodes":[{"title":"本地剧名","season_id":40,"pub_index":"第2话","delay":1}]}]}`), nil
			}
			return calendarResponse(200, `{"code":0,"result":[]}`), nil
		case "/calendar":
			week.Add(1)
			return calendarResponse(200, `[{"weekday":{"id":3},"items":[{"id":52,"name_cn":"收藏动画","air_date":"2020-01-01"}]}]`), nil
		case "/v0/episodes":
			return calendarResponse(200, `{"data":[{"subject_id":55,"type":0,"ep":3,"airdate":"2027-01-02"}]}`), nil
		case "/shows/169":
			return calendarResponse(200, fmt.Sprintf(`{"id":169,"_embedded":{"nextepisode":{"season":2,"number":1,"airdate":"%s"}}}`, next.Format(time.DateOnly))), nil
		default:
			t.Errorf("unexpected external endpoint %s", r.URL)
			return calendarResponse(404, ""), nil
		}
	})
	if _, e := c.airCalendar(command{Kind: "cached"}); e != nil || external.Load() != 0 {
		t.Fatal("cache hit made an external request", e)
	}
	for _, kind := range []string{"auto", "auto", "cached"} {
		v, err := c.airCalendar(command{Kind: kind})
		if err != nil || len(v.Items) != 3 || len(v.Week) != 7 || v.Week[1].Count != 2 || v.Week[1].Label != "明天" || v.Week[1].Date != next.Format(time.DateOnly) {
			t.Fatalf("%+v %v", v, err)
		}
		byID := map[string]airEntry{}
		for _, e := range v.Items {
			byID[e.ShowID] = e
		}
		if byID["a"].Time != "12:30" || byID["a"].Episode != "S01E02" || byID["b"].Provider != "TVmaze" || byID["b"].Time != "" || byID["c"].Date != "" || byID["c"].Day != "每周三" {
			t.Fatal(v.Items)
		}
		if v.Posters["a"].Label != "明天 12:30" || v.Posters["a"].Episode != "S01E02" ||
			v.Posters["b"].Label != "明天播出" || v.Posters["c"].Label != "每周三" {
			t.Fatal(v.Posters)
		}
	}
	if week.Load() != 4 || external.Load() != 6 {
		t.Fatal("weekly feed and lookups not shared", week.Load(), external.Load())
	}
	c.weekly(c.ctx, true)
	if week.Load() != 4 {
		t.Fatal("refresh ignored cooldown")
	}
	c.week.checked = time.Now().Add(-2 * time.Minute)
	c.weekly(c.ctx, true)
	if week.Load() != 8 {
		t.Fatal("refresh did not update program guide")
	}
}

func TestPublicTitleAndSeasonMatching(t *testing.T) {
	for _, row := range []struct {
		title, query string
		season       int
		want         bool
	}{
		{"星海 第二季", "星海", 2, true}, {"星海 第二季", "星海", 1, false},
		{"星海", "星海", 2, false}, {"星海", "星海：归来", 1, false},
		{"Story Season 2", "STORY", 2, true}, {"同名 第二季", "同名 第三季", 1, false},
	} {
		if titleMatches(row.title, row.query, row.season) != row.want {
			t.Fatal(row)
		}
	}
	if regularNumber("SP1") != 0 || regularNumber("第1-3话") != 0 || regularNumber("第108话") != 108 {
		t.Error("episode parser")
	}
	if a, _ := matchWeek(&followed{Show: item{Name: "重名"}}, []weeklyTitle{{Title: "重名", SeasonID: 1}, {Title: "重名", SeasonID: 2}}); a != nil {
		t.Fatal("ambiguous weekly match")
	}
}

func TestPublicCommentsFallbackManualSelectionAndScope(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	c := discoveryClient(t, "https://library.invalid")
	var calls, comments atomic.Int32
	c.http.Transport = edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.URL.Host == "library.invalid" {
			if strings.HasSuffix(r.URL.Path, "/raw") {
				return calendarResponse(200, "<i/>"), nil
			}
			return calendarResponse(200, `{"Id":"ep","Type":"Episode","SeriesName":"冰菓","ParentIndexNumber":1,"IndexNumber":1}`), nil
		}
		if r.Method != "GET" || r.Header.Get("X-Emby-Token") != "" || r.Header.Get("X-Emby-Authorization") != "" || r.Header.Get("Authorization") != "" || r.URL.Query().Has("keyword") {
			t.Error("external request disclosed library data")
		}
		switch r.URL.Path {
		case "/pgc/review/user":
			if r.URL.Query().Get("media_id") != "3398" {
				t.Error(r.URL)
			}
			return calendarResponse(200, `{"code":0,"result":{"media":{"media_id":3398,"season_id":88}}}`), nil
		case "/pgc/view/web/season":
			return calendarResponse(200, `{"code":0,"result":{"media_id":3398,"season_id":88,"title":"冰菓","episodes":[{"title":"SP1","cid":100},{"title":"1","cid":110,"rights":{"allow_dm":1}},{"title":"2","cid":120,"rights":{"allow_dm":0}},{"title":"3","cid":130,"rights":{"area_limit":1}},{"title":"4","cid":140,"rights":{"allow_dm":1}}]}}`), nil
		case "/110.xml", "/140.xml":
			comments.Add(1)
			return calendarResponse(200, `<i><d p="3,1,25,9988">测试</d></i>`), nil
		case "/calendar", "/pgc/web/timeline":
			return calendarResponse(200, `{"result":[]}`), nil
		default:
			t.Error("unexpected address", r.URL)
			return calendarResponse(404, ""), nil
		}
	})
	load := func(kind, source string) danmuView {
		v, err := c.danmaku(command{Kind: kind, ID: "ep", Source: source})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if load("auto", "").Enabled || calls.Load() != 0 {
		t.Fatal("unexpected opt-in")
	}
	v := load("enable", "")
	if len(v.Lines) != 1 || v.Origin != "哔哩哔哩" || v.Custom || comments.Load() != 1 {
		t.Fatal(v)
	}
	if len(load("auto", "").Lines) != 1 || comments.Load() != 1 {
		t.Fatal("reload on cache hit")
	}
	v = load("search", "")
	if len(v.Choices) == 0 {
		t.Fatal(v)
	}
	v = load("select", "md:3398")
	if len(v.Choices) != 2 || v.Choices[1].ID != "cid:140" {
		t.Fatal(v)
	}
	if len(load("select", "cid:130").Lines) > 0 || comments.Load() != 1 {
		t.Fatal("did not respect source restrictions")
	}
	if len(load("select", "cid:140").Lines) != 1 || comments.Load() != 2 {
		t.Fatal("manual switch")
	}
	load("off", "")
	if load("auto", "").Enabled {
		t.Fatal("still enabled after turning off")
	}
}

func TestPublicCommentsDeflate(t *testing.T) {
	xml := []byte(`<i><d p="5.201,5,25,65333">测试</d></i>`)
	var def, z bytes.Buffer
	w, _ := flate.NewWriter(&def, flate.BestSpeed)
	w.Write(xml)
	w.Close()
	zw := zlib.NewWriter(&z)
	zw.Write(xml)
	zw.Close()
	for _, raw := range [][]byte{xml, def.Bytes(), z.Bytes()} {
		rows, e := publicXML(raw)
		if e != nil || len(rows) != 1 || rows[0].At != 5201 {
			t.Fatal(rows, e)
		}
	}
	if _, err := publicXML([]byte{0, 5, 2}); err == nil {
		t.Fatal("malformed data")
	}
}
