package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestExternalFromDetailOnly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != "fixture" {
			t.Error("no Emby credentials")
		}
		switch r.URL.Path {
		case "/test/emby/Users/u/Items/m":
			fmt.Fprint(w, `{"Id":"m","MediaStreams":[{"Type":"Subtitle","Index":9,"Codec":"srt","DeliveryMethod":"External","DeliveryUrl":"/api/subtitles/m?path=m.chs.srt&api_key=private"}],"MediaSources":[{"Id":"one"}]}`)
		case "/test/emby/Items/m/PlaybackInfo":
			fmt.Fprint(w, `{"PlaySessionId":"p","MediaSources":[{"Id":"one","DirectStreamUrl":"/file","MediaStreams":[{"Type":"Audio","Index":1},{"Type":"Subtitle","SubtitleLocationType":"InternalStream","DeliveryMethod":"External","Index":3,"Codec":"srt","DeliveryUrl":"/embedded"}]}]}`)
		case "/test/file":
			send(w, 0, 7, 8)
		case "/test/emby/api/subtitles/m":
			if r.Header.Get("X-Loser-Subtitle-Format") != "original" {
				t.Error("MG original subtitle opt-in missing")
			}
			if r.URL.Query().Get("path") != "m.chs.srt" {
				t.Error("lost sidecar path")
			}
			fmt.Fprint(w, "WEBVTT\n\n00:00:00.100 --> 00:00:02.000\n你好\n")
		default:
			t.Error("unexpected route", r.URL.Path)
		}
	}))
	defer srv.Close()
	c, _ := newClient(srv.URL + "/test")
	c.user, c.token = "u", "fixture"
	d, err := c.detail("m")
	if err != nil {
		t.Fatal(err)
	}
	if x := d.(item).MediaSources[0].MediaStreams[0]; !x.IsExternal || x.DeliveryUrl != "" {
		t.Fatal("invalid detail")
	}
	if c.lastDetail.get("m", "two") != nil || c.lastDetail.get("n", "one") != nil {
		t.Fatal("cross-version subtitle")
	}
	p, err := c.play(command{ID: "m", Source: "one"})
	if err != nil {
		t.Fatal(err)
	}
	meta := p.(playback)
	defer dispatch(command{Key: meta.Key, Op: "close"})
	if meta.Subtitle != -2 || meta.AutoSubtitle == nil || *meta.AutoSubtitle != 9 || len(meta.SubTracks) != 1 {
		t.Fatal("selection mismatch")
	}
	b, _ := json.Marshal(meta)
	if strings.Contains(string(b), "private") {
		t.Fatal("credential exposed")
	}
	path, err := lookup(meta.Key).external(9)
	if err != nil || !strings.HasSuffix(path.(string), ".vtt") {
		t.Fatal("expected WebVTT", err)
	}
	if b, err := os.ReadFile(path.(string)); err != nil || !strings.Contains(string(b), "你好") {
		t.Fatal("bad data")
	}
}
