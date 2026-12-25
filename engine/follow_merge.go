package main

import (
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"
)

// Device settings, notification receipts, the vault and playback URLs are
// deliberately not part of this format. Item ids are scoped to one library.
type sharedFollowing struct {
	Shows   map[string]*followed
	Removed map[string]int64 `json:",omitempty"`
}

func shareShow(s item) item {
	return item{Id: s.Id, Name: s.Name, Type: "Series", Status: s.Status, ProductionYear: s.ProductionYear, ImageTags: s.ImageTags,
		BackdropImageTags: s.BackdropImageTags, ProviderIds: s.ProviderIds, Genres: s.Genres, CommunityRating: s.CommunityRating}
}

func sharedState(f followFile) sharedFollowing {
	out := sharedFollowing{Shows: map[string]*followed{}, Removed: f.Removed}
	for k, t := range f.Shows {
		u := *t
		u.Show = shareShow(t.Show)
		u.Episodes = slices.Clone(t.Episodes)
		for i := range u.Episodes {
			u.Episodes[i].Notified = false
		}
		out.Shows[k] = &u
	}
	return out
}

var errFollowData = errors.New("对方的追剧记录不完整，已保留本机数据")

const shareLimit = 12 << 20

func shareID(id string) bool {
	return id != "" && len(id) <= 256 && !strings.HasPrefix(id, "lp~") && id != "." && id != ".." && !strings.ContainsAny(id, "/\\?#\x00\r\n")
}
func (v sharedFollowing) valid() bool {
	if v.Shows == nil || len(v.Shows) > 10000 || len(v.Removed) > 100000 {
		return false
	}
	limit := time.Now().Add(24 * time.Hour).UnixMilli()
	for k, at := range v.Removed {
		if !shareID(k) || at <= 0 || at > limit {
			return false
		}
	}
	for k, t := range v.Shows {
		if t == nil || !shareID(k) || t.Show.Id != k || t.Show.Type != "Series" || len(t.Show.Name) > 2048 || len(t.Episodes) > 20000 || len(t.Episodes) == 0 || t.Added <= v.Removed[k] || max(t.Checked, t.Updated, t.Added, t.Watched, t.MutedAt, t.PinnedAt, t.ReadAt) > limit {
			return false
		}
		for _, r := range t.Episodes {
			if !shareID(r.ID) || r.Season < 1 || r.Number < 1 || r.Local > limit || r.Position < 0 {
				return false
			}
		}
	}
	return true
}

func mergeFlag(v *bool, stamp *int64, other bool, at int64) {
	if at > *stamp || at == *stamp && other {
		*v = other
		*stamp = at
	}
}

// A pin on one device and a mute on another are independent edits. Catalog
// refreshes do not undo either, nor a more recent in-progress playback.
func mergeShow(t, r *followed) {
	mergeFlag(&t.Pinned, &t.PinnedAt, r.Pinned, r.PinnedAt)
	mergeFlag(&t.Muted, &t.MutedAt, r.Muted, r.MutedAt)
	mergeFlag(&t.Read, &t.ReadAt, r.Read, r.ReadAt)
	if r.Watched > t.Watched || r.Watched == t.Watched && r.Last > t.Last {
		t.Watched, t.Last = r.Watched, r.Last
	}
	t.Added = max(t.Added, r.Added)
	t.Updated = max(t.Updated, r.Updated)
	remoteCatalog := r.Checked > t.Checked
	newer, other := t.Episodes, r.Episodes
	if remoteCatalog {
		t.Checked = r.Checked
		t.Show = shareShow(r.Show)
		newer, other = slices.Clone(r.Episodes), t.Episodes
	}
	byID := map[string]episodeState{}
	for _, e := range other {
		byID[e.ID] = e
	}
	for i := range newer {
		e := &newer[i]
		old, exists := byID[e.ID]
		if remoteCatalog {
			e.Notified = old.Notified
		}
		if !exists {
			continue
		}
		if old.Local > 0 && old.Local > t.Checked-120000 && (old.Local > e.Local || old.Local == e.Local && (old.Played && !e.Played || old.Played == e.Played && old.Position > e.Position)) {
			e.Position, e.Played, e.Hidden, e.Local = old.Position, old.Played, old.Hidden, old.Local
		}
		e.New = (e.New || old.New) && !e.Played
	}
	t.Episodes = newer
	if t.Read || t.Muted {
		for i := range t.Episodes {
			if t.Episodes[i].New {
				t.Episodes[i].Notified = true
			}
		}
	}
}

// A deletion is durable even if a device was offline for months. Only an
// explicit newer add can supersede it. Never resurrect pre-deletion flags.
func mergeShared(f *followFile, v sharedFollowing) bool {
	before := sharedState(*f)
	before.Removed = maps.Clone(before.Removed)
	if len(v.Removed) > 0 && f.Removed == nil {
		f.Removed = map[string]int64{}
	}
	for k, at := range v.Removed {
		f.Removed[k] = max(f.Removed[k], at)
		if t := f.Shows[k]; t != nil && t.Added <= at {
			delete(f.Shows, k)
		}
	}
	for k, r := range v.Shows {
		if f.Removed[k] >= r.Added {
			continue
		}
		if t := f.Shows[k]; t != nil {
			mergeShow(t, r)
			continue
		}
		u := *r
		u.Show = shareShow(r.Show)
		u.Episodes = slices.Clone(r.Episodes)
		for i := range u.Episodes {
			u.Episodes[i].Notified = u.Read || u.Muted || f.Quiet || !f.System
		}
		f.Shows[k] = &u
	}
	return !reflect.DeepEqual(before, sharedState(*f))
}
func (s *followShare) snapshot() ([]byte, error) {
	followMu.Lock()
	f, err := readFollowing(s.c)
	followMu.Unlock()
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(sharedState(f))
	if err != nil || len(raw) > shareLimit {
		return nil, errFollowData
	}
	return raw, nil
}
func (s *followShare) apply(pin string, raw []byte) error {
	var v sharedFollowing
	if len(raw) > shareLimit || json.Unmarshal(raw, &v) != nil || !v.valid() {
		return errFollowData
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil || s.trust.Paused || s.trust.find(pin) == nil {
		return errLAN
	}
	followMu.Lock()
	defer followMu.Unlock()
	f, e := readFollowing(s.c)
	if e != nil {
		return e
	}
	if mergeShared(&f, v) {
		if e := writeFollowing(s.c, f); e != nil {
			return e
		}
		s.c.lists.reset()
		s.revision++
		close(s.changed)
		s.changed = make(chan struct{})
	}
	return nil
}
