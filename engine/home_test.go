package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestTrayArtTrimPreservesNewestAndPending(t *testing.T) {
	a := artworkCache{entries: make(map[string]*artEntry)}
	pending := &artEntry{path: "in-flight", done: make(chan struct{})}
	a.entries[pending.path] = pending
	for _, name := range []string{"old", "recent", "new"} {
		e := &artEntry{path: name, data: []byte{1, 2, 3}}
		a.entries[name] = e
		e.el = a.order.PushFront(e)
		a.bytes += len(e.data)
	}
	a.trimLocked(6)
	if a.bytes != 6 || a.order.Len() != 2 || a.entries["old"] != nil || a.entries["recent"] == nil || a.entries["new"] == nil {
		t.Fatal("trim should evict the oldest completed artwork first")
	}
	a.trimLocked(0)
	if a.bytes != 0 || a.order.Len() != 0 || len(a.entries) != 1 || a.entries[pending.path] != pending {
		t.Fatal("trimming must not cancel in-flight artwork")
	}
}

func TestInlineEpisodes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Header.Get("X-Emby-Token") != "fixture" {
			t.Error("missing auth")
		}
		switch r.URL.Path {
		case "/test/emby/Shows/s/Seasons":
			if q.Get("UserId") != "u1" || q.Has("Limit") {
				t.Error(q)
			}
			fmt.Fprint(w, `{"Items":[{"Id":"season","IndexNumber":2,"UserData":{"UnplayedItemCount":8}}]}`)
		case "/test/emby/Shows/s/Episodes":
			if q.Get("UserId") != "u1" || q.Get("Limit") != "24" {
				t.Error(q)
			}
			if q.Get("StartIndex") == "0" {
				if q.Has("SeasonId") {
					t.Error("empty season should not set a filter")
				}
				fmt.Fprint(w, `{"Items":[]}`)
				return
			}
			if q.Get("StartIndex") != "24" || q.Get("SeasonId") != "season" {
				t.Error(q)
			}
			// A server that ignores StartIndex and Limit.
			items := make([]item, 27)
			for i := range items {
				items[i].IndexNumber = i + 1
			}
			json.NewEncoder(w).Encode(items)
		case "/test/emby/Items/person/Images/Primary":
			if q.Get("MaxWidth") != "256" || q.Get("Tag") != "avatar" {
				t.Error(q)
			}
			fmt.Fprint(w, "avatar")
		default:
			t.Error("unexpected additional request", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c, _ := newClient(srv.URL + "/test")
	c.user, c.token = "u1", "fixture"
	for _, q := range []command{{Kind: "detail-seasons", ID: "s"}, {Kind: "season", Series: "s"}, {Kind: "season", Series: "s", ID: "season", Offset: 24}} {
		val, err := c.browse(q)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(val)
		var page struct {
			Items            []item
			TotalRecordCount int
		}
		if err = json.Unmarshal(b, &page); err != nil {
			t.Fatal(err)
		}
		if q.Kind == "detail-seasons" && (len(page.Items) != 1 || page.Items[0].UserData.UnplayedItemCount != 8) {
			t.Fatal(string(b))
		}
		if q.Offset == 24 && (len(page.Items) != 3 || page.Items[0].IndexNumber != 25 || page.TotalRecordCount != 27) {
			t.Fatal(string(b))
		}
	}
	if data, err := c.artwork(command{Kind: "Primary", ID: "person", Offset: 4, Text: "avatar"}); err != nil || string(data) != "avatar" {
		t.Fatal(err)
	}
}

func TestLatestCompatibility(t *testing.T) {
	const raw = `[{"Id":"e1","Type":"Episode","SeriesId":"s1","SeriesName":"剧","ParentBackdropItemId":"s1","Overview":"简介","BackdropImageTags":["b"],"Genres":["科幻"]},{"Id":"e2","Type":"Episode","SeriesId":"s1"},{"Id":"42","Type":"Movie","Name":"电影","MediaSources":[{"DirectStreamUrl":"secret"}]}]`
	for _, body := range []string{raw, `{"Items":` + raw + `,"TotalRecordCount":3}`} {
		var count atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			count.Add(1)
			if r.URL.Path != "/test/emby/Users/u1/Items/Latest" || r.URL.Query().Get("GroupItems") != "true" || r.URL.Query().Get("Limit") != "24" || r.Header.Get("X-Emby-Token") != "fixture" {
				t.Error("unexpected latest request")
			}
			fmt.Fprint(w, body)
		}))
		c, _ := newClient(srv.URL + "/test/emby")
		c.user, c.token = "u1", "fixture"
		data, err := c.browse(command{Kind: "latest"})
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(data)
		var result struct {
			Items            []item
			TotalRecordCount int
		}
		if json.Unmarshal(b, &result) != nil || count.Load() != 1 || len(result.Items) != 2 || result.TotalRecordCount != 2 ||
			result.Items[0].Id != "e1" || result.Items[0].Overview != "简介" || result.Items[0].ParentBackdropItemId != "s1" ||
			result.Items[1].Id != "42" || len(result.Items[1].MediaSources) > 0 {
			t.Fatal(string(b))
		}
	}
}
func TestSessionArtCache(t *testing.T) {
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		if r.URL.Path != "/test/emby/Items/42/Images/Backdrop" || r.URL.Query().Get("MaxWidth") != "2048" {
			t.Error("incorrect banner path")
		}
		fmt.Fprint(w, r.Header.Get("X-Emby-Token"))
	}))
	defer srv.Close()
	q := command{Kind: "Backdrop", ID: "42", Text: "tag", Offset: 2}
	for _, user := range []string{"a", "b"} {
		c, _ := newClient(srv.URL + "/test")
		c.token = user
		var wg sync.WaitGroup
		for range 10 {
			wg.Go(func() {
				data, err := c.artwork(q)
				if err != nil || string(data) != user {
					t.Error("wrong cache scope")
				}
			})
		}
		wg.Wait()
		q.Text = "updated"
		if _, err := c.artwork(q); err != nil {
			t.Fatal(err)
		}
		q.Text = "tag"
	}
	if count.Load() != 4 {
		t.Fatal("unexpected request count", count.Load())
	}
}

func TestPreviewIsBoundedAndScoped(t *testing.T) {
	row := item{Id: "1", MediaSources: []source{{DirectStreamUrl: "secret"}}}
	preview := homePreview{Account: "a", Updated: time.Now(), Items: []item{row}}
	raw, _ := json.Marshal(preview)
	if len(previewItems(raw, "b").Items) != 0 {
		t.Fatal("cross login")
	}
	if got := previewItems(raw, "a"); len(got.Items) != 1 || got.Items[0].MediaSources != nil {
		t.Fatal("bad preview")
	}
	preview.Updated = time.Now().Add(-7 * time.Hour)
	raw, _ = json.Marshal(preview)
	if len(previewItems(raw, "a").Items) != 0 {
		t.Fatal("expired preview")
	}
}

func TestViewOrderOnEmbyAndMG(t *testing.T) {
	for _, tc := range []struct {
		name, server, config, expected string
	}{
		{"Emby", "emby", `{"OrderedViews":["c","missing","C","a"]}`, "cabd"},
		{"MG", "mediastation-go-001", `{"OrderedViews":["d","b"]}`, "bacd"},
		{"default", "compatible", "null", "bacd"},
		{"unexpected-config", "compatible", "[]", "bacd"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				switch r.URL.Path {
				case "/test/emby/Users/AuthenticateByName":
					fmt.Fprintf(w, "{\"User\":{\"Id\":\"u1\",\"Configuration\":%s},\"ServerId\":%q,\"AccessToken\":\"demo\"}", tc.config, tc.server)
				case "/test/emby/Users/u1/Views":
					if r.URL.Query().Has("Limit") || r.URL.Query().Has("SortBy") || r.Header.Get("X-Emby-Token") != "demo" {
						t.Error("unexpected overrides for user library list")
					}
					json.NewEncoder(w).Encode(itemPage{Items: []item{{Id: "b"}, {Id: "a"}, {Id: "c"}, {Id: "d"}}, TotalRecordCount: 4})
				default:
					t.Error("extra request", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			c, err := newClient(server.URL + "/test")
			if err != nil {
				t.Fatal(err)
			}
			if err = c.login("fixture", ""); err != nil {
				t.Fatal(err)
			}
			page, err := c.query(command{Kind: "views"}, "")
			if err != nil {
				t.Fatal(err)
			}
			got := ""
			for _, v := range page.Items {
				got += v.Id
			}
			if got != tc.expected || requests.Load() != 2 {
				t.Fatal(got, requests.Load())
			}
		})
	}
}

func TestReverseSeasonPagination(t *testing.T) {
	for _, mode := range []string{"paged", "no-count", "whole-season", "short-page"} {
		t.Run(mode, func(t *testing.T) {
			c := startupClient(t, defaults(), func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				if r.URL.Path != "/emby/Shows/A/Episodes" || q.Get("SeasonId") != "S" {
					t.Error("wrong season", r.URL)
				}
				at, _ := strconv.Atoi(q.Get("StartIndex"))
				n := 24
				if mode == "short-page" {
					n = 10
				}
				if mode == "whole-season" {
					at, n = 0, 51
				}
				p := itemPage{TotalRecordCount: 51}
				if mode == "no-count" {
					p.TotalRecordCount = 0
				}
				for i := at + 1; i <= min(at+n, 51); i++ {
					p.Items = append(p.Items, item{Id: strconv.Itoa(i), IndexNumber: i})
				}
				json.NewEncoder(w).Encode(p)
			})
			got := 0
			for _, at := range []int{0, 24, 48, 72} {
				raw, e := c.page(command{Kind: "season-reverse", Series: "A", ID: "S", Offset: at})
				if e != nil {
					t.Fatal(e)
				}
				p := raw.(*itemPage)
				if p.TotalRecordCount != 51 || len(p.Items) != min(24, max(51-at, 0)) {
					t.Fatalf("offset %d got %d/%d", at, len(p.Items), p.TotalRecordCount)
				}
				for _, row := range p.Items {
					if row.IndexNumber != 51-got {
						t.Fatal("unexpected episode", row.Id)
					}
					got++
				}
			}
			raw, e := c.page(command{Kind: "season", Series: "A", ID: "S"})
			if e != nil || raw.(*itemPage).Items[0].IndexNumber != 1 || got != 51 {
				t.Fatal("reverse modified ascending sequence", e)
			}
		})
	}
}

func TestHomeArtOnlyRequestsTitlesAndCachesSupplement(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		q := r.URL.Query()
		if r.URL.Path != "/emby/Users/user/Items" || q.Get("ImageTypes") != "Backdrop" || q.Get("IncludeItemTypes") != "Movie,Series" || q.Get("Recursive") != "true" || q.Get("Limit") != "16" || r.Header.Get("X-Emby-Token") != "local" {
			t.Error("unexpected supplemental request", r.URL)
		}
		// Nonstandard servers may ignore the filter, return an array and omit image tags.
		fmt.Fprint(w, `[{"Id":"episode","Type":"Episode","BackdropImageTags":["still"]},{"Type":"Movie","Id":"empty"},{"Id":"m","Type":"Movie","ImageTags":{"Primary":"poster"}},{"Id":"s","Type":"Series","BackdropImageTags":["wide"],"MediaSources":[{"Id":"private"}]}]`)
	}))
	defer server.Close()
	c, _ := newClient(server.URL)
	defer c.cancel()
	c.user, c.token = "user", "local"
	for range 2 {
		got, err := c.page(command{Kind: "home-art"})
		if err != nil {
			t.Fatal(err)
		}
		p := got.(*itemPage)
		if len(p.Items) != 2 || p.TotalRecordCount != 2 || p.Items[0].Id != "m" || p.Items[1].Id != "s" || p.Items[1].MediaSources != nil {
			t.Fatalf("unexpected titles %+v", p.Items)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("queries = %d", calls.Load())
	}
}
