package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Authentication and /Users/Me already include preferences. Configuration
// is optional and should never prevent login on a compatible server.
type viewUser struct {
	Id, ServerId, Name string
	Configuration      json.RawMessage
}

func (user viewUser) orderedViews() []string {
	// MG merges native user preferences and the administrator library order
	// in Views. Its Emby compatibility preferences may predate those edits.
	if user.ServerId == "mediastation-go-001" {
		return nil
	}
	var preferences struct{ OrderedViews []string }
	if json.Unmarshal(user.Configuration, &preferences) != nil {
		return nil
	}
	return preferences.OrderedViews
}

// Preserve the server order for any libraries missing from the preference
// list, including newly available ones. Never add IDs outside Views.
func orderViews(views []item, preferred []string) {
	if len(preferred) == 0 {
		return
	}
	ranks := make(map[string]int, len(preferred))
	for i, v := range preferred {
		id := strings.ToLower(strings.TrimSpace(v))
		if _, known := ranks[id]; !known && id != "" {
			ranks[id] = i
		}
	}
	sort.SliceStable(views, func(i, j int) bool {
		a, hasA := ranks[strings.ToLower(views[i].Id)]
		b, hasB := ranks[strings.ToLower(views[j].Id)]
		if hasA != hasB {
			return hasA
		}
		return a < b
	})
}

// Saved profiles can paint the last ten sanitized cards while the fresh
// Latest request is in flight. Never put a stale list into the API cache.
type homePreview struct {
	Account string
	Updated time.Time
	Items   []item
}

var homeMu sync.Mutex

func homeFile(id string) string {
	root, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(root, "LoserPlayer", "home-"+digest(id)+".dat")
}

func discardHome(id string) {
	homeMu.Lock()
	defer homeMu.Unlock()
	if name := homeFile(id); name != "" {
		_ = os.Remove(name)
	}
}

func (c *client) saveHome(rows []item) {
	if !c.saved.Load() {
		return
	}
	id := profileKey(c.root.String(), c.user)
	name := homeFile(id)
	if name == "" {
		return
	}
	homeMu.Lock()
	defer homeMu.Unlock()
	if c.ctx.Err() != nil || !c.saved.Load() {
		return
	}
	if len(rows) == 0 {
		_ = os.Remove(name)
		return
	}
	preview := homePreview{Account: id, Updated: time.Now(), Items: append([]item(nil), rows[:min(10, len(rows))]...)}
	for i := range preview.Items {
		row := &preview.Items[i]
		row.MediaSources, row.MediaStreams, row.People = nil, nil, nil
	}
	raw, err := json.Marshal(preview)
	if err != nil || len(raw) > mib {
		return
	}
	encrypted, err := localCrypt(raw, true)
	if err == nil && c.ctx.Err() == nil && c.saved.Load() {
		_ = atomicSave(name, encrypted)
	}
}

func (c *client) preview() itemPage {
	if !c.saved.Load() || c.ctx.Err() != nil {
		return itemPage{}
	}
	id := profileKey(c.root.String(), c.user)
	f, err := os.Open(homeFile(id))
	if err != nil {
		return itemPage{}
	}
	defer f.Close()
	b, err := readLimited(f, 2*mib)
	if err != nil {
		return itemPage{}
	}
	plain, err := localCrypt(b, false)
	if err != nil {
		return itemPage{}
	}
	return previewItems(plain, id)
}

func previewItems(plain []byte, id string) itemPage {
	var saved homePreview
	if json.Unmarshal(plain, &saved) != nil || id != saved.Account || time.Since(saved.Updated) > 6*time.Hour || saved.Updated.After(time.Now()) || len(saved.Items) > 10 {
		return itemPage{}
	}
	for i := range saved.Items {
		row := &saved.Items[i]
		row.MediaSources, row.MediaStreams, row.People = nil, nil, nil
	}
	return itemPage{Items: saved.Items, TotalRecordCount: len(saved.Items)}
}
