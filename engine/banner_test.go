package main

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testCover(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if e := jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h)), nil); e != nil {
		t.Fatal(e)
	}
	return b.Bytes()
}
func TestProviderIDIsOptional(t *testing.T) {
	for raw, want := range map[string]string{`{"tmdb":123}`: "123", `{"TMDB":"456","Other":[]}`: "456", `{"tmdb":0}`: "", `{"Tmdb":"../99"}`: "", `[]`: "", `{"Tmdb":{}}`: ""} {
		var row item
		if e := json.Unmarshal([]byte(`{"Id":"title","ProviderIds":`+raw+`}`), &row); e != nil || row.ProviderIds["Tmdb"] != want || len(row.ProviderIds) > 1 {
			t.Errorf("%s -> %+v", raw, row.ProviderIds)
		}
	}
}
func TestBannerOriginalAndInvalidImages(t *testing.T) {
	wide := testCover(t, 640, 360)
	if validBackdrop(testCover(t, 300, 400)) || validBackdrop([]byte("<html>busy")) {
		t.Fatal("portrait or malformed artwork")
	}
	var count int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count++
		if r.URL.Path != "/emby/Items/show/Images/Backdrop" || r.URL.RawQuery != "Tag=art" || r.Header.Get("X-Emby-Token") != "test" {
			t.Error("expected original library artwork")
		}
		w.Write(wide)
	}))
	defer server.Close()
	c, _ := newClient(server.URL)
	defer c.cancel()
	c.user, c.token = "member", "test"
	for range 2 {
		b, e := c.artwork(command{ID: "show", Kind: "Backdrop", Offset: 7, Text: "art"})
		if e != nil || !bytes.Equal(b, wide) {
			t.Fatal(e)
		}
	}
	if count != 1 {
		t.Fatal("duplicate fetch")
	}
}
func TestTMDBUsesSeriesIdentityAndKeepsCredentialsSeparate(t *testing.T) {
	c, _ := newClient("https://library.invalid")
	defer c.cancel()
	c.user, c.token = "member", "emby"
	var calls int
	data := testCover(t, 1024, 576)
	c.http.Transport = edgeRoundTrip(func(req *http.Request) (*http.Response, error) {
		calls++
		var body []byte
		auth := req.Header.Get("Authorization")
		if req.URL.Host != "library.invalid" && (req.Header.Get("X-Emby-Token") != "" || req.Header.Get("X-Emby-Authorization") != "") {
			t.Fatal("leaked media credentials")
		}
		switch req.URL.Host {
		case "library.invalid":
			if req.URL.Path != "/emby/Users/member/Items/series" || req.URL.Query().Get("Fields") != "ProviderIds" || req.Header.Get("X-Emby-Token") != "emby" {
				t.Fatal("wrong metadata query")
			}
			body = []byte(`{"Id":"series","Type":"Series","ProviderIds":{"Tmdb":"456"}}`)
		case "api.themoviedb.org":
			if auth != "Bearer a.b.c" || req.URL.Path != "/3/tv/456/images" {
				t.Fatal("incorrect provider request")
			}
			body = []byte(`{"id":456,"backdrops":[{"file_path":"//other.invalid/image.jpg","width":3840,"height":2160},{"file_path":"/text.jpg","width":3840,"height":2160,"iso_639_1":"en"},{"file_path":"/still.jpg","width":1920,"height":1080}]}`)
		case "image.tmdb.org":
			if auth != "" || req.URL.RawQuery != "" || req.URL.Path != "/t/p/original/still.jpg" {
				t.Fatal("incorrect CDN request")
			}
			body = data
		default:
			t.Fatal("unknown host")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body)), Header: http.Header{}}, nil
	})
	var record imageRecord
	result, err := c.tmdbBanner(command{Kind: "TMDBSeries", ID: "series"}, "a.b.c", 10*mib, &record)
	if err != nil || !bytes.Equal(result, data) || !record.save || calls != 3 {
		t.Fatal(err, calls)
	}
}
func TestBannerFailsClosedAndBacksOff(t *testing.T) {
	c, _ := newClient("https://library.invalid")
	defer c.cancel()
	c.http.Transport = edgeRoundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.themoviedb.org" || req.URL.Path != "/3/movie/123/images" {
			t.Fatal("unexpected outbound URL")
		}
		return &http.Response{StatusCode: 429, Body: io.NopCloser(strings.NewReader("limit")), Header: http.Header{"Retry-After": []string{"90"}}}, nil
	})
	if b, e := c.tmdbBanner(command{Kind: "TMDBMovie", ID: "item", Text: "123"}, "a.b.c", 10*mib, &imageRecord{}); e == nil || b != nil || c.tmdbAfter.Load() < time.Now().Unix()+85 {
		t.Fatal("no rate limit cooldown")
	}
	var db = networkDB{TMDB: map[string]string{serverKey(c.root): "private-read-token"}}
	view, _ := json.Marshal(db.view(c.root, "", ""))
	if bytes.Contains(view, []byte("private-read-token")) || !bytes.Contains(view, []byte("TMDBEnabled")) {
		t.Fatal("secret in network UI")
	}
	delete(db.clone().TMDB, serverKey(c.root))
	if db.TMDB[serverKey(c.root)] == "" {
		t.Fatal("mutable snapshot")
	}
	ctx, cancel := context.WithCancel(c.ctx)
	cancel()
	if _, _, e := c.tmdbGet(ctx, "https://example.invalid/", "a.b.c", 1024); e == nil {
		t.Fatal("token redirected")
	}
}
