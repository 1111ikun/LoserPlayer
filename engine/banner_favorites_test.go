package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// A grouped MG row, an Emby season, and the newly-added episode must share
// one heart. Latest is deliberately stale and a read races both mutations.
func TestBannerMGAndEmbyRoundTrip(t *testing.T) {
	isolate(t)
	var liked atomic.Bool
	var sequence atomic.Int32
	gates := make(chan chan struct{}, 2)
	entered := make(chan bool, 2)
	const show = "msgo-series-a"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/emby/Users/1/Items/Latest":
			n := sequence.Add(1)
			switch n % 3 {
			case 1:
				fmt.Fprint(w, `[{"Type":"Series","Id":"msgo-series-a","UserData":{"IsFavorite":false}}]`)
			case 2:
				fmt.Fprint(w, `[{"Type":"Season","Id":"s1","SeriesId":"msgo-series-a","UserData":{"IsFavorite":false}}]`)
			case 0:
				fmt.Fprintf(w, `[{"Type":"Episode","Id":"ep%d","SeriesId":"msgo-series-a","UserData":{"IsFavorite":false}}]`, n)
			}
		case "/emby/Users/1/Items/" + show:
			if q := r.URL.Query(); q.Get("EnableUserData") != "true" || q.Get("UserId") != "1" {
				t.Error(q)
			}
			on := liked.Load()
			select {
			case g := <-gates:
				entered <- true
				<-g
			default:
			}
			fmt.Fprintf(w, `{"Id":"msgo-series-a","Type":"Series","UserData":{"IsFavorite":%t}}`, on)
		case "/emby/Users/1/FavoriteItems/" + show:
			liked.Store(r.Method == http.MethodPost)
			fmt.Fprintf(w, `{"IsFavorite":%t}`, liked.Load())
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c := discoveryClient(t, srv.URL)
	load := func(c *client) item {
		raw, err := c.page(command{Kind: "latest", Refresh: true})
		if err != nil {
			t.Fatal(err)
		}
		return raw.(*itemPage).Items[0]
	}
	for _, want := range []bool{true, false, true} {
		g := make(chan struct{})
		gates <- g
		done := make(chan bool, 1)
		go func() {
			result, err := c.page(command{Kind: "banner-series", ID: show, Refresh: true})
			done <- err == nil && result.(*itemPage).Items[0].UserData.IsFavorite == want
		}()
		<-entered
		offset := 0
		if want {
			offset = 1
		}
		_, err := c.invoke(command{Op: "favorite", ID: show, Offset: offset})
		close(g)
		if err != nil || !<-done {
			t.Fatalf("late response overwrote favorite %t, %v", want, err)
		}
		for range 12 {
			row := load(c)
			if row.BannerFavorite == nil || *row.BannerFavorite != want || row.Type != "Series" && row.UserData.IsFavorite {
				t.Fatalf("wrong heart %+v", row)
			}
		}
	}
	// Brand new login sees no previous account state and re-reads server truth.
	fresh := discoveryClient(t, srv.URL)
	if row := load(fresh); row.BannerFavorite != nil {
		t.Fatal("cross-login cache leak")
	}
	if parent, err := fresh.bannerSeries(show); err != nil || !parent.Items[0].UserData.IsFavorite {
		t.Fatal(parent, err)
	}
	if row := load(fresh); row.BannerFavorite == nil || !*row.BannerFavorite {
		t.Fatal("lost restored heart")
	}
	// A later change on another device is accepted once the write window expires.
	liked.Store(false)
	h := c.pages.hearts[show]
	h.written = time.Now().Add(-31 * time.Second)
	c.pages.hearts[show] = h
	if parent, err := c.bannerSeries(show); err != nil || parent.Items[0].UserData.IsFavorite {
		t.Fatal(parent, err)
	}
}

func TestBannerIncompleteDataAndFailedMutation(t *testing.T) {
	isolate(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/emby/Users/1/Items":
			fmt.Fprint(w, `{"Items":[{"Id":"a","Type":"Series","UserData":{}},{"Id":"b","Type":"Series","UserData":{"IsFavorite":true}}]}`)
		case "/emby/Users/1/Items/a":
			fmt.Fprint(w, `{"Id":"a","Type":"Series","UserData":{"IsFavorite":true}}`)
		case "/emby/Users/1/FavoriteItems/a":
			fmt.Fprint(w, `{"IsFavorite":true}`)
		case "/emby/Users/1/FavoriteItems/b":
			w.WriteHeader(204)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c := discoveryClient(t, srv.URL)
	page, err := c.bannerSeries("a,b,c")
	if err != nil || len(page.Items) != 2 || !page.Items[0].UserData.IsFavorite || !page.Items[1].UserData.IsFavorite {
		t.Fatal(page, err)
	}
	if _, err = c.setFavorite("a", false); err == nil {
		t.Fatal("ignored contradictory response")
	}
	if _, err = c.setFavorite("b", false); err != nil {
		t.Fatal(err)
	}
	if _, err = c.setFavorite("c", true); err == nil {
		t.Fatal("accepted missing target")
	}
	if !c.pages.hearts["a"].on || c.pages.hearts["b"].on || len(c.pages.hearts) != 2 {
		t.Fatal(c.pages.hearts)
	}
}
