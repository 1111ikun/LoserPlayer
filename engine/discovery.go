package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type homeChoice struct {
	Order, Hidden                []string
	NoBanner, NoResume, NoRecent bool
}
type displayOptions struct {
	Home    homeChoice
	Recent  []string
	Filters map[string]string
}

var displayLock sync.Mutex

func displayPath(c *client) string {
	file, _ := vaultPath()
	return filepath.Join(filepath.Dir(file), "browse-"+ownerID(c)+".json")
}
func optionsFor(c *client) displayOptions {
	var opts displayOptions
	if raw, e := os.ReadFile(displayPath(c)); e == nil {
		_ = json.Unmarshal(raw, &opts)
	}
	return opts
}
func (c *client) display(q command) (any, error) {
	displayLock.Lock()
	defer displayLock.Unlock()
	d := optionsFor(c)
	k := digest(q.ID)
	switch q.Kind {
	case "set-home":
		if json.Unmarshal([]byte(q.Text), &d.Home) != nil {
			return nil, errors.New("首页设置格式错误")
		}
	case "set-filter":
		if d.Filters == nil {
			d.Filters = map[string]string{}
		}
		if q.Text == "" {
			delete(d.Filters, k)
		} else {
			d.Filters[k] = q.Text
		}
	case "remember":
		term := strings.TrimSpace(q.Text)
		if !d.Home.NoRecent && term != "" && len(term) <= 512 {
			d.Recent = append([]string{term}, slices.DeleteFunc(d.Recent, func(s string) bool { return s == term })...)
			d.Recent = d.Recent[:min(10, len(d.Recent))]
		}
	case "remove":
		d.Recent = slices.DeleteFunc(d.Recent, func(s string) bool { return s == q.Text || q.Text == "" })
	case "read", "":
	default:
		return nil, errors.New("未知显示设置")
	}
	if d.Home.NoRecent {
		d.Recent = nil
	}
	if q.Kind != "" && q.Kind != "read" {
		raw, _ := json.Marshal(d)
		if err := os.MkdirAll(filepath.Dir(displayPath(c)), 0700); err != nil {
			return nil, errors.New("无法建立设置目录")
		}
		if err := atomicSave(displayPath(c), raw); err != nil {
			return nil, errors.New("无法保存浏览偏好")
		}
	}
	return map[string]any{"Filter": d.Filters[k], "Recent": d.Recent, "Home": d.Home}, nil
}
func (c *client) homeSections(showHidden bool) (any, error) {
	v, e := c.page(command{Kind: "views"})
	if e != nil {
		return nil, e
	}
	h := optionsFor(c).Home
	rows := slices.Clone(v.(*itemPage).Items)
	slices.SortStableFunc(rows, func(a, b item) int {
		pos := func(id string) int {
			if i := slices.Index(h.Order, id); i >= 0 {
				return i
			}
			return len(h.Order)
		}
		return pos(a.Id) - pos(b.Id)
	})
	if !showHidden {
		rows = slices.DeleteFunc(rows, func(i item) bool { return slices.Contains(h.Hidden, i.Id) })
	}
	return map[string]any{"Items": rows, "Home": h}, nil
}
func applyFilter(args url.Values, raw string) {
	f := strings.Split(raw, "|")
	if len(f) != 6 {
		return
	}
	pick := func(i int, v ...string) string {
		n, _ := strconv.Atoi(f[i])
		if n < 0 || n >= len(v) {
			n = 0
		}
		return v[n]
	}
	args.Set("SortBy", pick(0, "DateCreated", "PremiereDate", "CommunityRating", "SortName", "ProductionYear", "DateCreated", "SortName"))
	if f[0] == "3" || f[0] == "5" {
		args.Set("SortOrder", "Ascending")
	}
	args.Set("IncludeItemTypes", pick(1, "Movie,Series,Video", "Movie", "Series"))
	if filter := pick(2, "", "IsPlayed", "IsUnplayed", "IsResumable", "IsFavorite"); filter != "" {
		args.Set("Filters", filter)
		if filter == "IsFavorite" {
			args.Set("IsFavorite", "true")
		}
	}
	if n := pick(3, "", "3500", "1800", "1200", "1"); n != "" {
		args.Set("MinWidth", n)
	}
	if n := pick(3, "", "", "2399", "1799", "1199"); n != "" {
		args.Set("MaxWidth", n)
	}
	if y, e := strconv.Atoi(f[4]); e == nil && y >= 1880 && y <= 9999 {
		args.Set("Years", f[4])
	}
	if genre := strings.TrimSpace(f[5]); len(genre) > 0 && len(genre) <= 120 {
		args.Set("Genres", genre)
	}
}

type resultGroup struct {
	Profile, Name, Server string
	Items                 []item
	Failed                bool
}

func (c *client) searchAll(term string) (any, error) {
	term = strings.TrimSpace(term)
	if term == "" {
		return nil, errors.New("请先输入片名")
	}
	vaultMu.Lock()
	v, err := loadVault()
	vaultMu.Unlock()
	if err != nil {
		return nil, err
	}
	active := profileKey(c.root.String(), c.user)
	groups := []resultGroup{{Name: c.root.Host, Server: c.root.String()}}
	accounts := []accountRecord{{}}
	for _, a := range v.Accounts {
		if a.ID == active {
			groups[0].Name = a.Name + " · " + a.User
			continue
		}
		groups = append(groups, resultGroup{Profile: a.ID, Name: a.Name + " · " + a.User, Server: a.Server})
		accounts = append(accounts, a)
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 3)
	ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
	defer cancel()
	for i, a := range accounts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			g := &groups[i]
			g.Failed = true
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-slots }()
			conn := c
			if i > 0 {
				next, e := newClient(a.Server)
				if e != nil {
					return
				}
				defer next.cancel()
				defer next.network.active.Load().close()
				next.user, next.device, next.token = a.UID, a.Device, a.Token
				conn = next
			}
			args := url.Values{"UserId": {conn.user}, "Recursive": {"true"}, "SearchTerm": {term}, "Limit": {"8"}, "IncludeItemTypes": {"Movie,Series"}, "Fields": {"ProductionYear"}, "EnableImages": {"false"}}
			var page itemPage
			if conn.call(ctx, conn.path()+"/Items?"+args.Encode(), nil, &page) != nil {
				return
			}
			for _, row := range page.Items[:min(8, len(page.Items))] {
				if row.Id != "" && (row.Type == "Series" || row.Type == "Movie" || row.Type == "Video") {
					g.Items = append(g.Items, item{Id: row.Id, Name: row.Name, Type: row.Type, ProductionYear: row.ProductionYear})
				}
			}
			exactFirst(g.Items, term)
			g.Failed = false
		}()
	}
	wg.Wait()
	return map[string]any{"Groups": groups}, nil
}
func exactFirst(items []item, term string) {
	rank := func(x string) int {
		a, b := strings.ToLower(strings.TrimSpace(x)), strings.ToLower(strings.TrimSpace(term))
		if a == b {
			return 0
		}
		if strings.HasPrefix(a, b) {
			return 1
		}
		return 2
	}
	slices.SortStableFunc(items, func(a, b item) int { return rank(a.Name) - rank(b.Name) })
}

// Only read the committed index; never open a stream or trigger verification.
func (c *client) coverage(q command) (any, error) {
	type coverage struct {
		ID         string
		Size, Used int64
		Runs       [][2]float64
	}
	var list []source
	var rows []coverage
	if json.Unmarshal([]byte(q.Text), &list) != nil {
		return nil, errors.New("缺少版本信息")
	}
	prefs, err := readSettings()
	if err != nil {
		return nil, err
	}
	root, e := prefs.directory()
	if e != nil {
		return nil, e
	}
	db, _ := openHistory()
	if db != nil {
		defer db.Close()
	}
	for _, src := range list[:min(48, len(list))] {
		key := c.storedVersion(db, q, src, videoKey(c, q, src))
		path := filepath.Join(root, videoFolder, key+".lpvideo")
		st, e := os.Lstat(path)
		if e != nil || !st.Mode().IsRegular() {
			continue
		}
		f, e := os.Open(path)
		if e != nil {
			continue
		}
		d := disk{file: f, frozen: true, slots: make(map[int64]*cachedPage), store: &videoFile{cap: st.Size()}}
		idx, ok := d.loadIndex()
		f.Close()
		if !ok {
			continue
		}
		info := coverage{ID: src.Id, Size: idx.Size}
		for _, run := range idx.Runs {
			info.Used += run[1] - run[0]
			a, z := float64(run[0])/float64(idx.Size), float64(run[1])/float64(idx.Size)
			n := len(info.Runs)
			if n > 0 && info.Runs[n-1][1] == a {
				info.Runs[n-1][1] = z
			} else if n < 128 {
				info.Runs = append(info.Runs, [2]float64{a, z})
			}
		}
		rows = append(rows, info)
	}
	return map[string]any{"Items": rows}, nil
}
func safeReport(q command) string {
	var m struct {
		Received, Reused, FirstMs, InfoMs, WaitMs, ConnectMs, ReadyMs, Rate, DiskAhead int64
		Checking, Rejected                                                             bool
	}
	_ = json.Unmarshal([]byte(q.Text), &m)
	return fmt.Sprintf("Loser Player %s · %s\n授权 %d ms   连接 %d ms   首包 %d ms   首帧 %d ms\n接收 %d KiB   复用 %d KiB   下载 %d KiB/s\n等待 %d ms   磁盘预读 %d KiB   校验中 %t   校验拒绝 %t", version, deviceLabel, m.InfoMs, m.ConnectMs, m.FirstMs, m.ReadyMs, m.Received/1024, m.Reused/1024, m.Rate/1024, m.WaitMs, m.DiskAhead/1024, m.Checking, m.Rejected)
}
