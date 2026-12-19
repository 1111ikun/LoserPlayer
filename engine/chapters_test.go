package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// Exercise the full authorized playback path. A missing extension on Emby and
// an explicitly empty chapter list on an alternate MG cut are different.
func TestChapterSelectionRetainsVersion(t *testing.T) {
	isolate(t)
	cfg := defaults()
	cfg.Directory = t.TempDir()
	if _, err := saveSettings(cfg); err != nil {
		t.Fatal(err)
	}
	var calls, ranges atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/video" && r.Method == "GET" && strings.HasPrefix(r.Header.Get("Range"), "bytes=0-") {
			ranges.Add(1)
			send(w, 0, mib-1, mib)
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/PlaybackInfo") || r.Header.Get("X-LoserPlayer-Chapters") != "" {
			t.Error("unexpected request", r.URL.Path)
			w.WriteHeader(400)
			return
		}
		calls.Add(1)
		fmt.Fprint(w, `{"PlaySessionId":"p","MediaSources":[
 {"Id":"emby","DirectStreamUrl":"/video"},
 {"Id":"empty","DirectStreamUrl":"/video","Chapters":[]},
 {"Id":"native","ItemId":"second","DirectStreamUrl":"/video","Chapters":[{"Name":"ED","ImageTag":"image","ChapterIndex":17,"StartPositionTicks":900000000}]},
 {"Id":"mg","DirectStreamUrl":"/video","Chapters":[{"Name":"OP","MarkerType":"IntroStart","StartPositionTicks":33000000},{"Name":"正片","MarkerType":"IntroEnd","StartPositionTicks":93000000},{"MarkerType":"CreditsStart","StartPositionTicks":800000000}]}
 ]}`)
	}))
	defer server.Close()
	c, err := newClient(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	c.loginID = 5
	c.user = "alice"
	for _, tt := range []struct{ src, want string }{{"emby", "片头"}, {"empty", ""}, {"native", "ED"}, {"mg", "OP"}} {
		got, err := c.play(command{ID: "episode", Source: tt.src, Chapters: []chapter{{Name: "片头"}}})
		if err != nil {
			t.Fatal(err)
		}
		p := got.(playback)
		s := lookup(p.Key)
		live.Delete(p.Key)
		s.close()
		name := ""
		if len(p.Chapters) > 0 {
			name = p.Chapters[0].Name
		}
		if name != tt.want {
			t.Fatalf("version %s: %s", tt.src, name)
		}
		if name == "ED" && (p.ChapterItemID != "second" || p.Chapters[0].ChapterIndex == nil || *p.Chapters[0].ChapterIndex != 17 || p.Chapters[0].ImageTag != "image") {
			t.Fatalf("wrong chapter image %+v", p.Chapters)
		}
		if name == "OP" && (len(p.Chapters) != 3 || p.Chapters[1].StartPositionTicks != 93000000 || p.Chapters[2].MarkerType != "CreditsStart") {
			t.Fatalf("dropped Emby markers %+v", p.Chapters)
		}
	}
	if calls.Load() != 4 || ranges.Load() != 4 {
		t.Fatal("unexpected authorization / range count", calls.Load(), ranges.Load())
	}
}

func TestChapterFallbackSettings(t *testing.T) {
	isolate(t)
	cfg := defaults()
	if cfg.Intro != 30 || cfg.Credits != 0 || cfg.AutoIntro || cfg.AutoCredits {
		t.Fatal(cfg)
	}
	cfg.Directory = t.TempDir()
	cfg.Intro = 48
	cfg.Credits = 87
	if _, e := saveSettings(cfg); e != nil {
		t.Fatal(e)
	}
	got, e := readSettings()
	if e != nil || got.Credits != 87 || got.Intro != 48 {
		t.Fatal(got, e)
	}
	for _, v := range []int{-1, 3601} {
		cfg.Credits = v
		if cfg.validate() == nil {
			t.Fatal(v)
		}
	}
}
