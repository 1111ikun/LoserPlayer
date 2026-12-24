package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func discoveryClient(t *testing.T, endpoint string) *client {
	t.Helper()
	c, e := newClient(endpoint)
	if e != nil {
		t.Fatal(e)
	}
	c.device, c.user, c.token, c.loginID = "local-device", "1", "fixture", seq.Add(1)
	t.Cleanup(func() { c.cancel(); c.http.CloseIdleConnections(); c.network.active.Load().close() })
	return c
}

func TestDiscoveryUsesReportedSourceRateOnly(t *testing.T) {
	v := source{Id: "a", Size: 10 << 30, RunTimeTicks: 60 * 10_000_000, MediaStreams: []track{
		{Type: "Video", Width: 3840, Height: 2160, BitRate: 24_000_000, Codec: "hevc"},
		{Type: "Audio", Language: "chi"}, {Type: "Subtitle", Title: "简体中文"},
	}}
	i := item{Id: "movie", Type: "Movie", MediaSources: []source{v}}
	opt := variant(i, v, "A")
	if opt.Rate != 0 || !opt.Mandarin || !opt.Chinese || opt.Quality != "4K" {
		t.Fatalf("bad fields %+v", opt)
	}
	v.Bitrate = 11_750_000
	if variant(i, v, "B").Rate != v.Bitrate {
		t.Fatal("ignored reported rate")
	}
}
func TestDiscoveryExactEpisodesAndScopedSelection(t *testing.T) {
	isolate(t)
	var plays atomic.Int32
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/emby")
		switch p {
		case "/Users/1/Items":
			fmt.Fprint(w, `{"Items":[{"Id":"wrong","Type":"Series","ProviderIds":{"Tmdb":"91"}},{"Id":"s","Type":"Movie","ProviderIds":{"Tmdb":"42"}},{"Id":"series","Type":"Series","ProviderIds":{"Tmdb":"42"}}]}`)
		case "/Shows/series/Episodes":
			fmt.Fprint(w, `{"Items":[{"Id":"other","SeriesId":"series","ParentIndexNumber":2,"IndexNumber":3},{"Id":"e1","SeriesId":"series","ParentIndexNumber":1,"IndexNumber":1},{"Id":"e3","SeriesId":"series","ParentIndexNumber":1,"IndexNumber":3}]}`)
		case "/Users/1/Items/e3":
			fmt.Fprint(w, `{"Type":"Episode","Id":"e3","ParentIndexNumber":1,"IndexNumber":3,"SeriesId":"series","MediaSources":[{"Id":"v3","Bitrate":22000000},{"Id":"v3","Bitrate":22000000}]}`)
		case "/Items/e3/PlaybackInfo":
			plays.Add(1)
			var q map[string]any
			json.NewDecoder(r.Body).Decode(&q)
			if q["MediaSourceId"] != "v3" {
				t.Error("wrong edition requested")
			}
			fmt.Fprint(w, `{"MediaSources":[{"Id":"another","Container":"mp4"}]}`)
		default:
			t.Errorf("unexpected request %s", p)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	base := discoveryClient(t, "http://127.0.0.1:1")
	a := accountRecord{accountLabel: accountLabel{Server: server.URL, ID: "peer"}, UID: "1", Token: "two", Device: "local-device"}
	c, err := base.peerFor(base.ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	j := exploreJob{request: command{Kind: "versions"}, base: base, anchor: item{Type: "Episode", Id: "i", ParentIndexNumber: 1, IndexNumber: 2}, work: item{Type: "Series", ProviderIds: providerIDs{"Tmdb": "42"}}}
	var group exploreGroup
	if e := j.fetch(c.ctx, c, &group); e != nil || len(group.Variants) != 0 || group.Notice != "缺少当前集" {
		t.Fatalf("gap matched %+v %v", group, e)
	}
	j.anchor.IndexNumber = 3
	if e := j.fetch(c.ctx, c, &group); e != nil || len(group.Variants) != 1 {
		t.Fatalf("failed match %+v %v", group, e)
	}
	opt := group.Variants[0]
	if opt.Source != "v3" || opt.MirrorID != "i" || opt.ID == "e3" || opt.Current || plays.Load() != 0 {
		t.Fatalf("selection %+v", opt)
	}
	q := command{ID: opt.ID, Source: opt.Source, Series: c.scopedID("series")}
	if dest, e := base.route(&q); e != nil || dest != c || q.ID != "e3" || q.Series != "series" {
		t.Fatalf("bad account binding %v", e)
	}
	if _, e := base.route(&command{ID: opt.ID, Series: "series"}); e == nil {
		t.Error("mixed server IDs accepted")
	}
	if _, e := c.authorizePlay(c.ctx, q, c.playParams(q)); e == nil || plays.Load() != 1 {
		t.Errorf("played another edition after selected file disappeared")
	}
	base.invalidatePeer(a.ID)
	if _, e := base.route(&command{ID: opt.ID}); e == nil {
		t.Error("forgotten account could still play")
	}
}
func TestDiscoveryGroupsByTypeAndProvider(t *testing.T) {
	a := item{Type: "Movie", Id: "a", Name: "X", ProviderIds: providerIDs{"Tmdb": "42"}}
	b := a
	b.Id = "b"
	s := b
	s.Type = "Series"
	other := item{Type: "Movie", Id: "c", Name: "X"}
	j := exploreJob{groups: []exploreGroup{{Items: []item{a, a, s}}, {Items: []item{b, other}}}}
	v := j.snapshot()
	if len(v.Items) != 3 || v.Items[0].SourceCount != 2 || v.Items[1].SourceCount != 1 {
		t.Fatal("incorrect grouping")
	}
}
func TestFollowLifecycleScopeAndPartialWrite(t *testing.T) {
	isolate(t)
	var count, requests, writes atomic.Int32
	count.Store(3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		p := strings.TrimPrefix(r.URL.Path, "/emby")
		switch p {
		case "/Users/1/Items/series":
			fmt.Fprint(w, `{"Type":"Series","Id":"series","Name":"A","Status":"Continuing"}`)
		case "/Shows/series/Episodes":
			es := []item{{Id: "special", ParentIndexNumber: 0, IndexNumber: 1}, {Id: "missing", ParentIndexNumber: 1, IndexNumber: 8, IsMissing: true}}
			for i := 1; i <= int(count.Load()); i++ {
				ep := item{Id: fmt.Sprintf("e%d", i), Type: "Episode", SeriesId: "series", ParentIndexNumber: 1, IndexNumber: i}
				ep.UserData.Played = i == 1
				es = append(es, ep)
			}
			es = append(es, item{Id: "encode", ParentIndexNumber: 1, IndexNumber: 1})
			json.NewEncoder(w).Encode(itemPage{Items: es, TotalRecordCount: len(es)})
		case "/Users/1/PlayedItems/e2":
			writes.Add(1)
			fmt.Fprint(w, "{}")
		case "/Users/1/PlayedItems/e3":
			w.WriteHeader(500)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	c := discoveryClient(t, server.URL)
	run := func(q command) followView {
		t.Helper()
		v, err := c.follow(q)
		if err != nil {
			t.Fatal(err)
		}
		return v.(followView)
	}
	v := run(command{Kind: "add", ID: "series"})
	if len(v.Items) != 1 || v.Items[0].Total != 3 || v.Items[0].Watched != 1 || v.Items[0].Next.Id != "e2" || v.Unread != 0 {
		t.Fatal("incorrect initial state")
	}
	count.Store(4)
	v = run(command{Kind: "refresh", Refresh: true})
	if v.Unread != 1 || v.Items[0].New != 1 || v.Items[0].From != 4 {
		t.Fatal("update missing")
	}
	n := requests.Load()
	run(command{Kind: "refresh"})
	if requests.Load() != n {
		t.Fatal("repeated foreground refresh polled the server")
	}
	if v = run(command{Kind: "mute", ID: "series"}); v.Unread != 0 || v.Items[0].New != 1 {
		t.Fatal("mute lost episode")
	}
	run(command{Kind: "mute", ID: "series"})
	if v = run(command{Kind: "read-all"}); v.Unread != 0 || v.Items[0].Watched != 1 || v.Items[0].New != 1 {
		t.Fatal("read changed playback")
	}
	if _, e := c.follow(command{Kind: "through", Series: "series", ID: "e3"}); e == nil || writes.Load() != 0 {
		t.Fatal("missing confirmation")
	}
	if _, e := c.follow(command{Kind: "through", Series: "series", ID: "e3", Save: true}); e == nil || writes.Load() != 1 {
		t.Fatal("partial failure not reported")
	}
	v = run(command{Kind: "list"})
	if v.Items[0].Next.Id != "e3" || v.Items[0].Watched != 2 {
		t.Fatal("incorrect partial progress")
	}
	c.updateFollowing("e3", "progress", 111)
	if v = run(command{Kind: "list"}); v.Items[0].Next.UserData.PlaybackPositionTicks != 111 {
		t.Fatal("position lost")
	}
	c.updateFollowing("e3", "mark-played", 0)
	c.updateFollowing("e4", "mark-played", 0)
	if v = run(command{Kind: "list"}); !v.Items[0].Caught || v.Items[0].New != 0 {
		t.Fatal("not caught up")
	}
	c.user = "2"
	if len(run(command{Kind: "list"}).Items) != 0 {
		t.Fatal("account data leaked")
	}
	c.user = "1"
	if len(run(command{Kind: "remove", ID: "series"}).Items) != 0 {
		t.Fatal("removal failed")
	}
}
func TestDiscoveryCancel(t *testing.T) {
	isolate(t)
	c := discoveryClient(t, "http://127.0.0.1:1")
	ctx, cancel := context.WithCancel(c.ctx)
	c.links.jobs = map[int64]*exploreJob{2: {token: 2, ctx: ctx, cancel: cancel, pending: 1, signal: make(chan struct{}, 1)}}
	done := make(chan error, 1)
	go func() { _, err := c.explore(command{Kind: "next", Job: 2}); done <- err }()
	c.explore(command{Kind: "cancel", Job: 2})
	if <-done == nil || ctx.Err() == nil {
		t.Fatal("query did not stop")
	}
}
