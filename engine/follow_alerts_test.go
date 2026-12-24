package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestAlertsArePerEpisodeAndIndependentFromRead(t *testing.T) {
	isolate(t)
	c := discoveryClient(t, "https://example.org")
	show := &followed{Show: item{Id: "s", Name: "追剧"}, Read: true}
	f := followFile{System: true, Shows: map[string]*followed{"s": show}}
	rows := []episodeState{{ID: "1", Season: 1, Number: 1}}
	show.merge(rows, 1)
	if f.alert().Token != "" {
		t.Fatal("initial import notified")
	}
	rows = append(rows, episodeState{ID: "2", Season: 1, Number: 2})
	show.merge(rows, 2)
	old := f.alert()
	if old.Token == "" || old.Text != "《追剧》更新了 1 集" {
		t.Fatal(old)
	}
	rows = append(rows, episodeState{ID: "3", Season: 1, Number: 3})
	show.merge(rows, 3)
	if err := writeFollowing(c, f); err != nil {
		t.Fatal(err)
	}
	ack := func(token string) followFile {
		t.Helper()
		if _, e := c.follow(command{Kind: "ack", Text: token}); e != nil {
			t.Fatal(e)
		}
		result, e := readFollowing(c)
		if e != nil {
			t.Fatal(e)
		}
		return result
	}
	if ack(old.Token).alert().Token == "" {
		t.Fatal("stale receipt swallowed new batch")
	}
	f = ack(f.alert().Token)
	if f.alert().Token != "" || c.followList(f).Unread != 1 {
		t.Fatal("OS receipt changed inbox")
	}
	rows[1].ID = "new-encode"
	rows = append(rows, episodeState{ID: "4", Season: 1, Number: 4})
	show = f.Shows["s"]
	show.merge(rows, 4)
	if f.alert().Text != old.Text || f.alert().Token == old.Token {
		t.Fatal("dedup failed")
	}
	for _, action := range []string{"mute", "mute", "quiet", "quiet", "read-all"} {
		v, e := c.follow(command{Kind: action, ID: "s"})
		if e != nil || v.(followView).Alert.Token != "" {
			t.Fatal(action, e)
		}
	}
}

func TestFollowCheckRequestBudget(t *testing.T) {
	isolate(t)
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		if r.URL.Query().Get("Limit") != "64" {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		fmt.Fprint(w, "[]")
	}))
	defer srv.Close()
	c := discoveryClient(t, srv.URL)
	now := time.Now()
	s := &followed{Checked: now.UnixMilli()}
	f := followFile{Shows: map[string]*followed{"s": s}}
	run := func(kind string, want int32) {
		t.Helper()
		if _, e := c.follow(command{Kind: kind}); e != nil {
			t.Fatal(e)
		}
		if count.Load() != want {
			t.Fatalf("%s made %d requests, expected %d", kind, count.Load(), want)
		}
	}
	write := func(age time.Duration) {
		f.Checked = now.Add(-age).UnixMilli()
		if e := writeFollowing(c, f); e != nil {
			t.Fatal(e)
		}
	}
	write(time.Hour * 3)
	run("list", 0)
	run("scheduled", 0)
	f.System = true
	s.Muted = true
	write(time.Hour * 3)
	run("scheduled", 0)
	s.Muted = false
	f.Quiet = true
	write(time.Hour * 3)
	run("scheduled", 0)
	f.Quiet = false
	write(14 * time.Minute)
	run("refresh", 0)
	write(16 * time.Minute)
	run("scheduled", 0)
	run("refresh", 1)
	run("refresh", 1)
	write(119 * time.Minute)
	run("scheduled", 1)
	write(121 * time.Minute)
	run("scheduled", 2)
	run("scheduled", 2)
}

func TestPlayerCaptionPersistence(t *testing.T) {
	isolate(t)
	d, e := captions(nil)
	if e != nil || d.Scale != 100 {
		t.Fatal(e, d)
	}
	want := captionStyle{130, 3, 4}
	if _, err := captions(&want); err != nil {
		t.Fatal(err)
	}
	for _, s := range []captionStyle{{59, 0, 0}, {201, 0, 0}, {180, -1, 0}, {120, 2, 5}, {107, 1, 1}} {
		if _, err := captions(&s); err == nil {
			t.Fatal("invalid style accepted", s)
		}
	}
	if got, e := captions(nil); e != nil || got != want {
		t.Fatal("style lost", got, e)
	}
}
