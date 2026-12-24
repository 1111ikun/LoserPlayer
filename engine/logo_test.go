package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestLogoArtwork(t *testing.T) {
	isolate(t)
	var count atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		if r.URL.Path != "/emby/Items/series/Images/Logo" || r.URL.Query().Get("Format") != "png" || r.URL.Query().Get("Tag") != "tag" {
			t.Error(r.URL.Path, r.URL.Query().Get("Format"))
		}
		dst := image.NewRGBA(image.Rect(0, 0, 256, 90))
		dst.Set(20, 20, color.White)
		if err := png.Encode(w, dst); err != nil {
			t.Error(err)
		}
	}))
	defer s.Close()
	c, err := newClient(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	q := command{ID: "series", Kind: "Logo", Offset: 5}
	if _, err := c.artwork(q); err == nil {
		t.Fatal("missing tag should not fetch")
	}
	q.Text = "tag"
	for i := 0; i < 2; i++ {
		data, err := c.artwork(q)
		if err != nil {
			t.Fatal(err)
		}
		art, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if _, _, _, alpha := art.At(0, 0).RGBA(); alpha != 0 {
			t.Error("lost transparency")
		}
	}
	if count.Load() != 1 {
		t.Errorf("got %d requests", count.Load())
	}
}
