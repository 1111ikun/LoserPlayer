package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestResumePaginationEmby(t *testing.T) {
	for _, total := range []int{0, 8, 20, 21, 24, 25, 30, 40, 49} {
		for _, mode := range []string{"native", "fallback", "unknown", "array", "all", "unsupported"} {
			t.Run(fmt.Sprint(total, mode), func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					args := r.URL.Query()
					if args.Get("Limit") != "20" {
						t.Error("unexpected size")
					}
					start, _ := strconv.Atoi(args.Get("StartIndex"))
					if !strings.HasSuffix(r.URL.Path, "/Resume") {
						if args.Get("Recursive") != "true" || args.Get("Filters") != "IsResumable" || args.Get("SortBy") != "DatePlayed" || args.Get("SortOrder") != "Descending" {
							t.Error("expected standard query")
						}
						if mode != "fallback" && mode != "unsupported" {
							t.Error("expected dedicated resume query first")
						}
					} else {
						if mode == "unsupported" {
							w.WriteHeader(http.StatusBadRequest)
							return
						}
						if mode == "fallback" {
							start = 0
						}
					}
					page := itemPage{TotalRecordCount: total}
					if mode == "unknown" {
						page.TotalRecordCount = 0
					}
					end := min(start+20, total)
					if mode == "all" && total > 20 {
						start, end = 0, total
					}
					for i := start; i < end; i++ {
						page.Items = append(page.Items, item{Id: strconv.Itoa(i + 1)})
					}
					if mode == "array" {
						json.NewEncoder(w).Encode(page.Items)
						return
					}
					json.NewEncoder(w).Encode(page)
				}))
				defer srv.Close()
				c, _ := newClient(srv.URL)
				defer c.cancel()
				c.user = "viewer"
				seen := 0
				for offset := 0; offset <= total; offset += 20 {
					v, err := c.page(command{Kind: "resume", Offset: offset})
					if err != nil {
						t.Fatal(err)
					}
					p := v.(*itemPage)
					if len(p.Items) != min(20, total-offset) {
						t.Fatal("wrong page", offset)
					}
					for _, it := range p.Items {
						seen++
						if it.Id != strconv.Itoa(seen) {
							t.Fatal("duplicate", seen)
						}
					}
				}
				if seen != total {
					t.Fatal(seen, total)
				}
			})
		}
	}
}
func TestLocalHistoryPagesAndTotals(t *testing.T) {
	isolate(t)
	c, _ := newClient("https://demo.invalid")
	defer c.cancel()
	c.user = "viewer"
	for i := 0; i < 49; i++ {
		s := stream{c: c, start: time.Now(), prefs: defaults(), log: newPlayLog(c, command{Title: strconv.Itoa(i), ID: "movie"}, "edition")}
		if e := s.saveHistory(command{Event: "Stopped", WatchedMs: 5000}); e != nil {
			t.Fatal(e)
		}
	}
	for _, o := range []int{0, 20, 40, 60} {
		h, e := history(c, o)
		if e != nil || h.Count != 49 || h.Offset != min(40, o) || len(h.Rows) != min(20, 49-min(40, o)) || h.WatchedMs != 245000 {
			t.Fatalf("%d %d %d %d %v", h.Offset, h.Count, len(h.Rows), h.WatchedMs, e)
		}
	}
}
func TestDraftRestoresNewIDsAndOff(t *testing.T) {
	i, j := 3, -1
	old := source{Id: "a", MediaStreams: []track{{Type: "Video", Width: 1920, Height: 810}, {Type: "Audio", Language: "jpn", Index: 3}}}
	d := item{MediaSources: []source{{Id: "b", MediaStreams: []track{{Type: "Video", Width: 3840}}}, {Id: "c", MediaStreams: []track{{Type: "Video", Width: 1920}, {Type: "Audio", Index: 6, Language: "ja"}}}}}
	d.transfer(command{Previous: &old, Audio: &i, Subtitle: &j})
	if d.PreferredSourceId != "c" || d.Draft == nil || d.Draft.Audio == nil || *d.Draft.Audio != 6 || *d.Draft.Subtitle != -1 {
		t.Fatal(d.Draft)
	}
}
func TestLocalOptionsAndDiagnostics(t *testing.T) {
	isolate(t)
	c, _ := newClient("https://demo.invalid")
	defer c.cancel()
	c.user = "one"
	raw := "2|1|3|2|2024|爱情"
	args := url.Values{}
	applyFilter(args, raw)
	if args.Get("SortBy") != "CommunityRating" || args.Get("IncludeItemTypes") != "Movie" || args.Get("Filters") != "IsResumable" || args.Get("MinWidth") != "1800" || args.Get("Years") != "2024" || args.Get("Genres") != "爱情" {
		t.Fatal(args)
	}
	for _, cmd := range []command{{Kind: "set-filter", ID: "a", Text: raw}, {Kind: "remember", Text: "first"}, {Kind: "remember", Text: "next"}, {Kind: "remember", Text: "first"}} {
		if _, e := c.display(cmd); e != nil {
			t.Fatal(e)
		}
	}
	options := optionsFor(c)
	if len(options.Recent) != 2 || options.Recent[0] != "first" || options.Filters[digest("a")] != raw {
		t.Fatal(options)
	}
	c.user = "two"
	if len(optionsFor(c).Recent) > 0 {
		t.Fatal("cross user history")
	}
	c.user = "one"
	_, e := c.display(command{Kind: "set-home", Text: `{"NoRecent":true}`})
	if e != nil || len(optionsFor(c).Recent) != 0 {
		t.Fatal(e)
	}
	msg := safeReport(command{Text: `{"FirstMs":27,"Problem":"private","Url":"private"}`})
	if !strings.Contains(msg, "27 ms") || strings.Contains(msg, "private") {
		t.Fatal(msg)
	}
}
func TestNativeRemoteListsOnlyConsentingClients(t *testing.T) {
	posts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			if r.URL.Query().Get("ControllableByUserId") != "me" {
				t.Error("owner")
			}
			fmt.Fprint(w, `[{"Id":"one","UserId":"me","DeviceId":"tv","SupportsRemoteControl":true},{"Id":"two","UserId":"other","DeviceId":"other","SupportsRemoteControl":true}]`)
			return
		}
		switch r.URL.Path {
		case "/emby/Sessions/one/Playing/PlayPause":
		case "/emby/Sessions/one/Command":
			var body struct {
				Name      string
				Arguments map[string]string
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Name != "SendString" || body.Arguments["String"] != "hello" {
				t.Error("missing text")
			}

		case "/emby/Sessions/one/Playing":
			values := r.URL.Query()
			var body struct {
				ItemIds, PlayCommand string
				StartPositionTicks   int64
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || values.Get("ItemIds") != "42" || values.Get("PlayCommand") != "PlayNow" ||
				values.Get("StartPositionTicks") != "123" || body.ItemIds != "42" || body.PlayCommand != "PlayNow" || body.StartPositionTicks != 123 {
				t.Error("incomplete play request")
			}
		default:
			t.Error(r.URL.Path)
		}
		posts++
		w.WriteHeader(204)
	}))
	defer srv.Close()
	c, _ := newClient(srv.URL)
	defer c.cancel()
	c.user = "me"
	if _, err := c.embyRemote(command{Kind: "send", Event: "toggle", ID: digest("one\x00tv")}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.embyRemote(command{Kind: "send", Event: "toggle", ID: digest("two\x00other")}); err == nil {
		t.Fatal("unexpected target")
	}
	if _, err := c.embyRemote(command{Kind: "send", Event: "play", Text: "42", Position: 123, ID: digest("one\x00tv")}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.embyRemote(command{Kind: "send", Event: "search", Text: "hello", ID: digest("one\x00tv")}); err != nil {
		t.Fatal(err)
	}
	if posts != 3 {
		t.Fatal(posts)
	}
}

func TestTVReceiverCommands(t *testing.T) {
	cases := []struct {
		kind, fields string
		want         tvEvent
	}{
		{"GeneralCommand", `"Name":"MoveDown"`, tvEvent{Action: "down"}},
		{"Playstate", `"Command":"PlayPause"`, tvEvent{Action: "toggle"}},
		{"Playstate", `"Command":"Seek","SeekPositionTicks":335000000`, tvEvent{Action: "seekTo", Position: 33500}},
		{"Playstate", `"Command":"Seek"`, tvEvent{}},
		{"GeneralCommand", `"Name":"SendString","Arguments":{"String":" 大海 "}`, tvEvent{Action: "search", Value: "大海"}},
		{"Play", `"PlayCommand":"PlayNow","ItemIds":[123],"StartPositionTicks":9999`, tvEvent{Action: "play", Value: "123", Position: 9999}},
		{"Play", `"PlayCommand":"PlayNow","ItemIds":["a-42"]`, tvEvent{Action: "play", Value: "a-42"}},
		{"Play", `"PlayCommand":"PlayNow","ItemIds":["https://ignore.invalid"]`, tvEvent{}},
		{"Play", `"PlayCommand":"PlayNow","ItemIds":["1","2"]`, tvEvent{}},
		{"GeneralCommand", `"Name":"SendKey"`, tvEvent{}},
	}
	for _, v := range cases {
		b := []byte(fmt.Sprintf(`{"MessageType":"%s","Data":{"ControllingUserId":"owner",%s}}`, v.kind, v.fields))
		if event := decodeTVEvent(b, "owner"); event != v.want {
			t.Errorf("%s %v", v.kind, event)
		}
		if event := decodeTVEvent(b, "other"); event.Action != "" {
			t.Error("wrong user")
		}
	}
}
