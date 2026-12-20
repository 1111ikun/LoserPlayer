package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The release signing key is independent of the SSH and Android signing keys.
// Only a signed description is accepted, even from GitHub itself. Neither
// the front end nor an update manifest can specify an arbitrary URL or path.
const releasesRepo = "1111ikun/LoserPlayer"

// GitHub repository IDs survive owner renames. Only the built-in path above
// is used for HTTP. The v0.7.9 Repository field is a legacy identifier.
const releasesRepoID = 1503262019
const releasesKey = "ppFDvhSa98edYDQBkgeTlTZrKsRNVZWtX/3AFoJgH7A="
const releaseMirror = "https://gh-proxy.com"
const releaseBase = "https://github.com/" + releasesRepo + "/releases/"
const mirrorRoutePrefix = "mirror:"
const maxReleaseBytes = 384 << 20

// Only public release URLs can use these gateways. Route IDs are not URLs
// and are never looked up in the user's media or subscription configuration.
var releaseMirrorHosts = []string{"gh-proxy.org", "ghproxy.net"}

func mirrorLabel(host string) string { return "加速域名 · " + host }

func isReleaseMirror(u *url.URL) bool {
	if u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	return origin(u) == releaseMirror || slices.Contains(releaseMirrorHosts, strings.ToLower(u.Hostname()))
}

type releaseFile struct {
	Name, SHA256 string
	Size         int64
}
type releaseDescription struct {
	RepositoryID   int64
	Version, Notes string
	Files          map[string]releaseFile
}
type releaseInfo struct {
	releaseFile
	Current, Version, Notes, Route, Path string
	Available                            bool
}
type releaseEnvelope struct{ Data, Signature []byte }
type transferOption struct{ ID, Name string }

func updateOptions(player bool) []transferOption {
	list := []transferOption{{"", "本地直连"}, {"cf", "CF 优选"}}
	if player {
		for _, host := range releaseMirrorHosts {
			list = append(list, transferOption{mirrorRoutePrefix + host, mirrorLabel(host)})
		}
	}
	networkMu.Lock()
	db, err := loadNetwork()
	networkMu.Unlock()
	if err == nil {
		for _, s := range db.Sources {
			for _, n := range s.Nodes {
				label := n.Name
				if s.Link != "" {
					label += "  ·  " + s.Name
				}
				list = append(list, transferOption{n.ID, label})
			}
		}
	}
	return list
}

func releaseVersion(s string) ([3]int, bool) {
	var v [3]int
	fields := strings.Split(s, ".")
	if len(fields) != 3 {
		return v, false
	}
	for i, part := range fields {
		n, e := strconv.Atoi(part)
		if e != nil || n < 0 || n > 99999 || strconv.Itoa(n) != part {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

func releaseMatch(file, platform, v string) bool {
	prefix := "LoserPlayer-" + v
	if platform == "Windows" {
		return file == prefix+"-win-x64.zip"
	}
	suffix := map[string]string{"Android Mobile": "-android-mobile.apk", "Android TV": "-android-tv.apk", "Android Pad": "-android-pad.apk"}[platform]
	if suffix == "" || !strings.HasPrefix(file, prefix) || !strings.HasSuffix(file, suffix) {
		return false
	}
	tail := strings.TrimSuffix(strings.TrimPrefix(file, prefix), suffix)
	if tail == "" {
		return true
	}
	alpha := strings.TrimPrefix(tail, "-alpha")
	n, e := strconv.Atoi(alpha)
	return alpha != tail && e == nil && n > 0 && n <= 99 && strconv.Itoa(n) == alpha
}

func readRelease(b []byte, pub ed25519.PublicKey, platform, current string) (releaseInfo, error) {
	var env releaseEnvelope
	var desc releaseDescription
	var out releaseInfo
	if len(pub) != ed25519.PublicKeySize || json.Unmarshal(b, &env) != nil || !ed25519.Verify(pub, env.Data, env.Signature) {
		return out, errors.New("更新清单签名不正确，已停止更新")
	}
	if json.Unmarshal(env.Data, &desc) != nil || desc.RepositoryID != releasesRepoID || len(desc.Notes) > 4096 {
		return out, errors.New("更新清单与此播放器不匹配")
	}
	next, valid := releaseVersion(desc.Version)
	now, known := releaseVersion(current)
	if !valid || !known {
		return out, errors.New("版本格式错误")
	}
	file, included := desc.Files[platform]
	// The first Pad package was added after the initial release was signed.
	// A matching signed version needs no download. Never substitute a phone APK.
	if !included && platform == "Android Pad" && desc.Version == current {
		return releaseInfo{Version: current, Current: current}, nil
	}
	sum, e := hex.DecodeString(file.SHA256)
	if !releaseMatch(file.Name, platform, desc.Version) || file.Size <= 0 || file.Size > maxReleaseBytes || e != nil || len(sum) != sha256.Size {
		return out, errors.New("没有适用于当前设备的有效安装包")
	}
	out = releaseInfo{releaseFile: file, Current: current, Version: desc.Version}
	for i := range next {
		if next[i] != now[i] {
			out.Available = next[i] > now[i]
			break
		}
	}
	// Notes belong to the offered update, never to the installed version.
	if out.Available {
		out.Notes = strings.TrimSpace(desc.Notes)
	}
	return out, nil
}

type updateJob struct {
	cancel context.CancelFunc
	done   atomic.Int64
	total  atomic.Int64
}

var updates struct {
	sync.Mutex
	task  *updateJob
	key   int64
	ready releaseInfo
}

func updateCommand(q command) (any, error) {
	if q.Kind == "routes" || q.Kind == "release-routes" {
		return map[string]any{"Routes": updateOptions(q.Kind == "release-routes")}, nil
	}
	updates.Lock()
	if q.Kind == "cancel" || q.Kind == "progress" {
		defer updates.Unlock()
		var done, total int64
		if task := updates.task; task != nil && updates.key == q.Key {
			if q.Kind == "cancel" {
				task.cancel()
			}
			done, total = task.done.Load(), task.total.Load()
		}
		return map[string]int64{"Bytes": done, "Size": total}, nil
	}
	if q.Kind != "check" && q.Kind != "download" && q.Kind != "install" {
		updates.Unlock()
		return nil, errors.New("不支持的更新操作")
	}
	if updates.task != nil {
		updates.Unlock()
		return nil, errors.New("上次更新任务仍在结束，请稍后重试")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	job := &updateJob{cancel: cancel}
	updates.task, updates.key = job, q.Key
	updates.Unlock()
	defer func() { cancel(); updates.Lock(); updates.task = nil; updates.Unlock() }()
	if q.Kind == "install" {
		updates.Lock()
		ready := updates.ready
		updates.Unlock()
		if !ready.Available || q.ID != ready.SHA256 || !matchesFile(ready.Path, ready) {
			return nil, errors.New("请重新下载并校验更新文件")
		}
		return prepareInstall(ready)
	}
	client, prefix, label, closeRoute, err := releaseClient(ctx, q.Via)
	if err != nil {
		return nil, err
	}
	defer closeRoute()
	pub, _ := base64.StdEncoding.DecodeString(releasesKey)
	check, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	info, err := getRelease(check, client, prefix, pub, deviceLabel, version)
	if err != nil {
		return nil, err
	}
	info.Route = label
	if q.Kind == "check" {
		return info, nil
	}
	if !info.Available || q.ID != info.SHA256 {
		return nil, errors.New("可用版本已变化，请重新检查更新")
	}
	dir, e := updateFolder()
	if e != nil {
		return nil, e
	}
	info.Path, e = downloadRelease(ctx, client, prefix, info, dir, job)
	if e == nil {
		updates.Lock()
		updates.ready = info
		updates.Unlock()
	}
	return info, e
}

func releaseRedirect(r *http.Request, via []*http.Request) error {
	h := strings.ToLower(r.URL.Hostname())
	if len(via) == 0 || len(via) > 5 || r.URL.Scheme != "https" || r.URL.User != nil || (r.URL.Port() != "" && r.URL.Port() != "443") ||
		!(h == "github.com" || h == "release-assets.githubusercontent.com" || h == "objects.githubusercontent.com" || h == "github-releases.githubusercontent.com" || (origin(r.URL) == origin(via[0].URL) && isReleaseMirror(r.URL))) {
		return errors.New("不支持的更新地址")
	}
	r.Header.Del("Referer")
	return nil
}

func releaseClient(ctx context.Context, via string) (*http.Client, string, string, func(), error) {
	if host, ok := strings.CutPrefix(via, mirrorRoutePrefix); ok {
		if !slices.Contains(releaseMirrorHosts, host) {
			return nil, "", "", nil, errors.New("加速域名不可用，请重新选择线路")
		}
		tr := baseTransport()
		return &http.Client{Transport: tr, CheckRedirect: releaseRedirect},
			"https://" + host + "/" + releaseBase, mirrorLabel(host), tr.CloseIdleConnections, nil
	}
	if via == "cf" {
		target, _ := url.Parse(releaseMirror)
		rows := verifiedTransferIPs(ctx, target, nil, edgeCandidates, func(ip string) *http.Transport { return routeTransport(nil, ip) })
		if len(rows) == 0 {
			return nil, "", "", nil, errors.New("没有通过验证的 CF 线路，请改用节点或直连")
		}
		// Only pin the mirror host. Never send a GitHub redirect to a pinned IP.
		tr := routeTransport(nil, rows[0].IP)
		normal := baseTransport()
		c := &http.Client{Transport: feedTransport{releaseMirror, normal, tr}, CheckRedirect: releaseRedirect}
		return c, releaseMirror + "/" + releaseBase, "CF 优选 " + rows[0].IP, func() { tr.CloseIdleConnections(); normal.CloseIdleConnections() }, nil
	}
	label := "本地直连"
	var db *networkDB
	if via != "" {
		networkMu.Lock()
		data, e := loadNetwork()
		networkMu.Unlock()
		if e != nil {
			return nil, "", "", nil, e
		}
		db = data
		node, _ := db.find(via)
		label = node.Name
	}
	tr, dispose, e := transferTransport(db, via)
	if e != nil {
		return nil, "", "", nil, e
	}
	return &http.Client{Transport: tr, CheckRedirect: releaseRedirect}, releaseBase, label, dispose, nil
}

func releaseGet(ctx context.Context, c *http.Client, link string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return nil, errors.New("更新地址无效")
	}
	req.Header.Set("User-Agent", agent)
	req.Header.Set("Accept-Encoding", "identity")
	if isReleaseMirror(req.URL) && strings.HasSuffix(req.URL.Path, "/latest/download/LoserPlayer.json") {
		// Refresh the moving latest URL; leave immutable package URLs cacheable.
		req.Header.Set("Cache-Control", "no-cache")
		req.URL.RawQuery = "check=" + strconv.FormatInt(time.Now().Unix()/300, 10)
	}
	r, err := c.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, errors.New("已取消更新")
		}
		return nil, errors.New("无法连接更新服务，请检查网络或更换线路")
	}
	if r.StatusCode != http.StatusOK {
		r.Body.Close()
		if r.StatusCode == 404 {
			return nil, errors.New("暂时找不到更新文件，请稍后重试")
		}
		return nil, fmt.Errorf("更新服务返回 HTTP %d", r.StatusCode)
	}
	return r, nil
}

func getRelease(ctx context.Context, c *http.Client, prefix string, pub ed25519.PublicKey, platform, current string) (releaseInfo, error) {
	r, e := releaseGet(ctx, c, prefix+"latest/download/LoserPlayer.json")
	if e != nil {
		return releaseInfo{}, e
	}
	defer r.Body.Close()
	b, e := readLimited(r.Body, 64<<10)
	if e != nil {
		return releaseInfo{}, errors.New("更新清单读取失败")
	}
	info, err := readRelease(b, pub, platform, current)
	if err == nil && !info.Available && info.Version != current {
		if u, e := url.Parse(prefix); e == nil && isReleaseMirror(u) {
			return releaseInfo{}, errors.New("加速站的版本较旧，请更换线路重试")
		}
	}
	return info, err
}

func updateFolder() (string, error) {
	root, err := os.UserCacheDir()
	if runtime.GOOS == "android" {
		root, err = os.TempDir(), nil
	} else {
		root = filepath.Join(root, "LoserPlayer")
	}
	if err != nil || !filepath.IsAbs(root) {
		return "", errors.New("找不到更新缓存目录")
	}
	return filepath.Join(root, "updates"), nil
}

type progressWriter struct {
	job *updateJob
	dst io.Writer
}

func (w progressWriter) Write(b []byte) (int, error) {
	n, e := w.dst.Write(b)
	w.job.done.Add(int64(n))
	return n, e
}

func matchesFile(name string, info releaseInfo) bool {
	f, e := os.Open(name)
	if e != nil {
		return false
	}
	defer f.Close()
	stat, e := f.Stat()
	if e != nil || !stat.Mode().IsRegular() || stat.Size() != info.Size {
		return false
	}
	h := sha256.New()
	n, e := io.Copy(h, io.LimitReader(f, info.Size+1))
	return e == nil && n == info.Size && hex.EncodeToString(h.Sum(nil)) == info.SHA256
}

func downloadRelease(ctx context.Context, c *http.Client, prefix string, info releaseInfo, dir string, job *updateJob) (string, error) {
	if os.MkdirAll(dir, 0700) != nil {
		return "", errors.New("更新缓存目录不可写")
	}
	path := filepath.Join(dir, info.Name)
	job.total.Store(info.Size)
	if matchesFile(path, info) {
		job.done.Store(info.Size)
		return path, nil
	}
	if n, ok := freeBytes(dir); ok && n < info.Size+16*mib {
		return "", errors.New("磁盘空间不足，无法下载更新")
	}
	resp, e := releaseGet(ctx, c, prefix+"download/v"+info.Version+"/"+info.Name)
	if e != nil {
		return "", e
	}
	defer resp.Body.Close()
	if resp.ContentLength >= 0 && resp.ContentLength != info.Size {
		return "", errors.New("安装包大小不匹配，已停止更新")
	}
	f, e := os.CreateTemp(dir, ".download-*")
	if e != nil {
		return "", errors.New("无法创建更新临时文件")
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	h := sha256.New()
	n, e := io.Copy(progressWriter{job, io.MultiWriter(f, h)}, io.LimitReader(resp.Body, info.Size+1))
	if e == nil {
		e = f.Sync()
	}
	closed := f.Close()
	if ctx.Err() != nil {
		return "", errors.New("更新已取消或超时")
	}
	if n != info.Size || e != nil || closed != nil {
		return "", errors.New("安装包下载不完整，请重试")
	}
	if hex.EncodeToString(h.Sum(nil)) != info.SHA256 {
		return "", errors.New("安装包校验失败，已丢弃文件")
	}
	if os.Rename(tmp, path) != nil {
		return "", errors.New("无法保存更新文件")
	}
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		name := entry.Name()
		if name != info.Name && entry.Type().IsRegular() && strings.HasPrefix(name, "LoserPlayer-") && (strings.HasSuffix(name, ".zip") || strings.HasSuffix(name, ".apk")) {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
	return path, nil
}
