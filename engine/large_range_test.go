package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLargeWindows(t *testing.T) {
	for _, tc := range []struct {
		size, duration, steady int64
		maxSegments            int
	}{{23251841223, 7144, 256, 90}, {100 << 30, 7200, 512, 220}, {20 << 30, 14400, 224, 100}, {50 << 30, 0, 512, 110}} {
		for _, kind := range []storageKind{storageLocal, storageUnknown, legacyLocal} {
			s := &stream{sizeHint: tc.size}
			s.session.Duration = tc.duration * 10_000_000
			s.session.Container = "mkv"
			start := int64(0)
			var steps []int64
			for start < tc.size {
				_, end, open := s.rangeRequest(start, s.size, kind)
				delta := end - start
				if open || delta <= 0 || delta > maxSmartRange || end > tc.size {
					t.Fatal("unbounded", start, end)
				}
				if len(steps) == 0 && delta != 4*mib {
					t.Fatal(delta)
				}
				if len(steps) > 6 && end < tc.size && delta != tc.steady*mib {
					t.Fatal("steady", delta/mib)
				}
				steps = append(steps, delta/mib)
				s.size = tc.size
				s.policy.next = end
				s.policy.run = min(5, s.policy.run+1)
				s.policy.kind = kind
				start = end
			}
			if len(steps) > tc.maxSegments {
				t.Fatal(len(steps))
			}
			if kind == storageLocal {
				t.Logf("size=%d segments=%d first MiB=%v", tc.size, len(steps), steps[:7])
			}
			if end := s.rangeEnd(300*mib, tc.size, kind); end > 308*mib {
				t.Fatal("seek", end)
			}
			if s.rangeEnd(300*mib, 301*mib, kind) != 301*mib {
				t.Fatal("cached gap")
			}
			s.bounded = true
			if s.rangeEnd(300*mib, tc.size, storageCloud) > 332*mib {
				t.Fatal("bounded")
			}
		}
	}
	for _, kind := range []storageKind{storageCloud, legacyCloud, storageFull} {
		for _, hint := range []int64{0, 213, 100 << 30} {
			s := &stream{sizeHint: hint}
			_, end, open := s.rangeRequest(0, 0, kind)
			if open || end > maxSmartRange || end < 128*mib {
				t.Fatal("cloud", hint, end, open)
			}
		}
	}
}
func TestAndroidEpisodesAndVersion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		args := r.URL.Query()
		switch r.URL.Path {
		case "/emby/Shows/show/Episodes":
			if args.Get("Limit") != "20" || args.Get("StartIndex") != "183" || args.Get("SeasonId") != "one" {
				t.Error(r.URL.Path, args.Get("Limit"))
			}
			rows := []item{}
			for i := 1; i <= 203; i++ {
				rows = append(rows, item{Id: fmt.Sprint(i), IndexNumber: i})
			}
			json.NewEncoder(w).Encode(itemPage{Items: rows, TotalRecordCount: 203})
		case "/emby/Items/a/PlaybackInfo":
			var payload map[string]any
			json.NewDecoder(r.Body).Decode(&payload)
			if payload["IsPlayback"] != false || payload["MediaSourceId"] != "v2" {
				t.Error("not read-only")
			}
			fmt.Fprint(w, `{"MediaSources":[{"Id":"v1"},{"Id":"v2","DirectStreamUrl":"secret","Bitrate":26000000,"MediaStreams":[{"Type":"Subtitle","Index":22,"IsExternal":true,"DeliveryUrl":"secret"}]}]}`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c, _ := newClient(srv.URL)
	c.user = "u"
	page, e := c.query(command{Kind: "episode-page", ID: "one", Series: "show", Offset: 183, Text: "200"}, "")
	if e != nil || len(page.Items) != 20 || page.Items[19].IndexNumber != 203 {
		t.Fatal(e, page)
	}
	v, e := c.sourceTracks(command{ID: "a", Source: "v2"})
	if e != nil {
		t.Fatal(e)
	}
	row := v.(source)
	if row.Bitrate != 26000000 || row.DirectStreamUrl != "" || row.MediaStreams[0].DeliveryUrl != "" || row.MediaStreams[0].Index != 22 {
		t.Fatal("wrong or unsanitized version")
	}
}
