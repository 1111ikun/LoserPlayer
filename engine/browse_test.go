package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestPersonCreditsAreNotFolders(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		args := r.URL.Query()
		if r.URL.Path != "/emby/Users/viewer/Items" || args.Get("UserId") != "viewer" || args.Get("Recursive") != "true" || args.Get("EnableTotalRecordCount") != "true" || args.Get("Limit") != "24" || args.Get("IncludeItemTypes") != "Movie,Series" || args.Has("SearchTerm") {
			t.Errorf("unexpected request: %s", r.URL)
		}
		if args.Has("ParentId") {
			http.NotFound(w, r)
			return
		}
		switch {
		case args.Get("PersonIds") == "42" && !args.Has("Person"):
			if args.Get("StartIndex") == "24" {
				fmt.Fprint(w, `{"Items":[{"Type":"Movie","Id":"last"}],"TotalRecordCount":25}`)
				return
			}
			fmt.Fprint(w, `{"Items":[{"Type":"Movie","Id":"m"},{"Type":"Series","Id":"s"}],"TotalRecordCount":25}`)
		case args.Get("Person") == "演员 A & B+" && !args.Has("PersonIds"):
			fmt.Fprint(w, `[{"Type":"Series","Id":"by-name"}]`)
		case args.Get("PersonIds") == "43" && !args.Has("Person"):
			fmt.Fprint(w, `{"Items":[],"TotalRecordCount":0}`)
		default:
			t.Errorf("missing or ambiguous actor: %s", r.URL)
		}
	}))
	defer srv.Close()
	c, _ := newClient(srv.URL)
	c.user = "viewer"
	q := command{Kind: "person", ID: "42", Text: "演员 A & B+"}
	check := func(want string, total int) {
		t.Helper()
		v, err := c.page(q)
		if err != nil {
			t.Fatal(err)
		}
		p := v.(*itemPage)
		if p.TotalRecordCount != total || (want == "" && len(p.Items) != 0) || (want != "" && (len(p.Items) == 0 || p.Items[0].Id != want)) {
			t.Fatalf("unexpected credits: %+v", p)
		}
		if want == "m" && (len(p.Items) != 2 || p.Items[1].Type != "Series") {
			t.Fatal("missing series")
		}
	}
	check("m", 25)
	q.Offset = 24
	check("last", 25)
	q.Offset = 0
	check("m", 25)
	q.ID = "43"
	check("", 0)
	q.ID = ""
	check("by-name", 1)
	q.Text = "  "
	if _, err := c.page(q); err == nil || hits.Load() != 4 {
		t.Fatalf("unfiltered request or duplicate query, calls %d err %v", hits.Load(), err)
	}
}

func TestBrowseScope(t *testing.T) {
	for _, kind := range []string{"library", "search", "favorites"} {
		t.Run(kind, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				a := r.URL.Query()
				if a.Has("PersonIds") || a.Has("Person") || a.Has("ParentId") != (kind == "library") || kind == "library" && a.Get("ParentId") != "lib" || kind == "search" && a.Get("SearchTerm") != "hello" || kind == "favorites" && a.Get("IsFavorite") != "true" {
					t.Error(r.URL)
				}
				fmt.Fprint(w, `{"Items":[]}`)
			}))
			defer srv.Close()
			c, _ := newClient(srv.URL)
			c.user = "viewer"
			if _, err := c.page(command{Kind: kind, ID: "lib", Text: "hello"}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestListKeepsCardDataOnly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, ` [{"Id":"m","Type":"Movie","Name":"Film","ImageTags":{"Primary":"p"},"UserData":{"Played":true},"MediaSources":[{"Id":"private"}],"People":[{"Name":"Actor"}],"Chapters":[{"Name":"Intro"}]}]`)
	}))
	defer srv.Close()
	c, _ := newClient(srv.URL)
	page, err := c.query(command{Kind: "latest"}, "")
	if err != nil || len(page.Items) != 1 {
		t.Fatal(err)
	}
	wire, _ := json.Marshal(page.Items[0])
	var card map[string]any
	if err := json.Unmarshal(wire, &card); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"People", "Chapters", "MediaSources", "MediaStreams", "BackdropImageTags", "OriginalTitle"} {
		if _, ok := card[k]; ok {
			t.Errorf("unexpected field %s", k)
		}
	}
	it := page.Items[0]
	if it.Id != "m" || it.ImageTags["Primary"] != "p" || !it.UserData.Played {
		t.Fatal("card lost key fields")
	}
}

func TestPersonMetadataNeverOpensPlayback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/emby/Users/viewer/Items/42" || r.Method != http.MethodGet {
			t.Errorf("unexpected playback request %s", r.URL)
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{"Id":"42","Name":"A","Type":"Person"}`)
	}))
	defer srv.Close()
	c, _ := newClient(srv.URL)
	c.user = "viewer"
	if _, err := c.detail("42"); err != nil {
		t.Fatal(err)
	}
}

func TestPersonLookupDoesNotBroadenAccess(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	c, _ := newClient(srv.URL)
	c.user = "viewer"
	if _, err := c.page(command{Kind: "person", ID: "42", Text: "Other actor"}); err != errUnauthorized || hits.Load() != 1 {
		t.Fatalf("expected one user-scoped request, got %d, %v", hits.Load(), err)
	}
}
