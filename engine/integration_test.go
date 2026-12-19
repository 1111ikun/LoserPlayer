package main

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Run with LP_TEST_BIN and LP_TEST_MEDIA. The Rust binary loads the real
// decoder, this engine as a shared library, and a temporary Emby fixture.
func TestDecoder(t *testing.T) {
	bin, file := os.Getenv("LP_TEST_BIN"), os.Getenv("LP_TEST_MEDIA")
	if bin == "" || file == "" {
		t.Skip("real decoder test: see README")
	}
	var mu sync.Mutex
	var events []string
	var subtitle atomic.Bool
	start, _ := strconv.ParseInt(os.Getenv("LP_RESUME_TICKS"), 10, 64)
	container := strings.TrimPrefix(filepath.Ext(file), ".")
	codec := os.Getenv("LP_TEST_SUB")
	if codec == "" {
		codec = "srt"
	}
	proxyMode := os.Getenv("LP_TEST_PROXY")
	begin := time.Now()
	node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != "" || r.Header.Get("X-Emby-Authorization") != "" || r.URL.RawQuery != "sig=ok" {
			t.Error("panel credentials leaked or changed target")
		}
		t.Log(time.Since(begin).Round(time.Millisecond), "upstream:", r.Header.Get("Range"))
		http.ServeFile(w, r, file)
	}))
	defer node.Close()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/test/emby/Users/AuthenticateByName" && r.Header.Get("X-Emby-Token") != "fixture" {
			t.Error("missing token")
		}
		switch r.URL.Path {
		case "/test/emby/Users/AuthenticateByName":
			fmt.Fprint(w, `{"AccessToken":"fixture","User":{"Id":"u"}}`)
		case "/test/emby/Items/video/PlaybackInfo":
			var in map[string]any
			json.NewDecoder(r.Body).Decode(&in)
			if in["IsPlayback"] != true || in["MediaSourceId"] != "v1" || in["EnableTranscoding"] != false {
				t.Error("not direct play")
			}
			if in["StartTimeTicks"] != float64(start) || (start > 0 && in["SubtitleStreamIndex"] != float64(2)) || (start == 0 && in["SubtitleStreamIndex"] != nil) {
				t.Error("invalid resume or subtitle selection")
			}
			fmt.Fprintf(w, `{"PlaySessionId":"p","MediaSources":[{"Id":"v1","Container":%q,"DirectStreamUrl":"/Videos/video/stream?Static=true","MediaStreams":[{"Type":"Subtitle","Index":2,"IsExternal":true,"DeliveryUrl":"/sub.srt","Codec":%q}]}]}`, container, codec)
		case "/test/sub.srt":
			subtitle.Store(true)
			switch codec {
			case "ass":
				fmt.Fprint(w, testASS)
				return
			case "pgssub":
				w.Write(testSUP())
				return
			}
			fmt.Fprint(w, "1\n00:00:00,010 --> 00:00:29,999\nLoser Player\n")
		case "/test/Videos/video/stream":
			if proxyMode == "same" {
				w.Header().Del("Content-Type")
				http.ServeFile(w, r, file)
				return
			}
			w.Header().Set("Cache-Control", "private, max-age=1800")
			http.Redirect(w, r, node.URL+"/v1/stream/movie?sig=ok", 302)
		default:
			var event map[string]any
			json.NewDecoder(r.Body).Decode(&event)
			if event["PlaySessionId"] != "p" || event["MediaSourceId"] != "v1" {
				t.Error("session mismatch")
			}
			mu.Lock()
			events = append(events, strings.TrimPrefix(r.URL.Path, "/test/emby/Sessions/"))
			mu.Unlock()
			w.WriteHeader(204)
		}
	}))
	tlsEntry := os.Getenv("LP_TEST_TLS_ENTRY") == "1"
	if tlsEntry {
		srv.StartTLS()
	} else {
		srv.Start()
	}
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--ignored", "--nocapture", "smoke")
	cmd.Env = append(os.Environ(), "LP_TEST_URL="+srv.URL+"/test", "XDG_CONFIG_HOME="+t.TempDir())
	if tlsEntry {
		// Only this child process trusts the isolated fixture certificate.
		ca := filepath.Join(t.TempDir(), "fixture-ca.pem")
		if e := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0600); e != nil {
			t.Fatal(e)
		}
		cmd.Env = append(cmd.Env, "SSL_CERT_FILE="+ca)
	}
	var entry, redirect *atomic.Int64
	if proxyMode != "" {
		var proxy string
		proxy, entry, redirect = decoderProxy(t, srv.URL, node.URL)
		cmd.Env = append(cmd.Env, "LP_TEST_NODE="+proxy)
	}
	out, err := cmd.CombinedOutput()
	t.Log(string(out))
	if err != nil {
		t.Fatal(err)
	}
	if entry != nil {
		t.Log("CONNECT bytes entry/CDN", entry.Load(), redirect.Load())
		if proxyMode == "same" && (entry.Load() < 16384 || redirect.Load() != 0) || proxyMode == "split" && (entry.Load() == 0 || redirect.Load() < 16384) {
			t.Fatal("media bypassed selected route")
		}
	}
	if !subtitle.Load() {
		t.Fatal("external subtitle not requested")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) < 2 || events[0] != "Playing" || events[len(events)-1] != "Playing/Stopped" {
		t.Fatal(events)
	}
}
