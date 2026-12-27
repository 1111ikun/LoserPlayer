package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestDanmuEditionEvidence(t *testing.T) {
	it := item{Type: "Episode", SeriesName: "三国演义", IndexNumber: 1, ParentIndexNumber: 1, ProductionYear: 1994}
	for _, tc := range []struct {
		work, episode  string
		direct, search bool
	}{
		{"三国演义(1994)【电视剧】from tencent", "【qq】 三国演义 第1集", true, true},
		{"三国演义 (1994)", "第1话 桃园三结义", true, true},
		{"三国演义 第一季（1994）", "S01E01", true, true},
		{"三国演义(1994)", "三国演义_01", true, true},
		{"三国演义", "第1集", true, false},
		{"三国演义(1994)", "未注明集数", true, false},
		{"三国演义(2018)【2D动漫】from iqiyi", "第1集", false, false},
		{"新三国(2010)【电视剧】from tencent", "第1集", false, false},
		{"三国演义(1994)【剧场版】from dandan", "第1集", false, false},
		{"三国演义 第二季(1994)", "第1话", false, false},
		{"三国演义(1994)", "S02E01", false, false},
		{"三国演义(1994)", "第11集", false, false},
	} {
		h := dmHit{AnimeTitle: tc.work, EpisodeTitle: tc.episode}
		if h.fits(it, it.SeriesName, false) != tc.direct || h.fits(it, it.SeriesName, true) != tc.search {
			t.Error(tc)
		}
	}
}

func TestWrongAutomaticEditionFallsBackToVerifiedEpisode(t *testing.T) {
	isolate(t)
	c := discoveryClient(t, "https://library.invalid")
	s := customSource("https://example.invalid/prefix/api/v2", "测试")
	calls := 0
	c.http.Transport = edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		switch r.URL.Path {
		case "/emby/Users/1/Items/ep":
			return calendarResponse(200, `{"Id":"ep","SeriesId":"show","Type":"Episode","SeriesName":"三国演义","IndexNumber":1,"ParentIndexNumber":1,"Name":"private.strm","ProductionYear":1995}`), nil
		case "/emby/Users/1/Items/show":
			return calendarResponse(200, `{"Id":"show","Type":"Series","ProductionYear":1994,"Name":"三国演义"}`), nil
		case "/prefix/api/v2/match":
			b, _ := io.ReadAll(r.Body)
			if string(b) != `{"fileName":"三国演义 S01E01"}` || strings.Contains(string(b), "private") {
				t.Error("not a short episode name or leaked path")
			}
			return calendarResponse(200, `{"isMatched":true,"matches":[{"episodeId":7,"animeTitle":"新三国(2010)【电视剧】from tencent","episodeTitle":"第1集"}]}`), nil
		case "/prefix/api/v2/search/episodes":
			return calendarResponse(200, `{"success":true,"animes":[{"animeTitle":"三国演义(2018)","episodes":[{"episodeId":9,"episodeTitle":"第1集"}]},{"animeTitle":"三国演义(1994)【电视剧】from 360","episodes":[{"episodeId":8,"episodeTitle":"第 01 集"}]}]}`), nil
		case "/prefix/api/v2/comment/8":
			return calendarResponse(200, `{"comments":[{"p":"0.1,1,123,user","m":"正确"}]}`), nil
		}
		t.Error("unexpected request", r.URL.Path)
		return calendarResponse(404, ""), nil
	})
	var v danmuView
	if e := c.parallelComments(t.Context(), command{ID: "ep", Kind: "auto"}, []dmProvider{s}, false, &v); e != nil || calls != 5 || len(v.Lines) != 1 {
		t.Fatal(e, calls, v)
	}
	db := &networkDB{}
	x, e := db.probeDanmu(t.Context(), c.root, c, s)
	if e != nil || calls != 7 || !strings.Contains(x.(map[string]any)["Notice"].(string), "测试集弹幕 1 条") {
		t.Fatal(x, e, calls)
	}
}

func TestDanmuServicesHandleInaccessibleAndEmpty(t *testing.T) {
	isolate(t)
	c := discoveryClient(t, "https://library.invalid")
	s := customSource("https://example.invalid/path/api/v2", "测试")
	c.http.Transport = edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Path, "/comment/") {
			return calendarResponse(404, `{"count":0,"comments":[]}`), nil
		}
		return calendarResponse(200, `{"success":false,"errorCode":1003,"errorMessage":"private"}`), nil
	})
	if _, err := (&networkDB{}).probeDanmu(t.Context(), c.root, c, s); err == nil || !strings.Contains(err.Error(), "1003") || strings.Contains(err.Error(), "private") {
		t.Fatal(err)
	}
	var v danmuView
	if e := c.customComments(t.Context(), command{Kind: "select", Source: "3"}, s, item{}, false, &v); e != nil || len(v.Lines) != 0 {
		t.Fatal(e, v)
	}
	if _, err := danmuEndpoint("https://github.com/example/project", false); err == nil {
		t.Fatal("repo accepted")
	}
	const root = "https://example.invalid/api/v1/test"
	if base, err := danmuEndpoint("\u200b"+root+"/\n\u200b", false); err != nil || base != root+"/api/v2" {
		t.Fatal(base, err)
	}
	db := &networkDB{}
	for n := 1; n <= maxCustomSources+1; n++ {
		name := fmt.Sprintf("测试%d", n)
		_, err := db.updateDanmu(command{Kind: "danmu-add", Text: name, Password: root + fmt.Sprint(n)})
		if (err == nil) != (n <= maxCustomSources) {
			t.Fatal(n, err)
		}
	}
	labels, _ := sourceLabels(db.dmProviders())
	raw, _ := json.Marshal(labels)
	if strings.Contains(string(raw), root) {
		t.Fatal("source path exported")
	}
}

func TestDanmuProbeStopsAfterSample(t *testing.T) {
	isolate(t)
	c := discoveryClient(t, "https://library.invalid")
	s := customSource("https://example.invalid/api/v2", "测试")
	content := `{"comments":[` + strings.Repeat(`{"p":"1,1,1,user","m":"测试"},`, 12000) + `{"p":"2,1,1,user","m":"测试2"}]}`
	body := strings.NewReader(content)
	calls := 0
	c.http.Transport = edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		if strings.HasSuffix(r.URL.Path, "/search/episodes") {
			return calendarResponse(200, `{"animes":[{"animeTitle":"三国演义(1994)","episodes":[{"episodeId":88,"episodeTitle":"第1集"}]}]}`), nil
		}
		if r.URL.Path != "/api/v2/comment/88" || r.URL.Query().Get("withRelated") != "false" {
			t.Error(r.URL.Path, r.URL.Query())
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(body)}, nil
	})
	x, err := (&networkDB{}).probeDanmu(t.Context(), c.root, c, s)
	if err != nil || calls != 2 || len(content)-body.Len() > 8192 || !strings.Contains(x.(map[string]any)["Notice"].(string), "抽样") {
		t.Fatal(x, err, calls, len(content)-body.Len())
	}
}
