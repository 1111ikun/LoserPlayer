package main

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDanmuSourcesUpgradeBoundaries(t *testing.T) {
	db := &networkDB{Danmu: map[string]string{"a": "https://old.invalid/hidden/api/v2"}}
	rows := db.dmProviders("a")
	if len(rows) != 3 || rows[0].Disabled || !rows[1].Disabled || !rows[2].Disabled {
		t.Fatal(rows)
	}
	old := rows[0].ID
	update := func(q command) []dmProvider {
		t.Helper()
		if _, err := db.updateDanmu("a", q); err != nil {
			t.Fatal(err)
		}
		return db.dmProviders("a")
	}
	rows = update(command{Kind: "danmu-add", Text: "我的服务", Password: "https://new.invalid/private/api/v2/match"})
	newID := rows[0].ID
	if newID == old || rows[0].Base != "https://new.invalid/private/api/v2" || db.Danmu["a"] != "" {
		t.Fatal("failed to migrate the old service")
	}
	for _, q := range []command{
		{Kind: "danmu-add", Password: "https://new.invalid/private"},
		{Kind: "danmu-add", Password: "https://another.invalid", Text: "我的服务"},
		{Kind: "danmu-remove", ID: iqSource},
		{Kind: "danmu-edit", ID: biliSource, Password: "https://another.invalid"},
		{Kind: "danmu-edit", ID: old, Password: "https://new.invalid/private"},
		{Kind: "danmu-toggle", ID: "stale"},
	} {
		if _, e := db.updateDanmu("a", q); e == nil {
			t.Fatal("accepted invalid operation", q.Kind)
		}
	}
	original := db
	db = db.clone()
	update(command{Kind: "danmu-toggle", ID: newID})
	rows = update(command{Kind: "danmu-edit", ID: newID, Text: "测试源"})
	if !rows[0].Disabled || rows[0].ID != newID || rows[0].Name != "测试源" || original.dmProviders("a")[0].Disabled {
		t.Fatal(rows)
	}
	rows = update(command{Kind: "danmu-first", ID: newID})
	labels, custom := sourceLabels(rows)
	pub, _ := json.Marshal(labels)
	if !custom || !labels[0].Preferred || labels[1].Preferred || bytes.Contains(pub, []byte("private")) || bytes.Contains(pub, []byte("hidden")) {
		t.Fatal(string(pub))
	}
	rows = update(command{Kind: "danmu-defaults"})
	if len(rows) != 4 || rows[0].ID != biliSource || rows[1].Disabled || !rows[2].Disabled || !rows[3].Disabled {
		t.Fatal(rows)
	}
	rows = update(command{Kind: "danmu-remove", ID: old})
	if len(rows) != 3 || len(db.dmProviders("b")) != 2 {
		t.Fatal(rows)
	}
}

func TestParallelSearchAndSourceScopedSelectors(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	c := discoveryClient(t, "https://library.invalid")
	c.week.until = time.Now().Add(time.Hour)
	configure := func(kind, id, name, addr string) {
		t.Helper()
		reply, err := networkCommand(command{Kind: kind, Server: c.root.String(), ID: id, Text: name, Password: addr})
		data, _ := json.Marshal(reply)
		if err != nil || bytes.Contains(data, []byte("secret")) {
			t.Fatal("invalid configuration", kind, err)
		}
	}
	configure("danmu-add", "", "甲", "https://a.invalid/secret")
	configure("danmu-add", "", "乙", "https://b.invalid/secret")
	configure("danmu-add", "", "故障", "https://bad.invalid/secret")
	var starts atomic.Int32
	ready := make(chan struct{})
	var downloaded atomic.Int32
	c.http.Transport = edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("X-Emby-Token") != "" || r.Header.Get("Authorization") != "" {
			t.Error("sent authorization to comment service")
		}
		if r.URL.Host == "bad.invalid" {
			return calendarResponse(503, ""), nil
		}
		switch r.URL.Path {
		case "/secret/api/v2/search/episodes":
			if starts.Add(1) == 2 {
				close(ready)
			}
			select {
			case <-ready:
			case <-time.After(2 * time.Second):
				t.Error("search was serialized")
			}
			return calendarResponse(200, `{"animes":[{"animeTitle":"两条来源","episodes":[{"episodeId":123,"episodeTitle":"第 1 集"}]}]}`), nil
		case "/secret/api/v2/comment/123":
			downloaded.Add(1)
			return calendarResponse(200, fmt.Sprintf(`{"comments":[{"p":"0,1,1,123","m":%q}]}`, r.URL.Host)), nil
		default:
			t.Error("unexpected request", r.URL.Host, r.URL.Path)
			return calendarResponse(404, ""), nil
		}
	})
	search := command{Kind: "search", ID: "ep", Text: "两条来源"}
	v, e := c.danmaku(search)
	if e != nil || len(v.Choices) != 2 || !strings.HasPrefix(v.Choices[0].Label, "乙") || !strings.HasPrefix(v.Choices[1].Label, "甲") || v.Choices[0].ID == v.Choices[1].ID || !strings.Contains(v.Note, "未响应") {
		t.Fatal(v, e)
	}
	sel := command{Kind: "select", ID: "ep", Source: v.Choices[1].ID}
	d, e := c.danmaku(sel)
	if e != nil || len(d.Lines) != 1 || d.Lines[0].Text != "a.invalid" || d.Origin != "甲" {
		t.Fatal(d, e)
	}
	configure("danmu-toggle", v.Sources[2].ID, "", "")
	d, _ = c.danmaku(sel)
	if len(d.Lines) > 0 || downloaded.Load() != 1 {
		t.Fatal("stale selector used a disabled service")
	}
	v, e = c.danmaku(search)
	if e != nil || starts.Load() != 3 || len(v.Choices) != 1 {
		t.Fatal("queried a disabled service", v, e)
	}
}

func TestParallelDanmuPreferenceAndSingleSource(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	c := discoveryClient(t, "https://library.invalid")
	a := customSource("https://first.invalid/api/v2", "甲")
	b := customSource("https://second.invalid/api/v2", "乙")
	db, _ := loadNetwork()
	db.DanmuSources = map[string][]dmProvider{serverKey(c.root): {a, b}}
	var count atomic.Int32
	second := make(chan struct{})
	c.http.Transport = edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "library.invalid" {
			return calendarResponse(200, `{"Id":"ep","Type":"Movie","Name":"测试"}`), nil
		}
		if strings.HasSuffix(r.URL.Path, "/match") {
			if r.URL.Host == "first.invalid" {
				count.Add(1)
				select {
				case <-second:
				case <-r.Context().Done():
					return nil, r.Context().Err()
				}
			}
			return calendarResponse(200, `{"isMatched":true,"matches":[{"episodeId":51}]}`), nil
		}
		if r.URL.Host == "second.invalid" {
			select {
			case <-second:
			default:
				close(second)
			}
		}
		return calendarResponse(200, `{"comments":[{"p":"1,5,123,1","m":"好看"}]}`), nil
	})
	v, e := c.danmaku(command{Kind: "pick", ID: "ep"})
	if e != nil || len(v.Lines) != 1 || v.Origin != "甲" {
		t.Fatal(v, e)
	}
	v, e = c.danmaku(command{Kind: "pick", ID: "ep", Source: b.ID})
	if e != nil || len(v.Lines) != 1 || v.Origin != "乙" || v.Selected != b.ID || count.Load() != 1 {
		t.Fatal(v, e)
	}
}

func TestSearchWorksThenEpisodes(t *testing.T) {
	c := discoveryClient(t, "https://library.invalid")
	src := customSource("https://custom.invalid/api/v2", "我的弹幕")
	c.http.Transport = edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/v2/search/episodes":
			return calendarResponse(404, ""), nil
		case "/api/v2/search/anime":
			if r.URL.Query().Get("keyword") != "片名" {
				t.Error("missing search term")
			}
			return calendarResponse(200, `{"animes":[{"animeId":12345,"animeTitle":"片名"},{"animeId":"0","animeTitle":"无效"}]}`), nil
		case "/api/v2/bangumi/12345":
			return calendarResponse(200, `{"bangumi":{"animeTitle":"片名","episodes":[{"episodeId":"9007199254740993","episodeTitle":"第 3 集"}]}}`), nil
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			return calendarResponse(404, ""), nil
		}
	})
	for _, legacy := range []bool{false, true} {
		v := danmuView{}
		if e := c.parallelComments(t.Context(), command{Kind: "search", Text: "片名"}, []dmProvider{src}, legacy, &v); e != nil || len(v.Choices) != 1 {
			t.Fatal(v, e)
		}
		id := v.Choices[0].ID
		v = danmuView{}
		if e := c.parallelComments(t.Context(), command{Kind: "select", Source: id}, []dmProvider{src}, legacy, &v); e != nil || len(v.Choices) != 1 || v.Choices[0].ID != "ext:"+src.ID+":9007199254740993" {
			t.Fatal(v, e)
		}
	}
}

func TestIQMatchingSegmentsAndPublicLinks(t *testing.T) {
	c := discoveryClient(t, "https://library.invalid")
	it := item{Type: "Episode", SeriesName: "狂飙", ParentIndexNumber: 1, IndexNumber: 1}
	list, ok := iqChoices(it, "", false)
	if !ok || len(list) != 1 {
		t.Fatal(list)
	}
	it.ParentIndexNumber = 2
	if _, ok := iqChoices(it, "", false); ok {
		t.Fatal("auto-selected a different season")
	}
	it.ParentIndexNumber = 1
	id := strings.TrimPrefix(list[0].ID, "iq:")
	var zipped bytes.Buffer
	w := zlib.NewWriter(&zipped)
	fmt.Fprint(w, `<danmu><code>A00000</code><data><entry><list><bulletInfo><showTime>303</showTime><color>00ff12</color><content>后半段</content></bulletInfo></list></entry></data></danmu>`)
	w.Close()
	c.http.Transport = edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("X-Emby-Token") != "" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected credentials")
		}
		switch r.URL.Host {
		case "pcw-api.iqiyi.com":
			if r.URL.Query().Get("aid") != id {
				t.Error("wrong album")
			}
			return calendarResponse(200, fmt.Sprintf(`{"code":"A00000","data":{"albumId":%s,"epsodelist":[{"tvId":123456,"order":1,"duration":"00:10:00"}]}}`, id)), nil
		case "cmts.iqiyi.com":
			if r.URL.Path == "/bullet/34/56/123456_300_2.z" {
				return calendarResponse(200, zipped.String()), nil
			}
			return calendarResponse(404, ""), nil
		default:
			t.Error("unexpected host")
			return calendarResponse(404, ""), nil
		}
	})
	v := danmuView{}
	if e := c.iqComments(t.Context(), command{Kind: "enable"}, it, &v); e != nil || len(v.Lines) != 1 || v.Lines[0].At != 303000 || v.Lines[0].Color != 0xff12 {
		t.Fatal(v, e)
	}
	it.RunTimeTicks = 45 * 60 * 10000000
	v = danmuView{}
	if e := c.iqComments(context.Background(), command{Kind: "enable"}, it, &v); e != nil || len(v.Lines) > 0 || len(v.Choices) != 1 {
		t.Fatal(v, e)
	}
	if publicEpisodeLink("https://www.iqiyi.com/v_xkt6z3z798.html?token=secret#tag") != "https://www.iqiyi.com/v_xkt6z3z798.html" {
		t.Fatal("query not stripped")
	}
	for _, s := range []string{"file:///a.strm", "https://www.iqiyi.com.example/v_9.html", "https://secret@www.iqiyi.com/v_9.html", "http://localhost/Items/private/stream", "https://www.iqiyi.com/other", "https://v.qq.com/abc/../x/page/a.html"} {
		if publicEpisodeLink(s) != "" {
			t.Error("unsafe episode link", s)
		}
	}
}
