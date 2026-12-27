package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
)

const networkLimit = 12 * mib

// Network settings deliberately live outside the exportable accounts vault.
// Treat published snapshots as immutable. Never hold networkMu across I/O
// to a subscription, edge or proxy server.
type networkDB struct {
	TMDBToken      string       `json:",omitempty"`
	CommentSources []dmProvider `json:",omitempty"`
	LegacyComment  bool         `json:",omitempty"`
	// Only populated when decoding older, per-server configurations.
	DanmuSources map[string][]dmProvider `json:",omitempty"`
	Danmu        map[string]string       `json:",omitempty"`
	TMDB         map[string]string       `json:",omitempty"`
	Version      int
	Servers      map[string]routeRules
	Sources      []proxySource
}

var networkMu sync.Mutex
var networkMemory *networkDB
var networkFile string

func netPath() (string, error) {
	root, err := os.UserConfigDir()
	if err != nil {
		return "", errors.New("无法获取当前用户的网络配置目录")
	}
	return filepath.Join(root, "LoserPlayer", "network.dat"), nil
}
func loadNetwork() (*networkDB, error) {
	path, e := netPath()
	if e != nil {
		return nil, e
	}
	if networkMemory != nil && networkFile == path {
		return networkMemory, nil
	}
	db := &networkDB{Version: 1, Servers: map[string]routeRules{}}
	if runtime.GOOS == "windows" || runtime.GOOS == "android" || runtime.GOOS == "ios" {
		f, err := os.Open(path)
		if err == nil {
			defer f.Close()
			encrypted, err := readLimited(f, networkLimit+64*1024)
			if err != nil {
				return nil, errors.New("无法读取网络配置")
			}
			b, err := localCrypt(encrypted, false)
			if err != nil || json.Unmarshal(b, db) != nil || db.Version != 1 || db.Servers == nil {
				return nil, errors.New("网络配置损坏或属于其他用户，未改用直连")
			}
		} else if !os.IsNotExist(err) {
			return nil, errors.New("无法打开网络配置")
		}
	}
	db.migrateMediaSettings()
	networkMemory, networkFile = db, path
	return db, nil
}
func (db *networkDB) save() error {
	path, e := netPath()
	if e != nil {
		return e
	}
	raw, err := json.Marshal(db)
	if err != nil || len(raw) > networkLimit || len(db.Sources) > 40 || len(db.Servers) > 500 {
		return errors.New("网络配置容量已满，请移除不用的订阅")
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "android" || runtime.GOOS == "ios" {
		enc, err := localCrypt(raw, true)
		if err != nil || os.MkdirAll(filepath.Dir(path), 0700) != nil || atomicSave(path, enc) != nil {
			return errors.New("加密保存网络设置失败，原设置已保留")
		}
	}
	networkMemory, networkFile = db, path
	return nil
}
func (db *networkDB) find(id string) (proxyNode, bool) {
	if id != "" {
		for _, f := range db.Sources {
			for _, n := range f.Nodes {
				if n.ID == id {
					return n, true
				}
			}
		}
	}
	return proxyNode{}, false
}
func (db *networkDB) index(id string) int {
	return slices.IndexFunc(db.Sources, func(s proxySource) bool { return s.ID == id })
}
func (db *networkDB) clone() *networkDB {
	next := &networkDB{Version: 1, TMDBToken: db.TMDBToken, CommentSources: slices.Clone(db.CommentSources), LegacyComment: db.LegacyComment, Servers: make(map[string]routeRules, len(db.Servers)), Sources: slices.Clone(db.Sources)}
	for k, v := range db.Servers {
		next.Servers[k] = v
	}
	return next
}
func (db *networkDB) view(u *url.URL, note, focus string) any {
	type label struct{ ID, Name, Type string }
	type source struct {
		ID, Name string
		Remote   bool
		Nodes    []label
	}
	var list []source
	for _, s := range db.Sources {
		row := source{ID: s.ID, Name: s.Name, Remote: s.Link != ""}
		for _, node := range s.Nodes {
			row.Nodes = append(row.Nodes, label{node.ID, node.Name, node.Type})
		}
		list = append(list, row)
	}
	var last string
	if c := current.Load(); c != nil && serverKey(c.root) == serverKey(u) {
		if h := c.lastMedia.Load(); h != nil {
			last = *h
		}
	}
	labels, custom := sourceLabels(db.dmProviders())
	return map[string]any{"DanmuSources": labels, "DanmuEnabled": custom, "TMDBEnabled": db.TMDBToken != "", "Server": u.String(), "Origin": origin(u), "Rules": db.Servers[serverKey(u)], "Sources": list, "Notice": note, "Focus": focus, "Last": last}
}

func prepareSource(ctx context.Context, q command, db *networkDB, r routeRules, usedIP *string) (proxySource, error) {
	link := strings.TrimSpace(q.Password)
	name := shortName(q.Text)
	src := proxySource{ID: digest(q.Kind + "\x00" + link)}
	if q.Kind == "refresh" {
		i := db.index(q.ID)
		if i < 0 || db.Sources[i].Link == "" {
			return src, errors.New("找不到可更新的订阅")
		}
		src = db.Sources[i]
		link, name = src.Link, src.Name
	} else if db.index(src.ID) >= 0 {
		return src, errors.New("已添加相同的订阅或节点")
	}
	var err error

	if q.Kind != "node" {
		src.Nodes, *usedIP, err = subscription(ctx, db, q.Via, link, src.ID, []string{r.PageIP, r.VideoIP}, func(p edgeProgress) { publishEdgeProgress(q.Key, p) })
		if err != nil {
			return src, err
		}
		src.Link = link
		if name == "" {
			u, _ := url.Parse(link)
			name = u.Hostname()
		}
	} else if len(link) > 32768 || strings.ContainsAny(link, "\r\n") || !strings.Contains(link, "://") {
		return src, errors.New("请粘贴一条完整的节点链接，例如 socks5://127.0.0.1:7890")
	}
	if q.Kind == "node" {
		src.Nodes, err = parseNodes(src.ID, []byte(link))
		if err != nil {
			return src, err
		}
		if len(src.Nodes) != 1 {
			return src, errNode
		}
		if name != "" {
			src.Nodes[0].Name = name
		}
		p, err := src.Nodes[0].adapter()
		if err != nil {
			return src, err
		}
		_ = p.Close()
		name = src.Nodes[0].Name
	}
	src.Name = name
	return src, nil
}

// The client has a single settings dialog. Cancel keeps long tests and
// subscription requests from blocking its close button.
var networkTask struct {
	sync.Mutex
	cancel   context.CancelFunc
	id       int64
	progress edgeProgress
}

func beginNetworkTask(id int64) (context.Context, func()) {
	ctx, cancel := context.WithCancel(context.Background())
	networkTask.Lock()
	if networkTask.cancel != nil {
		networkTask.cancel()
	}
	networkTask.cancel, networkTask.id = cancel, id
	networkTask.progress = edgeProgress{}
	networkTask.Unlock()
	return ctx, func() {
		cancel()
		networkTask.Lock()
		if networkTask.id == id {
			networkTask.cancel = nil
			networkTask.progress = edgeProgress{}
		}
		networkTask.Unlock()
	}
}
func publishEdgeProgress(id int64, p edgeProgress) {
	networkTask.Lock()
	defer networkTask.Unlock()
	if networkTask.id == id && networkTask.cancel != nil {
		networkTask.progress = p
	}
}

func networkCommand(q command) (any, error) {
	if q.Kind == "edge-progress" {
		networkTask.Lock()
		defer networkTask.Unlock()
		if networkTask.id == q.Key {
			return networkTask.progress, nil
		}
		return edgeProgress{}, nil
	}
	if q.Kind == "cancel" {
		networkTask.Lock()
		if networkTask.cancel != nil && networkTask.id == q.Key {
			networkTask.cancel()
		}
		networkTask.Unlock()
		return true, nil
	}
	ctx, finish := beginNetworkTask(q.Key)
	defer finish()
	if q.LoginID != 0 {
		c := current.Load()
		if c == nil || c.loginID != q.LoginID {
			return nil, errors.New("登录状态已改变，请重新打开")
		}
		if q.Server == "" {
			q.Server = c.root.String()
		}
	}
	u, err := serverURL(q.Server)
	if err != nil {
		return nil, errors.New("请先填写有效的 Emby 或 MG 服务器地址")
	}
	key := serverKey(u)
	networkMu.Lock()
	db, err := loadNetwork()
	networkMu.Unlock()
	if err != nil {
		return nil, err
	}
	r := q.Rules
	var source proxySource
	var note, focus, usedIP string
	switch q.Kind {
	case "danmu-test":
		for _, s := range db.dmProviders() {
			if s.ID == q.ID && s.Base != "" {
				tester, e := newClient(u.String())
				if e != nil {
					return nil, e
				}
				defer tester.cancel()
				defer tester.network.active.Load().close()
				return db.probeDanmu(ctx, u, tester, s)
			}
		}
		return nil, errors.New("请先保存自定义弹幕源")
	case "danmu", "danmu-clear", "danmu-add", "danmu-edit", "danmu-toggle", "danmu-first", "danmu-defaults", "danmu-remove":
	case "tmdb", "tmdb-clear":
		q.Password = strings.TrimSpace(q.Password)
		if q.Kind == "tmdb" && (len(q.Password) > 2048 || !tmdbCredential.MatchString(q.Password)) {
			return nil, errors.New("请输入 TMDB API Read Access Token 或 32 位 API Key")
		}
	case "get":
		return db.view(u, "", ""), nil
	case "feed", "node", "refresh":
		source, err = prepareSource(ctx, q, db, db.Servers[key], &usedIP)
		if err != nil {
			return nil, err
		}
	case "test-nodes":
		i := db.index(q.ID)
		if i < 0 {
			return nil, errors.New("找不到订阅或节点")
		}
		return checkNodes(ctx, u, db.Sources[i], q.Text, func(p edgeProgress) { publishEdgeProgress(q.Key, p) })
	case "remove":
	case "edges", "probe", "apply":
		if err := r.validate(u); err != nil {
			return nil, err
		}
		if q.Kind != "apply" {
			video := q.Source == "video"
			if q.Kind == "probe" {
				pair, e := buildPair(u, r, db, nil)
				if e != nil {
					return nil, e
				}
				defer pair.close()
				msg, e := probeRoute(ctx, pair, u, video)
				return map[string]string{"Notice": msg}, e
			}
			target, id := origin(u), r.Page
			if video {
				target, id = r.VideoOrigin, r.videoID()
				if target == "" {
					return nil, errors.New("请填写播放域名，或先播放一次以识别域名")
				}
				if target == origin(u) && r.SameOriginPage {
					return nil, errors.New("同域播放已沿用页面线路，请在页面域名下测速")
				}
			}
			endpoint, e := cfTarget(target)
			if e != nil {
				return nil, e
			}
			pair, e := buildPair(u, routeRules{Page: id}, db, nil)
			if e != nil {
				return nil, e
			}
			defer pair.close()
			return runEdgeTest(ctx, endpoint, pair.proxies[id], q.Text, func(p edgeProgress) { publishEdgeProgress(q.Key, p) })
		}
	default:
		return nil, errors.New("未知的网络操作")
	}

	networkMu.Lock()
	defer networkMu.Unlock()
	if ctx.Err() != nil {
		return nil, errors.New("操作已取消")
	}
	if db != networkMemory {
		return nil, errors.New("网络设置已更改，请重新打开")
	}
	next := db.clone()
	switch q.Kind {
	case "danmu", "danmu-clear", "danmu-add", "danmu-edit", "danmu-toggle", "danmu-first", "danmu-defaults", "danmu-remove":
		note, err = next.updateDanmu(q)
		if err != nil {
			return nil, err
		}
	case "tmdb", "tmdb-clear":
		if q.Kind == "tmdb-clear" {
			next.TMDBToken = ""
			note = "已关闭 TMDB，首页将使用服务器原图"
		} else {
			next.TMDBToken = q.Password
			note = "已为本机所有服务器保存 TMDB 凭据"
		}
	case "apply":

		if r == (routeRules{}) {
			delete(next.Servers, key)
		} else {
			next.Servers[key] = r
		}
		note = "网络线路已保存"
	case "remove":
		i := next.index(q.ID)
		if i < 0 {
			return nil, errors.New("找不到订阅或节点")
		}
		next.Sources = slices.Delete(next.Sources, i, i+1)
		note = "已移除"
	default:
		if i := next.index(source.ID); i >= 0 {
			next.Sources[i] = source
		} else {
			next.Sources = append(next.Sources, source)
		}
		focus = source.ID
		note = fmt.Sprintf("已保存 %d 个节点，请选择页面或播放线路", len(source.Nodes))
	}

	// Never silently switch to direct or choose another node if a feed
	// was removed or a refresh no longer carries a bound node.
	for _, rule := range next.Servers {
		for _, id := range []string{rule.Page, rule.videoID()} {
			if id != "" {
				if _, ok := next.find(id); !ok {
					return nil, errors.New("仍有服务器使用将被移除的节点，请先切换线路。原订阅已保留")
				}
			}
		}
	}
	active := current.Load()
	var pair *networkPair
	if q.Kind == "apply" || q.Kind == "refresh" && active != nil {
		target := u
		if q.Kind == "refresh" {
			target = active.root
		}
		var hint *nodeHint
		if active != nil && serverKey(active.root) == serverKey(target) {
			hint = &active.node
		}
		pair, err = buildPair(target, next.Servers[serverKey(target)], next, hint)
		if err != nil {
			return nil, err
		}
		if hint == nil {
			pair.close()
			pair = nil
		}
	}
	if err := next.save(); err != nil {
		if pair != nil {
			pair.close()
		}
		return nil, err
	}
	if strings.HasPrefix(q.Kind, "danmu") && active != nil {
		active.danmu.reset()
	}
	if (q.Kind == "tmdb" || q.Kind == "tmdb-clear") && active != nil {
		active.clearCalendar()
		active.tmdbAfter.Store(0)
		active.art.Lock()
		for path, entry := range active.art.entries {
			if strings.HasPrefix(path, "tmdb-v1/") && entry.el != nil && entry.err != nil {
				active.art.remove(entry)
			}
		}
		active.art.Unlock()
	}
	if pair != nil {
		active.network.install(pair)
		active.upcoming.drop(0)
		active.episode.cancelJob(0, true)
		active.pages.reset()
	}
	if usedIP != "" {
		note = "已通过 CF 优选 " + usedIP + " 更新 · " + note
	} else if q.Kind == "feed" || q.Kind == "refresh" {
		if n, ok := db.find(q.Via); ok {
			note = "已通过 " + n.Name + " 更新 · " + note
		}
	}
	return next.view(u, note, focus), nil
}
