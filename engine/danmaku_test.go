package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDanmuLocalDocumentNeedsNoNetwork(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the native Windows file picker")
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	c := discoveryClient(t, "https://library.invalid")
	c.http.Transport = edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
		t.Fatal("file import enabled network")
		return nil, nil
	})
	if _, err := selectDanmuFile("../lp-dm-example.tmp"); err == nil {
		t.Fatal("accepted path")
	}
	const name = "lp-dm-example.tmp"
	if err := os.WriteFile(filepath.Join(dir, name), []byte("<i><d p=\"1,1,25,1\">导入</d></i>"), 0600); err != nil {
		t.Fatal(err)
	}
	v, err := c.danmaku(command{ID: "ep1", Kind: "file", Text: name})
	if err != nil || !v.Enabled || len(v.Lines) != 1 || v.Lines[0].Text != "导入" {
		t.Fatal(v, err)
	}
	if v, err = c.danmaku(command{ID: "ep2", Kind: "auto"}); err != nil || v.Enabled || len(v.Lines) != 0 {
		t.Fatal(v, err)
	}
}

func TestDanmuTimingAcrossFormats(t *testing.T) {
	// The same stream can arrive in different orders and contain duplicates.
	// Preserve sub-second entry times, including a burst in one video frame.
	xml := `<i><d p="2.003,1,25,16777215">后</d>
		<d p="0.240,1,25,16777215">先</d>
		<d p="0.237,1,25,16777215">先</d>
		<d p="0.253,1,25,255">中</d></i>`
	data := `{"comments":[{"p":"0.237,1,16777215,u","m":"先"},
		{"p":"0.253,1,255,u","m":"中"},{"p":"2.003,1,16777215,u","m":"后"}]}`
	want := []danmuLine{
		{At: 237, Mode: 1, Color: 0xffffff, Text: "先"},
		{At: 253, Mode: 1, Color: 255, Text: "中"},
		{At: 2003, Mode: 1, Color: 0xffffff, Text: "后"},
	}
	for name, input := range map[string]string{"xml": xml, "json": data} {
		lines, err := parseDanmu([]byte(input))
		if err != nil || len(lines) != len(want) {
			t.Fatalf("%s: %v %v", name, lines, err)
		}
		for i := range want {
			if lines[i] != want[i] {
				t.Errorf("%s[%d]: got %v, want %v", name, i, lines[i], want[i])
			}
		}
	}
}

func TestDanmuParse(t *testing.T) {
	xml := `<i>
      <d p="5,4,25,123,user">末尾</d>
      <d p="1.125,1,18,16711680">你好 &amp; 好</d>
      <d p="1.5,5,25,127">你好 &amp; 好</d>
      <d p="NaN,5,25,123">取消</d>
      <d p="-1,1,25,123">取消</d>
      <d p="1,9,25,123">取消</d>
    </i>`
	v, err := parseDanmu([]byte(xml))
	if err != nil || len(v) != 2 || v[0] != (danmuLine{At: 1125, Mode: 1, Color: 0xff0000, Text: "你好 & 好"}) || v[1].Mode != 4 {
		t.Fatalf("%+v %v", v, err)
	}
	var rows []string
	for i := 0; i < 30; i++ {
		rows = append(rows, fmt.Sprintf(`{"p":"1.1,5,888,u","m":"评论\n%d"}`, i))
	}
	data := `{"comments":[` + strings.Join(rows, ",") + `,{"p":"7.1,2,-1,u","m":"评论 0"}]}`
	v, err = parseDanmu([]byte(data))
	if err != nil || len(v) != 19 || v[0].Color != 888 || v[0].Text != "评论 0" || v[18].Color != 0xffffff || v[18].Mode != 1 {
		t.Fatalf("%+v %v", v, err)
	}
	for _, bad := range []string{"<html></html>", "<i><d>", `{"error":"login"}`, strings.Repeat("x", 6*mib+1)} {
		if _, err := parseDanmu([]byte(bad)); err == nil {
			t.Fatal("accepted invalid comments")
		}
	}
}

func TestDanmuOffLocalAndCache(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	c := discoveryClient(t, "https://library.invalid/path")
	n := 0
	c.http.Transport = edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
		n++
		if r.Header.Get("X-Emby-Token") != c.token || r.URL.Path != "/path/emby/api/danmu/ep/raw" {
			t.Fatal("invalid library request")
		}
		return calendarResponse(200, `<i><d p="2,1,25,1">本服</d></i>`), nil
	})
	for _, step := range []struct {
		kind    string
		n       int
		enabled bool
	}{
		{"auto", 0, false}, {"enable", 1, true}, {"auto", 1, true}, {"off", 1, false}, {"auto", 1, false}, {"enable", 2, true},
	} {
		v, e := c.danmaku(command{ID: "ep", Kind: step.kind})
		if e != nil || n != step.n || v.Enabled != step.enabled || (len(v.Lines) > 0) != step.enabled {
			t.Fatal(step.kind, v, e, n)
		}
	}
	if _, e := c.danmaku(command{ID: "../other", Kind: "enable"}); e == nil || n != 2 {
		t.Fatal("unsafe item id")
	}
}

func TestDanmuServiceMatchingAndPrivacy(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	c := discoveryClient(t, "https://library.invalid")
	for _, bad := range []string{"https://user:secret@host", "https://api.dandanplay.net", "https://host/?key=secret", "file:///tmp", "https://host#key"} {
		if _, e := danmuEndpoint(bad, false); e == nil {
			t.Fatal("accepted invalid endpoint")
		}
	}
	v, e := networkCommand(command{Kind: "danmu", Server: c.root.String(), Password: "https://danmu.invalid/private/api/v2/"})
	b, _ := json.Marshal(v)
	if e != nil || strings.Contains(string(b), "private") || !strings.Contains(string(b), `"DanmuEnabled":true`) {
		t.Fatal("service address not stored privately", e)
	}
	matched := false
	calls, download := 0, 0
	c.http.Transport = edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host == "library.invalid" {
			if r.Header.Get("X-Emby-Token") != c.token || r.URL.Path != "/emby/Users/1/Items/ep" {
				t.Fatal("missing item auth")
			}
			return calendarResponse(200, `{"Id":"ep","Type":"Episode","Name":"剧透标题","SeriesName":"追剧测试","ParentIndexNumber":2,"IndexNumber":3,"MediaSources":[{"Path":"private.mp4"}]}`), nil
		}
		if r.URL.Host != "danmu.invalid" || r.Header.Get("X-Emby-Token") != "" || r.Header.Get("X-Emby-Authorization") != "" || r.Header.Get("Authorization") != "" {
			t.Fatal("unexpected service request")
		}
		switch r.URL.Path {
		case "/private/api/v2/match":
			raw, _ := io.ReadAll(r.Body)
			if r.Method != "POST" || string(raw) != `{"fileName":"追剧测试 S02E03"}` {
				t.Fatal("unexpected data sent to service")
			}
			if matched {
				return calendarResponse(200, `{"isMatched":true,"matches":[{"episodeId":"9007199254740993","animeTitle":"追剧测试","episodeTitle":"第 3 集"}]}`), nil
			}
			return calendarResponse(200, `{"isMatched":true,"matches":[{"episodeId":9007199254740993,"animeTitle":"追剧测试"},{"episodeId":10,"animeTitle":"同名剧"}]}`), nil
		case "/private/api/v2/search/episodes":
			if r.URL.Query().Get("anime") != "原名" || r.URL.Query().Has("episode") {
				t.Fatal("wrong search")
			}
			return calendarResponse(200, `{"animes":[{"animeTitle":"原名","episodes":[{"episodeId":9007199254740993,"episodeTitle":"第 3 集"}]}]}`), nil
		case "/private/api/v2/comment/9007199254740993":
			download++
			return calendarResponse(200, `{"comments":[{"p":"1.5,5,334455,user","m":"好看"}]}`), nil
		default:
			t.Fatal("invalid path")
			return nil, nil
		}
	})
	if d, err := c.danmaku(command{ID: "ep", Kind: "auto"}); err != nil || !d.Custom || d.Enabled || calls != 0 {
		t.Fatal("auto before consent")
	}
	d, err := c.danmaku(command{ID: "ep", Kind: "enable"})
	if err != nil || len(d.Choices) != 2 || download != 0 {
		t.Fatal("ambiguous match auto-loaded", d, err)
	}
	d, err = c.danmaku(command{ID: "ep", Kind: "search", Text: "原名"})
	if err != nil || len(d.Choices) != 1 || d.Choices[0].ID != "9007199254740993" || !strings.Contains(d.Choices[0].Label, "第 3 集") || download != 0 {
		t.Fatal("manual choice", d, err)
	}
	if _, err = c.danmaku(command{ID: "ep", Kind: "select", Source: "../10"}); err == nil {
		t.Fatal("bad selector accepted")
	}
	d, err = c.danmaku(command{ID: "ep", Kind: "select", Source: d.Choices[0].ID})
	if err != nil || len(d.Lines) != 1 || d.Lines[0].Text != "好看" || download != 1 {
		t.Fatal("wrong choice", d, err)
	}
	matched = true
	d, err = c.danmaku(command{ID: "ep", Kind: "enable"})
	if err != nil || len(d.Lines) != 1 || download != 2 {
		t.Fatal("unique match not loaded", d, err)
	}
}

// A disabled device must never fall through to the local server, public
// catalogue, clipboard, file picker or saved providers, even after a cache hit.
func TestDanmuDeviceSwitch(t *testing.T) {
	isolate(t)
	c := discoveryClient(t, "https://library.invalid")
	c.http.Transport = edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("request while disabled: %v", r.URL.Host)
		return nil, nil
	})
	v := defaults()
	v.Directory = t.TempDir()
	if _, err := saveSettings(v); err != nil {
		t.Fatal(err)
	}
	change := func(kind string, on bool) settings {
		t.Helper()
		saved, err := dispatch(command{Op: "danmu-settings", Kind: kind, Save: on})
		if err != nil {
			t.Fatal(err)
		}
		return saved.(settings)
	}
	if s := change("master", false); !s.DanmuDisabled || !s.DanmuDefault || !s.PreloadNext {
		t.Fatal(s)
	}
	c.danmu.enabled = true
	for _, kind := range []string{"enable", "auto", "pick", "search", "link", "file", "local", "paste"} {
		got, err := c.danmaku(command{ID: "ep", Kind: kind})
		if err != nil || got.Enabled || got.Note == "" || len(got.Lines) > 0 || c.danmu.enabled {
			t.Fatal(kind, got, err)
		}
	}
	change("auto", false)
	if s := change("master", true); s.DanmuDefault || s.DanmuDisabled || s.Directory != v.Directory {
		t.Fatal(s)
	}
	if got, err := c.danmaku(command{ID: "ep", Kind: "auto"}); err != nil || got.Enabled {
		t.Fatal(got, err)
	}
}
