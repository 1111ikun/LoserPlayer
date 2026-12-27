package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"
)

func (db *networkDB) probeDanmu(ctx context.Context, u *url.URL, tester *client, s dmProvider) (any, error) {
	ctx, stop := context.WithTimeout(ctx, 12*time.Second)
	defer stop()
	start := time.Now()
	episode := item{Type: "Episode", SeriesName: "三国演义", ProductionYear: 1994, ParentIndexNumber: 1, IndexNumber: 1}
	var v danmuView
	lookup := newDMLookup(tester, s, episode, &v)
	lookup.probe = true
	err := lookup.searchEpisodes(ctx, episode.SeriesName, false, false)
	if !dmStop(err) && len(v.Lines) == 0 && len(v.Choices) == 0 && ctx.Err() == nil {
		if e := lookup.searchWorks(ctx, episode.SeriesName, true); e == nil || dmStop(e) {
			err = e
		}
	}
	if err != nil {
		return nil, fmt.Errorf("测试失败 · %w", err)
	}
	status := fmt.Sprintf("搜索可用 · %d 个候选，未核实弹幕", len(v.Choices))
	if len(v.Lines) > 0 {
		status = fmt.Sprintf("抽样读取测试集弹幕 %d 条", len(v.Lines))
	} else if lookup.lastErr != nil {
		return nil, fmt.Errorf("搜索可用，读取弹幕失败 · %w", lookup.lastErr)
	} else if len(lookup.downloads) > 0 {
		status = "搜索可用，测试集暂无弹幕"
	}
	note := fmt.Sprintf("%s · %s · %d ms", s.Name, status, time.Since(start).Milliseconds())
	return db.view(u, note, s.ID), nil
}

const (
	biliSource       = "bili"
	iqSource         = "iqiyi"
	maxCustomSources = 8
)

// Keep one priority order for the device. UI selections carry only
// the source ID and a label, never the endpoint path or access token.
type dmProvider struct {
	ID, Name string
	Disabled bool    `json:",omitempty"`
	Base     string  `json:",omitempty"`
	Auth     *dmAuth `json:",omitempty"`
}
type dmLabel struct {
	ID, Name                           string
	Custom, Enabled, Preferred, Signed bool
}

func builtinSources() []dmProvider {
	return []dmProvider{{ID: biliSource, Name: "哔哩哔哩"}, {ID: iqSource, Name: "爱奇艺"}}
}

func customSource(raw, name string) dmProvider {
	name = shortDanmu(shortName(name), 24)
	if name == "" {
		u, _ := url.Parse(raw)
		name = "自定义"
		if u != nil && u.Hostname() != "" {
			name = shortDanmu(u.Hostname(), 24)
		}
	}
	return dmProvider{ID: digest("danmu\x00" + raw), Name: name, Base: raw}
}

// Upgrade in memory before publishing the snapshot. The next successful
// network save persists the device-wide configuration in the encrypted file.
// A stable order makes conflicting legacy settings predictable across launches.
func (db *networkDB) migrateMediaSettings() {
	for _, k := range slices.Sorted(maps.Keys(db.TMDB)) {
		if db.TMDBToken == "" {
			db.TMDBToken = db.TMDB[k]
		}
	}
	if len(db.CommentSources) == 0 {
		if db.DanmuSources == nil {
			db.DanmuSources = map[string][]dmProvider{}
		}
		for key, base := range db.Danmu {
			if base == "" || len(db.DanmuSources[key]) > 0 {
				continue
			}
			rows := builtinSources()
			for i := range rows {
				rows[i].Disabled = true
			}
			db.DanmuSources[key] = append([]dmProvider{customSource(base, "")}, rows...)
		}
		db.LegacyComment = len(db.DanmuSources) == 1 && len(db.Danmu) == 1
		seen := map[string]int{}
		active := 0
		for _, key := range slices.Sorted(maps.Keys(db.DanmuSources)) {
			for _, row := range db.DanmuSources[key] {
				if i, ok := seen[row.ID]; ok {
					old := &db.CommentSources[i]
					if old.Auth == nil && row.Auth != nil {
						old.Auth = row.Auth
					}
					if row.Base != "" && old.Disabled && !row.Disabled && active < maxCustomSources {
						old.Disabled = false
						active++
					}
					continue
				}
				if row.Base != "" && !row.Disabled {
					row.Disabled = active >= maxCustomSources
					if !row.Disabled {
						active++
					}
				}
				seen[row.ID] = len(db.CommentSources)
				db.CommentSources = append(db.CommentSources, row)
			}
		}
	}
	db.TMDB, db.Danmu, db.DanmuSources = nil, nil, nil
}

func (db *networkDB) dmProviders() []dmProvider {
	if len(db.CommentSources) == 0 {
		return builtinSources()
	}
	return slices.Clone(db.CommentSources)
}

func sourceLabels(rows []dmProvider) ([]dmLabel, bool) {
	var labels []dmLabel
	preferred, custom := false, false
	for _, s := range rows {
		labels = append(labels, dmLabel{ID: s.ID, Name: s.Name, Custom: s.Base != "", Enabled: !s.Disabled, Preferred: !s.Disabled && !preferred, Signed: s.Auth != nil})
		preferred = preferred || !s.Disabled
		custom = custom || (!s.Disabled && s.Base != "")
	}
	return labels, custom
}

func (db *networkDB) updateDanmu(q command) (string, error) {
	rows := db.dmProviders()
	at := slices.IndexFunc(rows, func(p dmProvider) bool { return p.ID == q.ID })
	missing := errors.New("来源已变更，请重新打开弹幕源设置")
	var note string
	switch q.Kind {
	case "danmu", "danmu-clear": // legacy single-source clients
		if q.Kind == "danmu-clear" {
			db.CommentSources, db.LegacyComment = nil, false
			return "已恢复内置来源", nil
		}
		base, e := danmuEndpoint(q.Password, false)
		if e != nil {
			return "", e
		}
		rows = builtinSources()
		for i := range rows {
			rows[i].Disabled = true
		}
		db.CommentSources = append([]dmProvider{customSource(base, "")}, rows...)
		db.LegacyComment = true
		return "已保存自定义弹幕服务", nil
	case "danmu-add", "danmu-edit":
		edit := q.Kind == "danmu-edit"
		if edit && (at < 0 || rows[at].Base == "") {
			return "", missing
		}
		if !edit && len(rows) >= len(builtinSources())+maxCustomSources {
			return "", fmt.Errorf("最多添加 %d 个自定义来源，请先移除不用的来源", maxCustomSources)
		}
		raw := strings.TrimSpace(q.Password)
		if edit && raw == "" {
			raw = rows[at].Base
		}
		base, err := danmuEndpoint(raw, q.DanmuAuth != nil)
		if err != nil {
			return "", err
		}
		row := customSource(base, q.Text)
		if auth := q.DanmuAuth; auth != nil {
			next := dmAuth{AppID: strings.TrimSpace(auth.AppID), AppSecret: strings.TrimSpace(auth.AppSecret)}
			if edit && next == (dmAuth{}) && rows[at].Auth != nil {
				if rows[at].Base != base {
					return "", errors.New("地址已更改，请重新填写该来源的 AppId 和 AppSecret")
				}
				next = *rows[at].Auth
			}
			if !next.valid() {
				return "", errors.New("请同时填写有效的 AppId 和 AppSecret")
			}
			row.Auth = &next
		}
		for i, other := range rows {
			if edit && i == at {
				continue
			}
			if other.ID == row.ID {
				return "", errors.New("该地址已添加，可以直接设为首选")
			}
			if strings.EqualFold(other.Name, row.Name) {
				return "", errors.New("来源名称已使用，请换一个名称")
			}
		}
		if edit {
			row.Disabled = rows[at].Disabled
			rows[at] = row
			note = "已更新弹幕源"
		} else {
			rows = append([]dmProvider{row}, rows...)
			note = "已添加并设为首选，匹配时会并发查询已启用的来源"
		}
	case "danmu-remove", "danmu-toggle", "danmu-first":
		if at < 0 {
			return "", missing
		}
		switch q.Kind {
		case "danmu-remove":
			if rows[at].Base == "" {
				return "", errors.New("内置来源可停用")
			}
			rows = slices.Delete(rows, at, at+1)
			note = "已移除弹幕源"
		case "danmu-toggle":
			rows[at].Disabled = !rows[at].Disabled
			note = "已更新弹幕源"
		case "danmu-first":
			s := rows[at]
			s.Disabled = false
			copy(rows[1:at+1], rows[:at])
			rows[0] = s
			note = "已设为首选，其他启用的来源会同时匹配"
		}
	case "danmu-defaults":
		builtin := builtinSources()
		for _, p := range rows {
			if p.Base != "" {
				p.Disabled = true
				builtin = append(builtin, p)
			}
		}
		rows = builtin
		note = "已恢复内置来源，自定义来源已保留并停用"
	default:
		return "", errors.New("未知的弹幕源操作")
	}
	enabled := 0
	for _, row := range rows {
		if row.Base != "" && !row.Disabled {
			enabled++
		}
	}
	if enabled > maxCustomSources {
		return "", fmt.Errorf("最多启用 %d 个自定义来源", maxCustomSources)
	}
	db.CommentSources, db.LegacyComment = rows, false
	if !slices.ContainsFunc(rows, func(s dmProvider) bool { return !s.Disabled }) {
		note = "已停用在线匹配，仅使用本服或导入的弹幕"
	}
	return note, nil
}
