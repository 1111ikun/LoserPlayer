package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDolbySignal(t *testing.T) {
	for _, tr := range []track{{Profile: "Dolby Vision 8.1"}, {VideoRangeType: "DOVIWithHDR10"}, {CodecTag: "dvh1"}, {DvProfile: []byte("5")}, {Codec: "dvhe"}, {Title: "杜比视界"}, {DvProfile: []byte(`"7"`)}} {
		tr.Type = "Video"
		if !hasDolbyVision([]track{tr}) {
			t.Errorf("not detected: %+v", tr)
		}
	}
	if hasDolbyVision([]track{{Type: "Audio", DisplayTitle: "Dolby Vision"}, {Type: "Video", VideoRangeType: "HDR10", VideoRange: "HDR", ColorTransfer: "smpte2084", DvProfile: []byte("0"), DisplayTitle: "4K Dolby Atmos"}}) {
		t.Error("HDR10 mistaken for DV")
	}
}

func TestWarmDetail(t *testing.T) {
	var gets atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/emby/Users/u/Items/movie" {
			t.Error("unexpected speculative playback")
			return
		}
		gets.Add(1)
		time.Sleep(25 * time.Millisecond)
		fmt.Fprint(w, `{"Id":"movie","Type":"Movie","MediaSources":[{"Id":"v","DirectStreamUrl":"/file?sig=secret","MediaStreams":[{"Index":1,"Type":"Subtitle","DeliveryUrl":"/sub?sig=secret","IsExternal":true}]}]}`)
	}))
	defer srv.Close()
	c, err := newClient(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	c.user = "u"
	defer c.cancel()
	var g sync.WaitGroup
	for range 4 {
		g.Go(func() {
			if _, e := c.metadata("movie"); e != nil {
				t.Error(e)
			}
		})
	}
	g.Wait()
	if c.lastDetail.get("movie", "v") != nil {
		t.Error("prefetch altered track selection")
	}
	for range 5 {
		g.Go(func() {
			x, e := c.detail("movie")
			if e != nil {
				t.Error(e)
				return
			}
			src := x.(item).MediaSources[0]
			if src.DirectStreamUrl != "" || src.MediaStreams[0].DeliveryUrl != "" {
				t.Error("exposed a private URL")
			}
		})
	}
	g.Wait()
	if gets.Load() != 1 || c.lastDetail.get("movie", "v")[0].DeliveryUrl == "" {
		t.Fatal("metadata not reused safely")
	}
	c.pages.reset()
	if _, e := c.detail("movie"); e != nil || gets.Load() != 2 {
		t.Fatal("stale detail after reset")
	}
}

const testASS = `[Script Info]
ScriptType: v4.00+
PlayResX: 640
PlayResY: 360
[V4+ Styles]
Format: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding
Style: Main,DejaVu Sans,32,&H00FFFFFF,&H0000FFFF,&H00000000,&H32000000,0,0,0,0,100,100,0,0,1,2,1,2,10,10,24,1
[Events]
Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text
Dialogue: 0,0:00:00.02,0:00:29.95,Main,,0,0,0,,{\fad(130,100)\move(100,260,340,260)\t(0,900,\fscx130)\k50}Loser Player
`

// A small complete PGS display set, white bitmap object on a 640x360 canvas.
func testSUP() []byte {
	var out bytes.Buffer
	part := func(pts uint32, typ byte, data []byte) {
		out.WriteString("PG")
		binary.Write(&out, binary.BigEndian, pts)
		binary.Write(&out, binary.BigEndian, uint32(0))
		out.WriteByte(typ)
		binary.Write(&out, binary.BigEndian, uint16(len(data)))
		out.Write(data)
	}
	for i := 0; i < 6; i++ {
		pts := uint32(i*90000 + 4500)
		part(pts, 0x16, []byte{2, 128, 1, 104, 0x10, 0, byte(i), 0x80, 0, 0, 1, 0, 0, 0, 0, 1, 40, 1, 40})
		part(pts, 0x17, []byte{1, 0, 1, 40, 1, 40, 0, 32, 0, 16})
		part(pts, 0x14, []byte{0, 0, 1, 235, 128, 128, 255})
		pixels := bytes.Repeat([]byte{0, 0xa0, 1, 0, 0}, 16)
		part(pts, 0x15, append([]byte{0, 0, 0, 0xc0, 0, 0, byte(4 + len(pixels)), 0, 32, 0, 16}, pixels...))
		part(pts, 0x80, nil)
	}
	return out.Bytes()
}

// Strictly local CONNECT test. Only the two servers created by TestDecoder
// are reachable. Count bytes from each origin to check the selected lane.
func decoderProxy(t *testing.T, panel, node string) (string, *atomic.Int64, *atomic.Int64) {
	t.Helper()
	// CONNECT supplies the authority only, including for an HTTPS entry.
	entry, err := url.Parse(panel)
	if err != nil {
		t.Fatal(err)
	}
	cdn, err := url.Parse(node)
	if err != nil {
		t.Fatal(err)
	}
	var direct, redirect atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" || (r.Host != entry.Host && r.Host != cdn.Host) {
			http.Error(w, "denied", 403)
			return
		}
		upstream, e := net.DialTimeout("tcp", r.Host, time.Second)
		if e != nil {
			t.Error(e)
			return
		}
		defer upstream.Close()
		downstream, buf, e := w.(http.Hijacker).Hijack()
		if e != nil {
			t.Error(e)
			return
		}
		defer downstream.Close()
		fmt.Fprint(buf, "HTTP/1.1 200 OK\r\n\r\n")
		buf.Flush()
		go func() { io.Copy(upstream, buf.Reader); upstream.(*net.TCPConn).CloseWrite() }()
		counter := &direct
		if r.Host == cdn.Host {
			counter = &redirect
		}
		b := make([]byte, 32768)
		for {
			n, err := upstream.Read(b)
			if n > 0 {
				counter.Add(int64(n))
				if _, e := downstream.Write(b[:n]); e != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &direct, &redirect
}
