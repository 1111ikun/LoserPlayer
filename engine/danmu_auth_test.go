package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestSignatureIsPerRequestAndExcludesQuery(t *testing.T) {
	a := dmAuth{"sample", "local-test"}
	r, _ := http.NewRequest("GET", "https://example.invalid/%64emo-prefix/api/v2/comment/123450001?withRelated=true", nil)
	if err := a.sign(r, time.Unix(1735689600, 0)); err != nil {
		t.Fatal(err)
	}
	if r.Header.Get("X-Signature") != "CyefRY81kbaVpAlVQjzEHrgZ/F4cm3kJWuVJqtjt6nI=" ||
		r.Header.Get("X-AppId") != "sample" || r.Header.Get("X-Timestamp") != "1735689600" || r.Header.Get("X-AppSecret") != "" {
		t.Fatal("unexpected signature headers")
	}
}

func TestPerProviderAuthStorage(t *testing.T) {
	u, _ := url.Parse("https://example.invalid")
	key := serverKey(u)
	db := &networkDB{}
	input := command{Kind: "danmu-add", Password: "https://api.dandanplay.net", Text: "官方"}
	for _, bad := range []*dmAuth{nil, {}, {"one", ""}, {"a\r\nb", "two"}, {"a", "a b"}} {
		input.DanmuAuth = bad
		if _, err := db.updateDanmu(key, input); err == nil {
			t.Fatal("invalid auth accepted")
		}
	}
	input.DanmuAuth = &dmAuth{"testapp", "do-not-return"}
	input.Password = "http://relay.invalid"
	if _, err := db.updateDanmu(key, input); err == nil {
		t.Fatal("clear text signing")
	}
	input.Password = "https://api.dandanplay.net"
	if _, err := db.updateDanmu(key, input); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(db)
	var restored networkDB
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	r := restored.dmProviders(key)[0]
	if r.Auth == nil || *r.Auth != *input.DanmuAuth || !r.official() {
		t.Fatal("missing saved credentials")
	}
	visible, _ := json.Marshal(restored.view(u, "", ""))
	if strings.Contains(string(visible), "testapp") || strings.Contains(string(visible), "do-not-return") || !strings.Contains(string(visible), `"Signed":true`) {
		t.Fatal("credential leak or missing status")
	}
	edit := command{Kind: "danmu-edit", ID: r.ID, Text: "新名称", DanmuAuth: &dmAuth{}}
	if _, err := restored.updateDanmu(key, edit); err != nil || *restored.dmProviders(key)[0].Auth != *input.DanmuAuth {
		t.Fatal("renaming must preserve credentials")
	}
	edit.Password = "https://other.invalid"
	if _, err := restored.updateDanmu(key, edit); err == nil {
		t.Fatal("signing keys cannot follow URL changes")
	}
	edit.DanmuAuth = nil
	if _, err := restored.updateDanmu(key, edit); err != nil || restored.dmProviders(key)[0].Auth != nil {
		t.Fatal("could not remove signing")
	}
}

func TestSignedDandanRoutes(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	c := discoveryClient(t, "https://library.invalid")
	s := customSource("https://stream.invalid/demo-prefix/api/v2", "测试")
	s.Auth = &dmAuth{"MyApp", "DemoSecret"}
	const prefix = "/demo-prefix/api/v2"
	const episode = "9007199254740999"
	calls := map[string]int{}
	c.http.Transport = edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
		path := strings.TrimPrefix(r.URL.Path, prefix)
		calls[path]++
		ts := r.Header.Get("X-Timestamp")
		signature := sha256.Sum256([]byte("MyApp" + ts + prefix + path + "DemoSecret"))
		if ts == "" || r.Header.Get("X-AppId") != "MyApp" || r.Header.Get("X-Signature") != base64.StdEncoding.EncodeToString(signature[:]) ||
			r.URL.Host != "stream.invalid" || r.Header.Get("X-AppSecret") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("X-Emby-Token") != "" {
			t.Error("wrong signature, host or leaked credentials", path)
		}
		switch path {
		case "/match":
			data, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(data), "示例 S01E02") || strings.Contains(string(data), "private") || r.Method != "POST" {
				t.Error("invalid match body")
			}
			return calendarResponse(200, `{"isMatched":true,"matches":[{"episodeId":`+episode+`}]}`), nil
		case "/search/episodes":
			if r.URL.Query().Get("anime") == "三国演义" {
				return calendarResponse(200, `{"animes":[{"animeTitle":"测试","episodes":[{"episodeId":1}]}]}`), nil
			}
			return calendarResponse(404, ""), nil
		case "/search/anime":
			return calendarResponse(200, `{"animes":[{"animeId":22,"animeTitle":"示例"}]}`), nil
		case "/bangumi/22":
			return calendarResponse(200, `{"bangumi":{"animeTitle":"示例","episodes":[{"episodeId":"`+episode+`","episodeTitle":"第 2 集"}]}}`), nil
		case "/comment/" + episode:
			if r.URL.Query().Get("withRelated") != "true" {
				t.Error("related comments not requested")
			}
			return calendarResponse(200, `{"comments":[{"p":"0.2,1,123,user","m":"成功"}]}`), nil
		}
		t.Error("unexpected endpoint", path)
		return calendarResponse(404, ""), nil
	})
	db := &networkDB{}
	if _, err := db.probeDanmu(t.Context(), c.root, c, s); err != nil {
		t.Fatal(err)
	}
	var v danmuView
	it := item{Type: "Episode", Name: "private", SeriesName: "示例", ParentIndexNumber: 1, IndexNumber: 2}
	if e := c.customComments(t.Context(), command{Kind: "auto"}, s, it, false, &v); e != nil || len(v.Lines) != 1 {
		t.Fatal(e, v)
	}
	var id string
	for _, kind := range []string{"search", "select", "select"} {
		v = danmuView{}
		if err := c.parallelComments(t.Context(), command{Kind: kind, Text: "示例", Source: id}, []dmProvider{s}, false, &v); err != nil {
			t.Fatal(err)
		}
		if len(v.Choices) == 1 {
			id = v.Choices[0].ID
		}
	}
	if len(v.Lines) != 1 || v.Lines[0].Text != "成功" || calls["/comment/"+episode] != 2 || len(calls) != 5 {
		t.Fatal(v, calls)
	}
}

func TestDanmuServiceErrors(t *testing.T) {
	c := discoveryClient(t, "https://library.invalid")
	s := customSource("https://example.invalid/secret/api/v2", "测试")
	for _, v := range []struct {
		status        int
		message, hint string
	}{
		{403, "Invalid Timestamp", "同步设备时间"}, {403, "Invalid Signature", "签名验证失败"},
		{403, "Missing Authentication Headers", "需要授权"}, {403, "private", "403"},
		{429, "", "429"}, {530, "", "530"},
	} {
		calls := 0
		c.http.Transport = edgeRoundTrip(func(r *http.Request) (*http.Response, error) {
			calls++
			resp := calendarResponse(v.status, fmt.Sprint("private"))
			resp.Header = make(http.Header)
			resp.Header.Set("X-Error-Message", v.message)
			return resp, nil
		})
		_, err := (&networkDB{}).probeDanmu(t.Context(), c.root, c, s)
		if err == nil || !strings.Contains(err.Error(), v.hint) || strings.Contains(err.Error(), "private") || calls != 1 {
			t.Fatal(err, calls)
		}
	}
}
