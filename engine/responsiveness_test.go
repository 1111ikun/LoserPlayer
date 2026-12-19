package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDiskArtworkIsScopedAndRevalidated(t *testing.T) {
	var requests, validations atomic.Int32
	img := append([]byte{0xff, 0xd8}, bytes.Repeat([]byte{17}, 900)...)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") == "" {
			t.Error("unauthenticated image")
		}
		requests.Add(1)
		switch r.URL.Query().Get("Tag") {
		case "private":
			w.Header().Set("Cache-Control", "private, no-cache")
			w.Header().Set("ETag", `"v1"`)
			if r.Header.Get("If-None-Match") == `"v1"` {
				validations.Add(1)
				w.WriteHeader(304)
				return
			}
		case "skip":
			w.Header().Set("Cache-Control", "no-store")
		}
		w.Write(img)
	}))
	defer srv.Close()
	dir := t.TempDir()
	fresh := func(user string) *client {
		c, _ := newClient(srv.URL)
		c.user = user
		c.token = "test"
		c.setImageDirectory(settings{Directory: dir})
		return c
	}
	test := func(user, tag string, local bool, expected bool) {
		t.Helper()
		c := fresh(user)
		b, err := c.artwork(command{ID: "movie", Kind: "Primary", Text: tag, LocalOnly: local})
		if err != nil || bytes.Equal(b, img) != expected {
			t.Fatal(user, tag, len(b), err)
		}
	}
	test("anna", "tag1", false, true)
	test("anna", "tag1", true, true)
	test("anna", "tag2", true, false)
	test("bella", "tag1", true, false)
	test("anna", "private", false, true)
	test("anna", "private", true, false)
	test("anna", "private", false, true)
	test("anna", "skip", false, true)
	test("anna", "skip", true, false)
	if requests.Load() != 4 || validations.Load() != 1 {
		t.Fatal(requests.Load(), validations.Load())
	}
	marker := filepath.Join(dir, "images-v1", "keep.txt")
	if err := os.WriteFile(marker, img, 0600); err != nil {
		t.Fatal(err)
	}
	pruneImages(filepath.Dir(marker), 0)
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("removed unrelated file")
	}
	test("anna", "tag1", true, false)
}

func TestHomePageCoalescing(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(20 * time.Millisecond)
		fmt.Fprint(w, `[{"Id":"m","Type":"Movie"}]`)
	}))
	defer srv.Close()
	c, _ := newClient(srv.URL)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := c.page(command{Kind: "latest"}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if hits.Load() != 1 {
		t.Fatal(hits.Load())
	}
	c.pages.reset()
	c.page(command{Kind: "latest"})
	if hits.Load() != 2 {
		t.Fatal(hits.Load())
	}
}

func TestLogoutIsLocalAndScoped(t *testing.T) {
	gate := make(chan struct{})
	revoked := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/emby/Sessions/Logout" || r.Header.Get("X-Emby-Token") != "old" {
			t.Error("wrong session")
		}
		<-gate
		w.WriteHeader(204)
		close(revoked)
	}))
	defer srv.Close()
	var finish sync.Once
	release := func() { finish.Do(func() { close(gate) }) }
	defer release()
	old, _ := newClient(srv.URL)
	old.token = "old"
	use(old)
	defer current.Store(nil)
	result := make(chan error, 1)
	go func() { _, err := dispatch(command{Op: "logout", LoginID: old.loginID}); result <- err }()
	select {
	case err := <-result:
		if err != nil || current.Load() != nil || old.ctx.Err() == nil {
			t.Fatal("session still attached", err)
		}
	case <-time.After(time.Second):
		t.Fatal("waited for remote logout")
	}
	next, _ := newClient(srv.URL)
	use(next)
	if _, err := dispatch(command{Op: "favorite", LoginID: old.loginID, ID: "x"}); err == nil {
		t.Fatal("stale write accepted")
	}
	release()
	select {
	case <-revoked:
	case <-time.After(time.Second):
		t.Fatal("logout never sent")
	}
	if current.Load() != next {
		t.Fatal("changed new session")
	}
}

func TestFavoriteMixedAndPagination(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		calls.Add(1)
		if q.Get("Filters") != "IsFavorite" || q.Get("IsFavorite") != "true" {
			t.Error("missing filter")
		}
		switch q.Get("IncludeItemTypes") {
		case "Series":
			fmt.Fprint(w, `{"Items":[{"Id":"s","Type":"Series"}],"TotalRecordCount":1}`)
		case "Movie,Episode,Video":
			fmt.Fprint(w, `{"Items":[{"Id":"e","Type":"Episode"},{"Id":"m","Type":"Movie"}],"TotalRecordCount":2}`)
		default:
			fmt.Fprint(w, `{"Items":[{"Id":"next","Type":"Movie"}],"TotalRecordCount":25}`)
		}
	}))
	defer srv.Close()
	c, _ := newClient(srv.URL)
	p, err := c.favorites(command{Kind: "favorites"})
	if err != nil || p.TotalRecordCount != 3 || len(p.Items) != 3 || calls.Load() != 2 {
		b, _ := json.Marshal(p)
		t.Fatal(err, string(b))
	}
	p, err = c.favorites(command{Kind: "favorites", Offset: 24})
	if err != nil || len(p.Items) != 1 || p.Items[0].Id != "next" {
		t.Fatal(err, p)
	}
}

func TestFavoritePagesSpanTypes(t *testing.T) {
	// The boundary between lists falls six items into the second page.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		start, _ := strconv.Atoi(q.Get("StartIndex"))
		typ, base, total := "Series", 0, 30
		switch q.Get("IncludeItemTypes") {
		case "Series":
		case "Movie,Episode,Video":
			typ, base, total = "Movie", 30, 21
		default:
			t.Error("unexpected mixed query")
			http.Error(w, "slow path", 500)
			return
		}
		p := itemPage{TotalRecordCount: total}
		for i := start; i < min(total, start+24); i++ {
			p.Items = append(p.Items, item{Id: strconv.Itoa(base + i), Type: typ})
		}
		json.NewEncoder(w).Encode(p)
	}))
	defer srv.Close()
	c, _ := newClient(srv.URL)
	for _, off := range []int{0, 24, 48, 24} {
		p, err := c.favorites(command{Kind: "favorites", Offset: off})
		if err != nil || p.TotalRecordCount != 51 || len(p.Items) != min(24, 51-off) {
			t.Fatal(off, err, p)
		}
		for i, it := range p.Items {
			if it.Id != strconv.Itoa(off+i) {
				t.Fatalf("offset %d item %d got %s", off, i, it.Id)
			}
		}
	}
}
