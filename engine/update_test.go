package main

import (
	"archive/zip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func releaseFixture(t *testing.T, name string, payload []byte) (ed25519.PublicKey, []byte) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	row := releaseFile{Name: name, Size: int64(len(payload)), SHA256: fmt.Sprintf("%x", sha256.Sum256(payload))}
	desc := releaseDescription{RepositoryID: releasesRepoID, Version: "0.10.0", Notes: "更新内容", Files: map[string]releaseFile{"Windows": row, "Android Mobile": row, "Android TV": row, "Android Pad": row}}
	b, err := json.Marshal(desc)
	if err != nil {
		t.Fatal(err)
	}
	env, err := json.Marshal(releaseEnvelope{Data: b, Signature: ed25519.Sign(key, b)})
	if err != nil {
		t.Fatal(err)
	}
	return pub, env
}
func TestReleaseRepositoryIdentity(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	file := releaseFile{Name: "LoserPlayer-0.10.0-win-x64.zip", Size: 1, SHA256: strings.Repeat("a", 64)}
	for _, tc := range []struct {
		id     int64
		source string
		ok     bool
	}{
		{releasesRepoID, releasesRepo, true},
		{releasesRepoID, "renamed/LoserPlayer", true},
		{0, releasesRepo, false},
		{releasesRepoID + 1, releasesRepo, false},
	} {
		data, err := json.Marshal(map[string]any{
			"Repository": "legacy/LoserPlayer", "RepositoryID": tc.id, "SourceRepository": tc.source,
			"Files": map[string]releaseFile{"Windows": file}, "Version": "0.10.0",
		})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(releaseEnvelope{Data: data, Signature: ed25519.Sign(key, data)})
		if err != nil {
			t.Fatal(err)
		}
		if got, err := readRelease(raw, pub, "Windows", "0.7.9"); (err == nil) != tc.ok || got.Available != tc.ok {
			t.Fatalf("repo %d %s: %v", tc.id, tc.source, err)
		}
	}
}

func TestReleaseSelection(t *testing.T) {
	names := map[string]string{"Windows": "LoserPlayer-0.10.0-win-x64.zip", "Android Mobile": "LoserPlayer-0.10.0-alpha6-android-mobile.apk", "Android TV": "LoserPlayer-0.10.0-android-tv.apk", "Android Pad": "LoserPlayer-0.10.0-android-pad.apk"}
	for platform, name := range names {
		pub, b := releaseFixture(t, name, []byte("payload"))
		for client := range names {
			out, e := readRelease(b, pub, client, "0.9.9")
			if (e == nil) != (platform == client) || out.Available != (platform == client) || (out.Notes != "") != out.Available {
				t.Fatal(platform, client, out, e)
			}
		}
		for _, old := range []string{"0.10.0", "0.10.1", "2.0.0"} {
			if o, e := readRelease(b, pub, platform, old); e != nil || o.Available || o.Notes != "" {
				t.Fatal("downgrade", e)
			}
		}
		var env releaseEnvelope
		json.Unmarshal(b, &env)
		env.Data[2] ^= 1
		bad, _ := json.Marshal(env)
		if _, e := readRelease(bad, pub, platform, "0.9.9"); e == nil {
			t.Fatal("signature not checked")
		}
	}
	for _, v := range []string{"0.9.9/..", "01.3.2", "v1.2.3", "1.3", "1.+3.4", "1.2.3-beta"} {
		if _, ok := releaseVersion(v); ok {
			t.Fatal("invalid version accepted", v)
		}
	}
	for _, f := range []string{"../LoserPlayer-0.10.0-win-x64.zip", "LoserPlayer-0.10.0-../../x-android-tv.apk", "LoserPlayer-0.10.0-alpha1-android-mobile.apk"} {
		if releaseMatch(f, "Android TV", "0.10.0") {
			t.Fatal("unsafe file", f)
		}
	}
}

func TestPadWithoutLegacyPackage(t *testing.T) {
	pub, key, e := ed25519.GenerateKey(nil)
	if e != nil {
		t.Fatal(e)
	}
	desc := releaseDescription{RepositoryID: releasesRepoID, Version: "1.0.0"}
	b, _ := json.Marshal(desc)
	env, _ := json.Marshal(releaseEnvelope{Data: b, Signature: ed25519.Sign(key, b)})
	if got, e := readRelease(env, pub, "Android Pad", "1.0.0"); e != nil || got.Available || got.Name != "" {
		t.Fatal(got, e)
	}
	for _, platform := range []string{"Android Pad", "Android Mobile", "Android TV", "Windows"} {
		if _, e := readRelease(env, pub, platform, "0.9.9"); e == nil {
			t.Fatal(platform)
		}
	}
}

func TestStablePackages(t *testing.T) {
	for platform, suffix := range map[string]string{
		"Windows": "win-x64.zip", "Android Mobile": "android-mobile.apk", "Android TV": "android-tv.apk", "Android Pad": "android-pad.apk",
	} {
		if !releaseMatch("LoserPlayer-"+version+"-"+suffix, platform, version) {
			t.Errorf("cannot update %s", platform)
		}
	}
}

func TestReleaseDownload(t *testing.T) {
	const name = "LoserPlayer-0.10.0-win-x64.zip"
	const good = "valid package"
	pub, manifest := releaseFixture(t, name, []byte(good))
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != "" || r.Header.Get("X-Emby-Authorization") != "" || r.Header.Get("Referer") != "" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected header")
		}
		switch r.URL.Path {
		case "/latest/download/LoserPlayer.json":
			w.Write(manifest)
		case "/download/v0.10.0/" + name:
			switch attempts.Add(1) {
			case 1:
				fmt.Fprint(w, "short")
			case 2:
				fmt.Fprint(w, "wrong package")
			default:
				fmt.Fprint(w, good)
			}
		default:
			t.Error("unexpected url")
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	prefix := srv.URL + "/"
	ctx := context.Background()
	info, e := getRelease(ctx, srv.Client(), prefix, pub, "Windows", "0.9.0")
	if e != nil || !info.Available {
		t.Fatal(e)
	}
	for i := 0; i < 4; i++ {
		job := &updateJob{}
		path, e := downloadRelease(ctx, srv.Client(), prefix, info, dir, job)
		files, _ := os.ReadDir(dir)
		if i < 2 {
			if e == nil || len(files) != 0 {
				t.Fatal("unsafe partial or corrupt download", i)
			}
		} else if e != nil || job.done.Load() != info.Size || !matchesFile(path, info) || len(files) != 1 {
			t.Fatal(e)
		}
	}
	if attempts.Load() != 3 {
		t.Fatal("verified cache not reused")
	}
	if _, e := dispatch(command{Op: "update", Kind: "install", ID: "bogus"}); e == nil {
		t.Fatal("install allowed without download")
	}
}
func TestReleaseRedirect(t *testing.T) {
	from, _ := http.NewRequest("GET", "https://github.com/test", nil)
	for _, target := range []string{"http://github.com/x", "https://github.com.attacker.invalid", "https://x@github.com", "https://github.com:444", "https://gh-proxy.com/https://github.com/", "https://127.0.0.1/"} {
		req, _ := http.NewRequest("GET", target, nil)
		if releaseRedirect(req, []*http.Request{from}) == nil {
			t.Fatal(target)
		}
	}
	next, _ := http.NewRequest("GET", "https://release-assets.githubusercontent.com/test", nil)
	next.Header.Set("Referer", "test")
	if releaseRedirect(next, []*http.Request{from}) != nil || next.Header.Get("Referer") != "" {
		t.Fatal("cannot follow release redirect")
	}
}
func TestTransferRoutesIndependent(t *testing.T) {
	isolate(t)
	const panel = "http://panel.invalid:8912"
	var hits traffic
	via := addProxy(t, panel, testProxy(t, "isolated", &hits))
	options := updateOptions(false)
	if len(options) != 3 || options[2].ID != via {
		t.Fatal("missing node option")
	}
	c, _, _, closeRoute, e := releaseClient(context.Background(), via)
	if e != nil {
		t.Fatal(e)
	}
	defer closeRoute()
	resp, e := releaseGet(context.Background(), c, "http://update.invalid:8888/fetch")
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	if _, e := dispatch(command{Op: "network", Server: panel, Kind: "feed", Via: via, Password: "http://feed.invalid:8889/sub"}); e != nil {
		t.Fatal(e)
	}
	log := hits.read()
	if !strings.Contains(log, "isolated update.invalid:8888 /fetch") || !strings.Contains(log, "isolated feed.invalid:8889 /sub") {
		t.Fatal("bypassed node", log)
	}
	if _, _, _, _, e := releaseClient(context.Background(), "removed-node"); e == nil {
		t.Fatal("missing node failed open")
	}
	rules := netDo(t, command{Server: panel, Kind: "get"}).(map[string]any)["Rules"]
	if rules != (routeRules{}) {
		t.Fatal("transfer mutated media routes")
	}
}
func TestPlayerMirrorOptionsAndIsolation(t *testing.T) {
	isolate(t)
	routes := func(kind string) []transferOption {
		result, err := dispatch(command{Op: "update", Kind: kind})
		if err != nil {
			t.Fatal(err)
		}
		return result.(map[string]any)["Routes"].([]transferOption)
	}
	feed, player := routes("routes"), routes("release-routes")
	if len(feed) != 2 || feed[0].ID != "" || feed[1].ID != "cf" || len(player) != len(feed)+len(releaseMirrorHosts) {
		t.Fatal(feed, player)
	}
	for i, host := range releaseMirrorHosts {
		row := player[i+2]
		if row.ID != mirrorRoutePrefix+host || !strings.Contains(row.Name, host) {
			t.Fatal(row)
		}
		if _, _, err := transferTransport(&networkDB{}, row.ID); err == nil {
			t.Fatal("subscription accepted mirror")
		}
	}
	for _, id := range []string{"mirror:", "mirror:ghproxy.net/", "mirror:ghproxy.net.evil.invalid", "mirror:https://gh-proxy.org", "mirror:gh-proxy.org@invalid"} {
		if _, _, _, _, err := releaseClient(context.Background(), id); err == nil {
			t.Fatalf("accepted %s", id)
		}
	}
}

func TestPlayerMirrorDownloads(t *testing.T) {
	const name = "LoserPlayer-0.10.0-android-pad.apk"
	const payload = "verified pad update"
	pub, manifest := releaseFixture(t, name, []byte(payload))
	ctx := context.Background()
	for _, host := range releaseMirrorHosts {
		t.Run(host, func(t *testing.T) {
			c, prefix, label, dispose, err := releaseClient(ctx, mirrorRoutePrefix+host)
			if err != nil {
				t.Fatal(err)
			}
			defer dispose()
			if prefix != "https://"+host+"/"+releaseBase || !strings.Contains(label, host) || c.Transport.(*http.Transport).Proxy != nil {
				t.Fatal(prefix, label)
			}
			var downloads int
			c.Transport = edgeRoundTrip(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host != host || req.URL.Scheme != "https" || req.URL.User != nil || req.Header.Get("Referer") != "" || req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" || req.Header.Get("X-Emby-Token") != "" || req.Header.Get("X-Emby-Authorization") != "" {
					t.Fatal("unexpected request")
				}
				res := httptest.NewRecorder()
				switch req.URL.Path {
				case "/" + releaseBase + "latest/download/LoserPlayer.json":
					if req.URL.Query().Get("check") == "" || req.Header.Get("Cache-Control") != "no-cache" {
						t.Fatal("stale manifest request")
					}
					// The mirror returns a raw Location. http.Redirect would
					// clean its nested https:// into https:/ before sending it.
					res.Header().Set("Location", "/"+releaseBase+"download/v0.10.0/LoserPlayer.json")
					res.WriteHeader(http.StatusFound)
				case "/" + releaseBase + "download/v0.10.0/LoserPlayer.json":
					res.Write(manifest)
				case "/" + releaseBase + "download/v0.10.0/" + name:
					if req.URL.RawQuery != "" {
						t.Error("unexpected package query")
					}
					downloads++
					fmt.Fprint(res, payload)
				default:
					t.Fatalf("unexpected URL %v", req.URL)
				}
				return res.Result(), nil
			})
			if _, err := getRelease(ctx, c, prefix, pub, "Android Pad", "0.11.0"); err == nil {
				t.Fatal("stale gateway manifest")
			}
			info, err := getRelease(ctx, c, prefix, pub, "Android Pad", "0.9.0")
			if err != nil || !info.Available {
				t.Fatal(info, err)
			}
			path, err := downloadRelease(ctx, c, prefix, info, t.TempDir(), &updateJob{})
			if err != nil || downloads != 1 || !matchesFile(path, info) {
				t.Fatal(err)
			}
			from, _ := http.NewRequest("GET", prefix+"latest/download/LoserPlayer.json", nil)
			for _, other := range append([]string{"gh-proxy.com", "attacker.invalid"}, releaseMirrorHosts...) {
				if other == host {
					continue
				}
				next, _ := http.NewRequest("GET", "https://"+other+"/"+releaseBase, nil)
				if c.CheckRedirect(next, []*http.Request{from}) == nil {
					t.Fatal("gateway changed without selection", other)
				}
			}
		})
	}
}

func TestReleaseZipTraversal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.zip")
	f, _ := os.Create(path)
	writer := zip.NewWriter(f)
	entry, _ := writer.Create("LoserPlayer-0.10.0-win-x64/../cache/settings.json")
	entry.Write([]byte("bad"))
	writer.Close()
	f.Close()
	if _, e := unpackWindows(path, "0.10.0", dir); e == nil {
		t.Fatal("unsafe path")
	}
	list, _ := os.ReadDir(dir)
	if len(list) != 1 {
		t.Fatal("zip escaped stage")
	}
}
