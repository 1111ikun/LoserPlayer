package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestNightManagerBothDirections(t *testing.T) {
	isolate(t)
	for _, mode := range []string{"mg", "emby-empty", "emby-unsupported", "emby-ignored", "emby-alias", "emby-season-id"} {
		t.Run(mode, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				switch p := strings.TrimPrefix(r.URL.Path, "/emby"); p {
				case "/Users/1/Items":
					if q.Get("IncludeItemTypes") != "Series" {
						t.Error("not a series search")
					}
					if q.Get("AnyProviderIdEquals") != "" {
						if q.Get("AnyProviderIdEquals") != "tmdb.61859" {
							t.Error("episode id used as series id")
						}
						switch mode {
						case "emby-ignored":
							fmt.Fprint(w, `{"Items":[{"Id":"other","Name":"夜班经理","Type":"Series","ProviderIds":{"Tmdb":"123"}}]}`)
							return
						case "emby-unsupported":
							http.Error(w, "unsupported", 400)
							return
						case "mg", "emby-season-id":
							fmt.Fprint(w, `{"Items":[{"Id":"s","Type":"Series","ProviderIds":{"tmdb":61859}}]}`)
							return
						default:
							fmt.Fprint(w, `{"Items":[]}`)
							return
						}
					}
					if q.Get("SearchTerm") != "The Night Manager" && mode == "emby-alias" {
						fmt.Fprint(w, `{"Items":[]}`)
						return
					}
					fmt.Fprint(w, `{"Items":[{"Id":"bad","Type":"Series","Name":"夜班经理","ProviderIds":{"Tmdb":"1"}},{"Id":"s","Type":"Series","Name":"夜班经理"}]}`)
				case "/Users/1/Items/s":
					fmt.Fprint(w, `{"Id":"s","Type":"Series","Name":"夜班经理","ProviderIds":{"TMDB":" 61859 "}}`)
				case "/Shows/s/Seasons":
					fmt.Fprint(w, `{"Items":[{"Id":"season-b","Type":"Season","IndexNumber":2}]}`)
				case "/Shows/s/Episodes":
					if mode == "emby-season-id" && q.Get("SeasonId") != "season-b" {
						fmt.Fprint(w, `{"Items":[]}`)
						return
					}
					fmt.Fprint(w, `{"Items":[{"Id":"one","IndexNumber":1,"ParentIndexNumber":1},{"Id":"ghost","IndexNumber":1,"ParentIndexNumber":2,"LocationType":"Virtual"},{"Id":"two","SeriesId":"s","IndexNumber":1,"ParentIndexNumber":2}]}`)
				case "/Users/1/Items/two":
					fmt.Fprint(w, `{"Id":"two","Type":"Episode","IndexNumber":1,"ParentIndexNumber":2,"MediaSources":[{"Id":"movie","Bitrate":20000000}]}`)
				default:
					t.Errorf("unexpected call %s", p)
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			a := discoveryClient(t, "http://127.0.0.1:1")
			b := discoveryClient(t, srv.URL)
			j := exploreJob{base: a, anchor: item{Type: "Episode", Id: "here", ParentIndexNumber: 2, IndexNumber: 1, ProviderIds: providerIDs{"Tmdb": "555"}}, work: item{Type: "Series", Name: "夜班经理", OriginalTitle: "The Night Manager", ProviderIds: providerIDs{"Tmdb": "61859"}}}
			var result exploreGroup
			if e := j.fetch(b.ctx, b, &result); e != nil || len(result.Variants) != 1 || result.Variants[0].ID != "two" {
				t.Fatalf("expected S02E01, got %+v %v", result, e)
			}
		})
	}
}

// Emby may group several physical series in a single search result. Season 1
// belongs to the search hit, while season 2 has a different parent in every API.
func TestPickerGroupedSeries(t *testing.T) {
	isolate(t)
	for _, tt := range []struct {
		name, rowParent, detailParent, otherType, otherIDs string
		bySeasonID, want                                   bool
	}{
		{"grouped", "folder2", "folder2", "Series", `{"Tmdb":"61859"}`, false, true},
		{"season-lookup", "folder2", "folder2", "Series", `{"Tvdb":"290508"}`, true, true},
		{"list-only", "folder2", "", "Series", `{"Imdb":"tt1399664"}`, false, true},
		{"detail-only", "folder1", "folder2", "Series", `{"Tmdb":"61859"}`, false, true},
		{"conflict", "folder2", "folder2", "Series", `{"Tmdb":"999","Tvdb":"290508"}`, false, false},
		{"conflict-on-detail", "folder1", "folder2", "Series", `{"Tmdb":"999"}`, false, false},
		{"title-only", "folder2", "folder2", "Series", `{}`, true, false},
		{"movie-id-collision", "folder2", "folder2", "Movie", `{"Tmdb":"61859"}`, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var parents atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error("version lookup must be read-only")
				}
				switch path := strings.TrimPrefix(r.URL.Path, "/emby"); path {
				case "/Users/1/Items":
					fmt.Fprint(w, `{"Items":[{"Id":"folder1","Type":"Series","ProviderIds":{"Tmdb":"61859"}}]}`)
				case "/Users/1/Items/folder2":
					parents.Add(1)
					fmt.Fprintf(w, `{"Id":"folder2","Name":"夜班经理","Type":%q,"ProviderIds":%s}`, tt.otherType, tt.otherIDs)
				case "/Shows/folder1/Seasons":
					fmt.Fprint(w, `{"Items":[{"Id":"s1","SeriesId":"folder1","Type":"Season","IndexNumber":1},{"Id":"s2","SeriesId":"folder2","Type":"Season","IndexNumber":2}]}`)
				case "/Shows/folder1/Episodes":
					if tt.bySeasonID && r.URL.Query().Get("SeasonId") != "s2" {
						fmt.Fprint(w, `{"Items":[]}`)
						return
					}
					fmt.Fprintf(w, `{"Items":[{"Id":"not-a-match","SeriesId":"unrelated","ParentIndexNumber":2,"IndexNumber":2},{"Id":"second","Type":"Episode","SeriesId":%q,"SeasonId":"s2","ParentIndexNumber":2,"IndexNumber":1}]}`, tt.rowParent)
				case "/Users/1/Items/second":
					fmt.Fprintf(w, `{"Id":"second","Type":"Episode","SeriesId":%q,"SeasonId":"s2","ParentIndexNumber":2,"IndexNumber":1,"MediaSources":[{"Id":"hd","Bitrate":10222833}]}`, tt.detailParent)
				default:
					t.Errorf("unexpected request %s", path)
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			peer := discoveryClient(t, srv.URL)
			j := exploreJob{anchor: item{Type: "Episode", SeriesId: "current", ParentIndexNumber: 2, IndexNumber: 1}, work: item{Type: "Series", Name: "夜班经理", ProviderIds: providerIDs{"Tmdb": "61859", "Tvdb": "290508", "Imdb": "tt1399664"}}}
			items, _, err := j.matched(peer.ctx, peer)
			if err != nil || parents.Load() != 1 {
				t.Fatalf("series checks=%d err=%v", parents.Load(), err)
			}
			if !tt.want {
				if len(items) != 0 {
					t.Fatal("accepted unverified parent")
				}
				return
			}
			if len(items) != 1 || items[0].Id != "second" || items[0].SeriesId != "folder2" || len(items[0].MediaSources) != 1 {
				t.Fatal("missing episode or physical series ID lost")
			}
		})
	}
}
