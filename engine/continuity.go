package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Store only the attributes needed for matching, never delivery URLs, paths
// or session tokens. Indices are unreliable between episodes and versions.
type choice struct {
	Language, Title, Codec string
	Channels               int
	External, Forced, Off  bool
}
type seriesOptions struct {
	Version              *episodeVersion `json:",omitempty"`
	Audio, Subtitle      *choice
	AudioDelay, SubDelay float64
}

func language(code string) string {
	v := strings.ToLower(strings.TrimSpace(code))
	switch v {
	case "zh", "zho", "chi", "cmn":
		return "chi"
	case "ja", "jpn":
		return "jpn"
	case "en", "eng":
		return "eng"
	case "ko", "kor":
		return "kor"
	case "fr", "fra", "fre":
		return "fra"
	case "de", "deu", "ger":
		return "deu"
	}
	return v
}
func signature(t track) *choice {
	title := t.Title
	if title == "" {
		title = t.DisplayTitle
	}
	return &choice{language(t.Language), strings.ToLower(shortName(title)), strings.ToLower(t.Codec), t.Channels, t.IsExternal, t.IsForced, false}
}
func (v *choice) match(tracks []track, kind string) *int {
	if v == nil {
		return nil
	}
	best, at := 0, -1
	if v.Off && kind == "subtitle" {
		return &at
	}
	for _, t := range tracks {
		if !strings.EqualFold(t.Type, kind) {
			continue
		}
		w := signature(t)
		score := 0
		if v.Language != "" && v.Language != "und" {
			if w.Language != v.Language {
				continue
			}
			score += 32
		}
		if v.Title != "" && v.Title == w.Title {
			score += 16
		}
		if score == 0 {
			continue
		}
		if v.External == w.External {
			score += 8
		}
		if v.Forced == w.Forced {
			score += 4
		}
		if v.Channels > 0 && v.Channels == w.Channels {
			score += 3
		}
		if v.Codec == w.Codec {
			score += 2
		}
		if score > best {
			best, at = score, t.Index
		}
	}
	if best > 0 {
		return &at
	}
	return nil
}
func seriesID(c *client, id string) string {
	if id == "" {
		return ""
	}
	return digest(ownerID(c) + "\x00" + id)
}
func optionsFrom(db *sql.DB, id string) (p seriesOptions) {
	if id != "" {
		var raw []byte
		if db.QueryRow("SELECT data FROM series_options WHERE id=?", id).Scan(&raw) == nil {
			_ = json.Unmarshal(raw, &p)
		}
	}
	return
}
func (s *stream) remember(tx *sql.Tx, q command) error {
	id := s.session.series
	if id == "" || q.Event != "Stopped" && q.Event != "AudioTrackChange" && q.Event != "SubtitleTrackChange" {
		return nil
	}
	v := s.session.remembered
	if q.Subtitle != nil && *q.Subtitle == -1 && (v.Subtitle == nil || q.PickedSubtitle) {
		v.Subtitle = &choice{Off: true}
	}
	for _, t := range s.session.Tracks {
		if q.Audio != nil && *q.Audio == t.Index && strings.EqualFold(t.Type, "audio") && (v.Audio == nil || q.PickedAudio) {
			v.Audio = signature(t)
		}
		if q.Subtitle != nil && *q.Subtitle == t.Index && strings.EqualFold(t.Type, "subtitle") && (v.Subtitle == nil || q.PickedSubtitle) {
			v.Subtitle = signature(t)
		}
	}
	v.AudioDelay = max(-600, min(600, q.AudioDelay))
	v.SubDelay = max(-600, min(600, q.SubDelay))
	raw, e := json.Marshal(v)
	if e != nil {
		return e
	}
	_, e = tx.Exec("INSERT OR REPLACE INTO series_options VALUES(?,?)", id, raw)
	return e
}
func monthStart() int64 {
	t := time.Now()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, t.Location()).Unix()
}
func monthly(db *sql.DB, owner string) (used int64) {
	_ = db.QueryRow("SELECT COALESCE(SUM(bytes),0) FROM monthly WHERE owner=? AND month=?", owner, monthStart()).Scan(&used)
	return
}
func preferences(c *client, id string, quota int) (v seriesOptions, used int64) {
	if id == "" && quota == 0 {
		return
	}
	db, e := openHistory()
	if e != nil {
		return
	}
	defer db.Close()
	if quota > 0 {
		used = monthly(db, ownerID(c))
	}
	return optionsFrom(db, id), used
}

// Metadata warming alone never opens a video. The optional prepare-next
// command has its own session lifetime and authorization checks.
type nextSlot struct {
	sync.Mutex
	id, source string
	index      int
	expires    time.Time
	item       *item
	subtitle   []byte
}

func (w *nextSlot) detail(id string) (item, bool) {
	w.Lock()
	defer w.Unlock()
	if w.id != id || w.item == nil || time.Now().After(w.expires) {
		return item{}, false
	}
	it := *w.item
	it.MediaSources = append([]source(nil), it.MediaSources...)
	w.item = nil
	return it, true
}
func (w *nextSlot) take(id, source string, index int) []byte {
	w.Lock()
	defer w.Unlock()
	if w.id != id || w.source != source || w.index != index || time.Now().After(w.expires) {
		return nil
	}
	b := w.subtitle
	w.subtitle = nil
	return b
}
func (c *client) warmEpisode(q command) (any, error) {
	if q.ID == "" || q.Series == "" {
		return false, nil
	}
	it, e := c.metadata(q.ID)
	if e != nil || it.Type != "Episode" || it.SeriesId != q.Series || len(it.MediaSources) == 0 {
		return false, e
	}
	src := it.MediaSources[0]
	w := &c.next
	w.Lock()
	w.id, w.item, w.source, w.subtitle, w.expires = q.ID, &it, src.Id, nil, time.Now().Add(10*time.Minute)
	deadline := w.expires
	w.Unlock()
	time.AfterFunc(time.Until(deadline), func() {
		w.Lock()
		defer w.Unlock()
		if w.expires == deadline {
			w.item = nil
			w.subtitle = nil
		}
	})
	src.MediaStreams = mergeTracks(src.MediaStreams, it.MediaStreams)
	opt, _ := preferences(c, seriesID(c, q.Series), 0)
	index := opt.Subtitle.match(src.MediaStreams, "subtitle")
	if index == nil {
		index = autoSubtitle(src)
	}
	if index == nil || *index < 0 {
		return true, nil
	}
	for _, t := range src.MediaStreams {
		if t.Index != *index || !t.IsExternal || !strings.EqualFold(t.Type, "subtitle") {
			continue
		}
		ext := strings.ToLower(t.Codec)
		switch ext {
		case "srt", "vtt", "ass", "ssa":
		case "subrip":
			ext = "srt"
		case "webvtt":
			ext = "vtt"
		default:
			return true, nil
		}
		path := t.DeliveryUrl
		if strings.HasPrefix(path, "/api/subtitles/") {
			path = "/emby" + path
		}
		if path == "" {
			path = fmt.Sprintf("/emby/Videos/%s/%s/Subtitles/%d/0/Stream.%s", url.PathEscape(q.ID), url.PathEscape(src.Id), *index, ext)
		}
		u, e := c.resolve(path)
		if e != nil || !c.isAPI(u) {
			return true, nil
		}
		ctx, cancel := context.WithTimeout(c.ctx, 5*time.Second)
		defer cancel()
		if b, e := c.asset(ctx, path, 2*mib); e == nil && !invalidSubtitle(b) {
			w.Lock()
			if w.id == q.ID && w.source == src.Id {
				w.subtitle, w.index = b, *index
			}
			w.Unlock()
		}
		break
	}
	return true, nil
}
