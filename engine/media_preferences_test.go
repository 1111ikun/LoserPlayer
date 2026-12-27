package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDanmuGlobalSourceAndTMDB(t *testing.T) {
	isolate(t)
	const a = "https://a.invalid"
	const b = "https://b.invalid"
	change := func(host, kind, password, id string) map[string]any {
		t.Helper()
		got, err := networkCommand(command{Server: host, Kind: kind, Password: password, ID: id})
		if err != nil {
			t.Fatal(err)
		}
		return got.(map[string]any)
	}
	token := strings.Repeat("e", 32)
	change(a, "tmdb", token, "")
	change(a, "danmu-add", "https://local.invalid/secret/api/v2", "")
	v := change(b, "get", "", "")
	rows := v["DanmuSources"].([]dmLabel)
	if len(rows) != 3 || !rows[0].Custom || !rows[0].Preferred || v["TMDBEnabled"] != true {
		t.Fatal(v)
	}
	raw, _ := json.Marshal(v)
	if strings.Contains(string(raw), token) || strings.Contains(string(raw), "/secret") {
		t.Fatal("credentials in settings view")
	}
	change(b, "danmu-toggle", "", rows[0].ID)
	change(b, "tmdb-clear", "", "")
	got := change(a, "get", "", "")
	if got["TMDBEnabled"] != false || got["DanmuSources"].([]dmLabel)[0].Enabled {
		t.Fatal(got)
	}
}

func TestDanmuMergeLegacyProviders(t *testing.T) {
	first := customSource("https://first.invalid/api/v2", "first")
	signed := first
	signed.Auth = &dmAuth{AppID: "test", AppSecret: "secret"}
	next := customSource("https://second.invalid/api/v2", "second")
	db := networkDB{
		TMDB:         map[string]string{"b": "second", "a": "first"},
		DanmuSources: map[string][]dmProvider{"a": append([]dmProvider{first}, builtinSources()...), "b": {signed, next}},
		Servers:      map[string]routeRules{"a": {Video: "node-a"}, "b": {Video: "node-b"}},
	}
	db.migrateMediaSettings()
	db.migrateMediaSettings()
	snapshot := db.clone()
	rows := snapshot.dmProviders()
	if len(rows) != 4 || rows[0].Auth == nil || rows[0].Auth.AppID != "test" || rows[3].ID != next.ID || snapshot.TMDBToken != "first" || db.TMDB != nil || db.DanmuSources != nil {
		t.Fatal("migration lost sources or credentials")
	}
	if snapshot.Servers["a"].Video != "node-a" || snapshot.Servers["b"].Video != "node-b" {
		t.Fatal("routes became global")
	}
}

func TestDanmuPercentMigrationAndLiveSettings(t *testing.T) {
	isolate(t)
	path, err := settingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	for old, want := range map[int]int{14: 77, 18: 100, 22: 123, 26: 146} {
		if err = os.WriteFile(path, []byte(fmt.Sprintf(`{"DanmuStyle":{"Size":%d}}`, old)), 0600); err != nil {
			t.Fatal(err)
		}
		v, err := readSettings()
		if err != nil || v.DanmuStyle.Scale != want || v.DanmuStyle.Size != 0 || v.DanmuStyle.Monochrome || !v.DanmuStyle.ConvertFaces {
			t.Fatal(old, v.DanmuStyle, err)
		}
	}
	prefs := defaults()
	prefs.DanmuStyle.Words = "[微笑]"
	prefs.DanmuStyle.Scale = 83
	if _, err = dispatch(command{Op: "danmu-settings", Kind: "style", Settings: prefs}); err != nil {
		t.Fatal(err)
	}
	if _, err = dispatch(command{Op: "danmu-settings", Kind: "colors", Save: false}); err != nil {
		t.Fatal(err)
	}
	if _, err = dispatch(command{Op: "danmu-settings", Kind: "faces", Save: false}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{50, 170, 113, -1, 0, 49, 171} {
		_, err := dispatch(command{Op: "danmu-settings", Kind: "scale", Offset: n})
		if (err == nil) != (n >= 50 && n <= 170) {
			t.Fatal(n, err)
		}
	}
	if _, err = dispatch(command{Op: "save-settings", Kind: "preferences", Settings: defaults()}); err != nil {
		t.Fatal(err)
	}
	v, err := readSettings()
	if err != nil || v.DanmuStyle.Scale != 113 || !v.DanmuStyle.Monochrome || v.DanmuStyle.ConvertFaces || v.DanmuStyle.Words != "[微笑]" {
		t.Fatal(v.DanmuStyle, err)
	}
}

func TestDanmuFaceTagsAndColors(t *testing.T) {
	raw := `<i><d p="1,1,25,1122867">好[微笑][tv_doge][小电视_笑哭][未知表情]👨‍👧</d><d p="2,4,25,0">[第3集]</d></i>`
	rows, err := parseDanmu([]byte(raw))
	if err != nil || len(rows) != 2 || rows[0].FaceText != "好🙂[tv_doge]😂[未知表情]👨‍👧" || rows[0].Color != 0x112233 || !strings.Contains(rows[0].Text, "[微笑]") || rows[1].FaceText != "" || rows[1].Text != "[第3集]" {
		t.Fatal(rows, err)
	}
	test := `{"comments":[{"p":"1,1,0","m":"[tv_gif_吃瓜][2233娘_笑哭]"}]}`
	rows, err = parseDanmu([]byte(test))
	if err != nil || len(rows) != 1 || rows[0].FaceText != "🍉😂" || rows[0].Color != 0 {
		t.Fatal(rows, err)
	}
}

func TestDanmuPublicNamesAndUnknownPacks(t *testing.T) {
	in := "[tv_呕吐][小电视_差评][2233娘_喝水][蛆音娘_扶额][眨眼][獅子][微笑的猫][明日方舟_敬礼]"
	if got := expandDanmuFaces(in); got != "🤮👎🥤🤦😉🦁😸🫡" {
		t.Fatal(got)
	}
	original := "[doge][tv_doge][电影][第2集][原名_微笑]👨‍👧[付费_亲亲]"
	if got := expandDanmuFaces(original); got != original {
		t.Fatal(got)
	}
	if len(emojiNames()) < 500 {
		t.Fatal("missing CLDR data")
	}
}

func TestBannerLookupUsesParentAndFiltersUnexpectedRows(t *testing.T) {
	isolate(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch strings.TrimPrefix(r.URL.Path, "/emby") {
		case "/Users/1/Items":
			if r.URL.Query().Get("Ids") != "show1,show2" {
				t.Errorf("unexpected query %s", r.URL.RawQuery)
			}
			fmt.Fprint(w, `{"Items":[{"Id":"show1","Type":"Series","UserData":{"IsFavorite":true}},{"Id":"show2","Type":"Episode"},{"Id":"unrelated","Type":"Series"}]}`)
		case "/Users/1/Items/show2":
			fmt.Fprint(w, `{"Id":"show2","Type":"Series","UserData":{"IsFavorite":false}}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := discoveryClient(t, srv.URL)
	page, err := c.bannerSeries("show1,show2")
	if err != nil || len(page.Items) != 2 || !page.Items[0].UserData.IsFavorite || page.Items[1].Id != "show2" || page.Items[1].UserData.IsFavorite {
		t.Fatal(page, err)
	}
	if _, err = c.bannerSeries("../show"); err == nil {
		t.Fatal("accepted invalid series ID")
	}
}

func TestDanmuPlatformNames(t *testing.T) {
	for in, want := range map[string]string{
		"[捂脸2][龇牙][出窍][OH]":                "🤦😁👻😮",
		"［旺柴］【哭】〖笑〗[求爆更]":                  "🐶😢😄🙏",
		"[笑哭N][撒花N][吃瓜N][阿播哭哭]":            "😂🎉🍉😭",
		"[QQ_让我康康][微信_合十][喜人-笑拉]":          "👀🙏🤣",
		"[第12集]【正片】[笑哭X][unknown_吃瓜][123]": "[第12集]【正片】[笑哭X][unknown_吃瓜][123]",
		"【笑哭]［哭】#致敬#🥰[null]":               "【笑哭]［哭】#致敬#🥰[null]",
	} {
		if got := expandDanmuFaces(in); got != want {
			t.Errorf("expandDanmuFaces(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBiliDanmuResourceIDs(t *testing.T) {
	const smile = "c5436c6806c32b28d471bb23d42f0f8f164a187a"
	if len(biliLiveFaces) != 82 {
		t.Fatal("incomplete Bilibili live resource table")
	}
	for id, name := range biliLiveFaces {
		want := expandDanmuFaces("[" + name + "]")
		if got := expandDanmuFaces(strings.ToUpper(id)); got != want {
			t.Errorf("resource %q = %q, want %q", name, got, want)
		}
	}
	xml := `<i><d p="1,1,25,127" resource_id="` + smile + `"/><d resourceId="` + smile + `" p="2,1,25,9">原文</d><d p="3,1,25,0">［旺柴］</d></i>`
	json := `{"comments":[{"p":"1,1,127","resourceId":"` + smile + `"},{"p":"2,1,9","resource_id":23,"m":"原文"},{"p":"3,1,0","m":"［旺柴］"},{"p":"4,1,0","resource_id":"unknown"}]}`
	for _, source := range []string{xml, json} {
		rows, err := parseDanmu([]byte(source))
		if err != nil || len(rows) != 3 || rows[0].Text != "[笑哭]" || rows[0].FaceText != "😂" || rows[0].Color != 127 || rows[1].Text != "原文" || rows[1].FaceText != "" || rows[2].FaceText != "🐶" {
			t.Fatal(rows, err)
		}
	}
	unknown := strings.Repeat("0", 40)
	if got := expandDanmuFaces("[" + smile + "]" + "[" + unknown + "]"); got != "😂["+unknown+"]" {
		t.Fatal(got)
	}
}
