package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestDanmuRoutingByWork(t *testing.T) {
	external := dmProvider{Base: "https://example.invalid/api/v2"}
	official := dmProvider{Base: "https://api.dandanplay.net/api/v2"}
	for _, tc := range []struct {
		kind                     string
		season, ep               int
		file, compatible, signed string
	}{
		{"Movie", 0, 0, "示例", "movie", ""},
		{"Episode", 1, 3, "示例 S01E03", "3", "3"},
		{"Episode", 2, 150, "示例 S02E150", "150", "150"},
		{"Episode", 0, 1, "示例 S00E01", "1", "S1"},
	} {
		it := item{Type: tc.kind, ProductionYear: 2023, ParentIndexNumber: tc.season, IndexNumber: tc.ep, ProviderIds: providerIDs{"Tmdb": "42"}}
		files := dmFilenames(it, "示例")
		if len(files) == 0 || files[0] != tc.file {
			t.Fatal(tc, files)
		}
		alt := dmEpisodeArgs(external, it, "示例", false)
		if alt.Get("episode") != tc.compatible || alt.Has("tmdbId") || alt.Has("tmdbIdType") {
			t.Fatal(alt)
		}
		args := dmEpisodeArgs(official, it, "示例", false)
		if args.Get("tmdbId") != "42" || args.Get("tmdbIdType") != map[string]string{"Movie": "1", "Episode": "0"}[tc.kind] || args.Get("episode") != tc.signed || tc.kind == "Movie" && args.Has("episode") {
			t.Fatal(args)
		}
		manual := dmEpisodeArgs(official, it, "新片名", true)
		if len(manual) != 1 || manual.Get("anime") != "新片名" {
			t.Fatal(manual)
		}
	}
	c := discoveryClient(t, "https://library.invalid")
	c.http.Transport = edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/v2/match":
			body, _ := io.ReadAll(r.Body)
			if string(body) != `{"fileName":"示例","matchMode":"fileNameOnly"}` {
				t.Error(string(body))
			}
			return calendarResponse(200, `{"matches":[]}`), nil
		case "/api/v2/search/episodes":
			q := r.URL.Query()
			if q.Get("v2") != "true" || q.Get("tmdbId") != "42" || q.Get("tmdbIdType") != "1" || q.Has("episode") {
				t.Error(q)
			}
			return calendarResponse(200, `{"animes":[{"animeTitle":"示例","type":"tmdbmovie","episodes":[{"episodeId":8}]}]}`), nil
		case "/api/v2/comment/8":
			if r.URL.Query().Has("duration") {
				t.Error("nonstandard option for official host")
			}
			return calendarResponse(200, dmTestLines), nil
		default:
			t.Error("unexpected route", r.URL.Path)
			return calendarResponse(403, ""), nil
		}
	})
	var v danmuView
	err := c.customComments(t.Context(), command{Kind: "auto"}, official, item{Type: "Movie", Name: "示例", ProductionYear: 2023, ProviderIds: providerIDs{"Tmdb": "42"}, RunTimeTicks: 75000000000}, false, &v)
	if err != nil || len(v.Lines) != 1 {
		t.Fatal(err, v)
	}
}

const dmTestLines = `{"success":true,"comments":[{"p":"1,1,123,user","m":"命中"}]}`

func TestDanmuMovieRetry(t *testing.T) {
	for _, tc := range []struct {
		cause    string
		status   int
		response string
	}{
		{"expired", 404, "gone"},
		{"empty", 200, `{"comments":[]}`},
		{"filtered", 200, `{"comments":[{"p":"0,7,123,user","m":"bad"}]}`},
		{"invalid", 200, "<html>error</html>"},
		{"wrong cut", 200, `{"videoDuration":"2700","comments":[{"p":"0,1,123,user","m":"wrong"}]}`},
		{"timeout", 0, ""},
	} {
		t.Run(tc.cause, func(t *testing.T) {
			c := discoveryClient(t, "https://library.invalid")
			var calls []string
			c.http.Transport = edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
				path := strings.TrimPrefix(r.URL.Path, "/api/v2")
				calls = append(calls, path)
				switch path {
				case "/match":
					body, _ := io.ReadAll(r.Body)
					if string(body) != `{"fileName":"流浪地球"}` {
						t.Error(string(body))
					}
					return calendarResponse(200, `{"isMatched":true,"matches":[{"episodeId":1,"animeTitle":"流浪地球(2019)【电影】"}]}`), nil
				case "/comment/1":
					if r.URL.Query().Get("duration") != "true" {
						t.Error("missing duration")
					}
					if tc.status == 0 {
						return nil, context.DeadlineExceeded
					}
					return calendarResponse(tc.status, tc.response), nil
				case "/search/episodes":
					if q := r.URL.Query(); q.Get("anime") != "流浪地球" || q.Get("episode") != "movie" || len(q) != 2 {
						t.Error(q)
					}
					return calendarResponse(200, `{"animes":[
					 {"animeTitle":"流浪地球(2019)","type":"tvseries","episodes":[{"episodeId":2,"episodeTitle":"第1话"}]},
					 {"animeTitle":"流浪地球(2024)","type":"movie","episodes":[{"episodeId":3}]},
					 {"animeTitle":"流浪地球(2019)","typeDescription":"电影","episodes":[{"episodeId":1},{"episodeId":4,"episodeTitle":"预告片"},{"episodeId":5,"episodeTitle":"正片"}]}]}`), nil
				case "/comment/5":
					return calendarResponse(200, dmTestLines), nil
				default:
					t.Error("wrong edition or retry", path)
					return calendarResponse(403, ""), nil
				}
			})
			it := item{Type: "Movie", Name: "流浪地球.strm", ProductionYear: 2019, RunTimeTicks: 75000000000, ProviderIds: providerIDs{"Tmdb": "42"}}
			var v danmuView
			s := customSource("https://example.invalid/api/v2", "测试")
			err := c.customComments(t.Context(), command{Kind: "auto"}, s, it, false, &v)
			if err != nil || len(v.Lines) != 1 || len(v.Choices) > 0 || v.Lines[0].Text != "命中" || !slices.Equal(calls, []string{"/match", "/comment/1", "/search/episodes", "/comment/5"}) {
				t.Fatal(err, v, calls)
			}
		})
	}
}

func TestDanmuAnimationDetailFallback(t *testing.T) {
	c := discoveryClient(t, "https://library.invalid")
	var matches []string
	c.http.Transport = edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/match":
			body, _ := io.ReadAll(r.Body)
			matches = append(matches, string(body))
			return calendarResponse(200, `{"isMatched":true,"matches":[{"episodeId":1,"animeTitle":"斗罗大陆(2018)【电视剧】","episodeTitle":"第15集"}]}`), nil
		case "/search/episodes":
			if q := r.URL.Query(); q.Get("anime") != "斗罗大陆" || q.Get("episode") != "15" {
				t.Error(q)
			}
			return calendarResponse(200, `{"animes":[]}`), nil
		case "/search/anime":
			if len(matches) != 2 || r.URL.Query().Get("keyword") != "斗罗大陆" {
				t.Error(matches)
			}
			return calendarResponse(200, `{"animes":[{"animeId":101,"animeTitle":"斗罗大陆(2021)【电视剧】"},{"animeId":102,"animeTitle":"斗罗大陆(2018)【动漫】"},{"animeId":103,"animeTitle":"斗罗大陆(2018)【动漫】"}]}`), nil
		case "/bangumi/102":
			return calendarResponse(200, `{"bangumi":{"animeId":404,"episodes":[{"episodeId":7,"episodeTitle":"第15话"}]}}`), nil
		case "/bangumi/103":
			return calendarResponse(200, `{"bangumi":{"episodes":[{"episodeId":11,"episodeTitle":"第14话"},{"episodeId":12,"episodeTitle":"第15话"}]}}`), nil
		case "/comment/12":
			return calendarResponse(200, dmTestLines), nil
		default:
			t.Error("unexpected request", r.URL.Path)
			return calendarResponse(403, ""), nil
		}
	})
	var v danmuView
	it := item{Type: "Episode", SeriesName: "斗罗大陆", ProductionYear: 2018, ParentIndexNumber: 1, IndexNumber: 15, Genres: []string{"Animation"}}
	err := c.customComments(t.Context(), command{Kind: "auto"}, dmProvider{Base: "https://example.invalid"}, it, false, &v)
	if err != nil || len(v.Lines) != 1 || len(v.Choices) > 0 || !slices.Equal(matches, []string{`{"fileName":"斗罗大陆 S01E15"}`, `{"fileName":"斗罗大陆 (2018) S01E15"}`}) {
		t.Fatal(err, v, matches)
	}
}

func TestDanmuRetriesBounded(t *testing.T) {
	for _, tc := range []struct {
		mode  string
		count int
	}{
		{"max", 5}, {"manual", 1}, {"cancel", 1}, {"api-error", 1}, {"api-error-on-download", 2}, {"forbidden", 1}, {"rate-limit", 1}, {"ambiguous", 3},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			c := discoveryClient(t, "https://library.invalid")
			count := 0
			c.http.Transport = edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
				count++
				switch tc.mode {
				case "forbidden":
					return calendarResponse(403, ""), nil
				case "rate-limit":
					return calendarResponse(429, ""), nil
				case "api-error":
					return calendarResponse(200, `{"success":false,"errorCode":1003,"errorMessage":"`+strings.Repeat("p", 9000)+`"}`), nil
				case "api-error-on-download":
					if count == 1 {
						return calendarResponse(200, `{"isMatched":true,"matches":[{"episodeId":100}]}`), nil
					}
					return calendarResponse(200, `{"comments":null,"success":false,"errorCode":"429"}`), nil
				case "cancel":
					stop()
					return nil, context.Canceled
				case "manual":
					if r.URL.Path != "/comment/22" {
						t.Error(r.URL.Path)
					}
					return calendarResponse(200, `{"comments":[]}`), nil
				}
				switch r.URL.Path {
				case "/match":
					return calendarResponse(200, `{"matches":[]}`), nil
				case "/search/episodes":
					if tc.mode == "ambiguous" {
						return calendarResponse(200, `{"animes":[{"animeTitle":"动画(2020)","episodes":[{"episodeId":1,"episodeTitle":"第1集"}]},{"animeTitle":"动画(2022)","episodes":[{"episodeId":2,"episodeTitle":"第1集"}]}]}`), nil
					}
					return calendarResponse(200, `{"animes":[{"animeTitle":"动画","episodes":[{"episodeId":1,"episodeNumber":1},{"episodeId":2,"episodeNumber":"1"},{"episodeId":3,"episodeTitle":"第1话"},{"episodeId":4,"episodeNumber":"1"}]}]}`), nil
				case "/search/anime":
					return calendarResponse(200, `{"animes":[]}`), nil
				case "/comment/1", "/comment/2", "/comment/3":
					if tc.mode == "ambiguous" {
						t.Error("ambiguous edition loaded")
					}
					return calendarResponse(200, `{"comments":[]}`), nil
				default:
					t.Error("unexpected request", r.URL.Path)
					return calendarResponse(403, ""), nil
				}
			})
			var v danmuView
			it := item{Type: "Episode", SeriesName: "动画", ParentIndexNumber: 1, IndexNumber: 1}
			q := command{Kind: "auto"}
			if tc.mode == "manual" {
				q = command{Kind: "select", Source: "22"}
			}
			err := c.customComments(ctx, q, dmProvider{Base: "https://example.invalid"}, it, false, &v)
			if count != tc.count || len(v.Lines) != 0 {
				t.Fatal(count, err, v)
			}
			switch tc.mode {
			case "manual":
				if err != nil || len(v.Choices) != 0 {
					t.Fatal(err, v)
				}
			case "max", "ambiguous":
				if err != nil || len(v.Choices) < 2 {
					t.Fatal(err, v)
				}
			case "cancel":
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			default:
				if !dmStop(err) {
					t.Fatal("expected service error", err)
				}
			}
		})
	}
}

func TestDanmuSpecialsAndTypes(t *testing.T) {
	for _, tc := range []struct {
		kind                   string
		season                 int
		title, tag, label, num string
		ok                     bool
	}{
		{"Movie", 0, "作品", "jpmovie", "正片", "", true},
		{"Movie", 0, "作品", "movie", "预告片", "", false},
		{"Movie", 0, "作品", "tmdbtv", "第1集", "", false},
		{"Movie", 0, "作品【动漫】", "", "第1话", "", false},
		{"Movie", 0, "作品【动漫】", "", "剧场版", "", true},
		{"Episode", 1, "作品", "movie", "第1话", "", false},
		{"Episode", 1, "作品", "tvseries", "剧场版", "", false},
		{"Episode", 1, "作品", "tvseries", "SP1", "", false},
		{"Episode", 1, "作品", "tvseries", "第1期 开场", "", true},
		{"Episode", 1, "作品", "tvseries", "第01話 开场", "", true},
		{"Episode", 1, "作品", "web", "01", "", true},
		{"Episode", 1, "作品", "web", "开场", "S1", false},
		{"Episode", 2, "作品 第2季（日语版）", "web", "【站】S02E01 开场", "", true},
		{"Episode", 2, "作品 第2季", "web", "【站】S01E01 开场", "", false},
		{"Episode", 0, "作品", "web", "第1话", "", false},
		{"Episode", 0, "作品", "web", "S1", "", true},
		{"Episode", 0, "作品", "web", "开场", "S1", true},
		{"Episode", 0, "作品", "tvspecial", "特别篇", "1", true},
		{"Episode", 0, "作品 OVA", "ova", "OVA 01", "", true},
		{"Episode", 0, "作品", "web", "SP2", "", false},
	} {
		it := item{Type: tc.kind, ParentIndexNumber: tc.season, IndexNumber: 1}
		num, _ := json.Marshal(tc.num)
		h := dmHit{AnimeTitle: tc.title, Type: tc.tag, EpisodeTitle: tc.label, EpisodeNumber: num}
		for _, strict := range []bool{false, true} {
			if h.fits(it, "作品", strict) != tc.ok {
				t.Error(tc, strict)
			}
		}
	}
}

func TestDanmuDenseMovieStream(t *testing.T) {
	var data strings.Builder
	data.WriteString(`{"comments":[`)
	for i := 0; i <= 100004; i++ {
		if i > 0 {
			data.WriteByte(',')
		}
		fmt.Fprintf(&data, `{"p":"%d.%03d,1,16777215,user","m":"comment %06d","extra":"abcdefghijklmnop"}`, i*70/1000, i*70%1000, i)
	}
	data.WriteString(`],"success":true,"videoDuration":7001}`)
	if data.Len() <= 6*mib {
		t.Fatal("test data too small")
	}
	if _, err := parseDanmu([]byte(data.String())); !errors.Is(err, errDanmuData) {
		t.Fatal("import limit", err)
	}
	lines, err := decodeDanmu(t.Context(), strings.NewReader(data.String()), 70010000000, 32*mib)
	if err != nil || len(lines) != 12000 {
		t.Fatal(err, len(lines))
	}
	if lines[0].At != 0 || lines[len(lines)-1].At < 7000000 {
		t.Fatal("truncated movie", lines[0], lines[len(lines)-1])
	}
	for _, s := range []string{dmTestLines, `<i><d p="1,1,25,255">消息</d></i>`} {
		if _, err := decodeDanmu(t.Context(), strings.NewReader(s), 0, int64(len(s))-1); !errors.Is(err, errDanmuData) {
			t.Fatal("over limit", err)
		}
		if got, err := decodeDanmu(t.Context(), strings.NewReader(s), 0, int64(len(s))); err != nil || len(got) != 1 {
			t.Fatal(got, err)
		}
	}
	if _, err := parseDanmu([]byte(dmTestLines + "{}")); !errors.Is(err, errDanmuData) {
		t.Fatal("trailing data", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := decodeDanmu(ctx, strings.NewReader(data.String()), 0, 32*mib); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
