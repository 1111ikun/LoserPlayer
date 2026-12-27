package main

import (
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPublicDirectoryUsesTitlesAndTmdbEvenInManualSearch(t *testing.T) {
	c := discoveryClient(t, "https://library.invalid")
	c.week.until = time.Now().Add(time.Hour)
	c.http.Transport = edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
		t.Fatal("a local query left the device")
		return nil, nil
	})
	for _, it := range []item{
		{Type: "Episode", SeriesName: "三国演义 (1994)", ParentIndexNumber: 1, IndexNumber: 1},
		{Type: "Video", Name: "三国演义.S01E01.1080p.strm"},
		{Type: "Episode", Name: "三国演义 S01E01.strm", ParentIndexNumber: 1, IndexNumber: 1},
	} {
		options, ok := c.publicChoices(t.Context(), it, "", false)
		if !ok || options[0].ID != "ss:33626" {
			t.Fatal(it.Name, options)
		}
	}
	if commentTitles().byID["md:28229055"] != commentTitles().byID["ss:33626"] {
		t.Fatal("same work offered twice")
	}
	it := item{Type: "Episode", SeriesName: "三国演义", ParentIndexNumber: 2, IndexNumber: 1}
	if _, ok := c.publicChoices(t.Context(), it, "", false); ok {
		t.Fatal("second season aligned with first")
	}
	if choices, ok := c.publicChoices(t.Context(), it, "三国", true); ok || !slices.ContainsFunc(choices, func(v danmuChoice) bool { return v.ID == "ss:33626" }) {
		t.Fatal(choices)
	}
	if choices, _ := c.publicChoices(t.Context(), item{Type: "Movie"}, "三国演义", true); slices.ContainsFunc(choices, func(v danmuChoice) bool { return v.ID == "ss:33626" }) {
		t.Fatal("movie matched to series")
	}
	for key := range seriesIndex().Media {
		if !strings.HasPrefix(key, "movie") {
			continue
		}
		film := item{Type: "Movie", Name: "自定义译名", ProviderIds: providerIDs{"Tmdb": key[5:]}}
		for _, q := range []string{"", film.Name} {
			choices, ok := c.publicChoices(t.Context(), film, q, true)
			if ok || len(choices) == 0 {
				t.Fatal("lost TMDB mapping")
			}
		}
		return
	}
	t.Fatal("empty movie mappings")
}

func TestDanmuCodeAndEpisodeNumbers(t *testing.T) {
	for s, want := range map[string]string{
		"https://www.bilibili.com/bangumi/play/ep300?tracking=example": "ep:300",
		"https://www.bilibili.com/bangumi/media/md123/":                "md:123", "ss56": "ss:56",
		"http://127.0.0.1/bangumi/play/ss123": "", "https://www.bilibili.com@evil.invalid/bangumi/play/ss1": "",
		"https://www.bilibili.com.evil.invalid/bangumi/play/ss1": "", "cid:4": "", "ss0": "", "ss2/../../": ""} {
		if got := publicCode(s); got != want {
			t.Errorf("%s -> %q", s, got)
		}
	}
	for s, n := range map[string]int{"第 １ 期": 1, "第2期": 2, "第2期上": 0, "第1-2集": 0, "SP 1": 0, "预告": 0, "第02話": 2} {
		if got := regularNumber(s); got != n {
			t.Errorf("%s -> %d", s, got)
		}
	}
}

func TestTypedPublicSearchCanWorkWithoutPlaybackServer(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	c := discoveryClient(t, "https://library.invalid")
	c.http.Transport = edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
		t.Fatal("typed query made a network request", r.URL.Host)
		return nil, nil
	})
	for _, query := range []string{"三国演义", "https://www.bilibili.com/bangumi/play/ss33626?from=test"} {
		v, err := c.danmaku(command{ID: "ep", Kind: "search", Text: query})
		if err != nil || len(v.Choices) == 0 || v.Choices[0].ID != "ss:33626" || len(v.Lines) > 0 {
			t.Fatal(v, err)
		}
	}
}

func TestPublicAutomaticMatchRequiresCompatibleRuntime(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	c := discoveryClient(t, "https://library.invalid")
	c.http.Transport = edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/emby/api/danmu/ep/raw":
			return calendarResponse(404, ""), nil
		case "/emby/Users/1/Items/ep":
			return calendarResponse(200, `{"Type":"Episode","Id":"ep","SeriesName":"三国演义","ParentIndexNumber":1,"IndexNumber":1,"RunTimeTicks":6000000000}`), nil
		case "/pgc/view/web/season":
			return calendarResponse(200, `{"result":{"season_id":33626,"title":"三国演义","episodes":[{"cid":990,"title":"1","duration":2700000}]}}`), nil
		}
		t.Fatal("an incompatible edit must not download comments", r.URL)
		return nil, nil
	})
	v, err := c.danmaku(command{ID: "ep", Kind: "enable"})
	if err != nil || len(v.Lines) > 0 || len(v.Choices) == 0 || v.Choices[0].ID != "cid:990" || !strings.Contains(v.Choices[0].Label, "45:00") || !strings.Contains(v.Note, "片长") {
		t.Fatal(v, err)
	}
}

func TestPublicDanmuManualBindingOnlyForSameSeasonAndValidEpisodes(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	c := discoveryClient(t, "https://library.invalid")
	c.week.until = time.Now().Add(time.Hour)
	var body string
	season := 1
	c.http.Transport = edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "library.invalid" {
			if strings.HasSuffix(r.URL.Path, "/raw") {
				return calendarResponse(404, ""), nil
			}
			if strings.HasSuffix(r.URL.Path, "/show") {
				return calendarResponse(200, `{"Id":"show","Type":"Series","Name":"译名无匹配"}`), nil
			}
			id := strings.TrimPrefix(r.URL.Path, "/emby/Users/1/Items/")
			return calendarResponse(200, fmt.Sprintf(`{"Id":"%s","SeriesId":"show","SeriesName":"译名无匹配","Type":"Episode","IndexNumber":%s,"ParentIndexNumber":%d,"MediaSources":[{"Path":"sensitive.strm","DirectStreamUrl":"https://private.invalid/?token=value"}]}`, id, id, season)), nil
		}
		if r.Header.Get("X-Emby-Token") != "" || r.Header.Get("Authorization") != "" || strings.Contains(r.URL.String(), "private") || strings.Contains(r.URL.String(), "strm") {
			t.Fatal("library leak")
		}
		switch r.URL.Path {
		case "/pgc/view/web/season":
			if r.URL.RawQuery != "season_id=95" && r.URL.RawQuery != "ep_id=34" && r.URL.RawQuery != "ep_id=999" {
				t.Fatal("URL parameters or invalid ID sent", r.URL)
			}
			return calendarResponse(200, `{"result":{"season_id":95,"type":7,"title":"公开作品","episodes":[{"id":34,"title":"第1期","cid":11},{"id":35,"title":"第2期","cid":12},{"id":36,"title":"第3期","cid":13,"rights":{"allow_dm":0}}]}}`), nil
		case "/11.xml", "/12.xml":
			body = r.URL.Path
			return calendarResponse(200, `<i><d p="1,1,25,255">测试</d></i>`), nil
		default:
			t.Fatal("unexpected request")
			return nil, nil
		}
	})
	get := func(id, kind, source string) danmuView {
		v, e := c.danmaku(command{ID: id, Kind: kind, Source: source})
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	if len(get("1", "select", "ep:34").Choices) != 1 || len(get("1", "select", "ep:999").Choices) > 0 {
		t.Fatal("direct episode not validated")
	}
	if len(get("1", "select", "ss:95").Choices) != 2 || len(get("1", "select", "cid:13").Lines) != 0 {
		t.Fatal("episode permissions ignored")
	}
	if len(get("1", "select", "cid:11").Lines) != 1 || body != "/11.xml" {
		t.Fatal("manual selection")
	}
	if len(get("2", "auto", "").Lines) != 1 || body != "/12.xml" {
		t.Fatal("selection lost on next episode")
	}
	season = 2
	if len(get("4", "auto", "").Lines) != 0 {
		t.Fatal("selection leaked to second season")
	}
	get("1", "off", "")
	if c.danmu.manual.source != "" {
		t.Fatal("binding persisted after disabling")
	}
}

func TestCustomMatchNeverUsesStrmPathAndRetriesOriginalTitle(t *testing.T) {
	c := discoveryClient(t, "https://library.invalid")
	c.http.Transport = edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "library.invalid" {
			switch r.URL.Path {
			case "/emby/Users/1/Items/ep":
				return calendarResponse(200, `{"Type":"Episode","Id":"ep","SeriesId":"parent","SeriesName":"译名 S02E04.strm","Name":"剧透","OriginalTitle":"Spoiler","ParentIndexNumber":2,"IndexNumber":4,"ProviderIds":{"Tmdb":999},"MediaSources":[{"Name":"private.strm","DirectStreamUrl":"https://private.invalid/?token=private"}]}`), nil
			case "/emby/Users/1/Items/parent":
				return calendarResponse(200, `{"Type":"Series","Id":"parent","OriginalTitle":"Original Title","Name":"译名","ProviderIds":{"Tmdb":42},"Genres":["动画"]}`), nil
			default:
				t.Fatal("unexpected library request")
			}
		}
		if r.Header.Get("X-Emby-Token") != "" || r.URL.Host != "comments.invalid" {
			t.Fatal("incorrect destination")
		}
		if r.URL.Path == "/match" {
			b, _ := io.ReadAll(r.Body)
			if string(b) != `{"fileName":"译名 S02E04"}` {
				t.Fatalf("custom match %s", b)
			}
			return calendarResponse(200, `{"matches":[]}`), nil
		}
		if r.URL.Path == "/search/anime" && r.URL.Query().Get("keyword") == "译名" {
			return calendarResponse(404, ""), nil
		}
		if r.URL.Path != "/search/episodes" || r.URL.Query().Get("episode") != "4" {
			t.Fatal("lost episode number")
		}
		switch r.URL.Query().Get("anime") {
		case "译名":
			return calendarResponse(200, `{"animes":[]}`), nil
		case "Original Title":
			return calendarResponse(200, `{"animes":[{"animeTitle":"Original Title","episodes":[{"episodeId":8}]}]}`), nil
		default:
			t.Fatal("unknown keyword")
			return nil, nil
		}
	})
	q := command{ID: "ep", Kind: "auto"}
	it, err := c.dmItem(t.Context(), q, true)
	if err != nil || it.OriginalTitle != "Original Title" || it.ProviderIds["Tmdb"] != "42" || len(it.Genres) != 1 || it.Genres[0] != "动画" {
		t.Fatal("missing series metadata", err)
	}
	var v danmuView
	err = c.customComments(t.Context(), q, dmProvider{Base: "https://comments.invalid"}, it, true, &v)
	if len(v.Lines) != 0 || err != nil || len(v.Choices) != 1 || v.Choices[0].ID != "8" {
		t.Fatal(v, err)
	}
}
