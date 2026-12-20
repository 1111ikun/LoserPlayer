package main

import (
	"strings"
	"sync"
	"time"
)

// Keep URLs with credentials inside the network process. PlaybackInfo often
// omits sidecars already advertised by the detail endpoint.
type sourceSnapshot struct {
	mu     sync.Mutex
	items  map[string]map[string]source
	order  []string
	stored map[string]time.Time
}

func (d *sourceSnapshot) store(id string, sources []source) {
	d.mu.Lock()
	defer d.mu.Unlock()
	// A slow detail may finish after the user has navigated back and
	// opened another movie. Keep a small set keyed by both item and source.
	if d.items == nil {
		d.items = make(map[string]map[string]source)
		d.stored = make(map[string]time.Time)
	}
	if _, ok := d.items[id]; !ok {
		if len(d.order) >= 8 {
			delete(d.items, d.order[0])
			delete(d.stored, d.order[0])
			d.order = d.order[1:]
		}
		d.order = append(d.order, id)
	}
	d.items[id] = make(map[string]source, len(sources))
	d.stored[id] = time.Now()
	for _, s := range sources {
		s.DirectStreamUrl = ""
		s.MediaStreams = append([]track(nil), s.MediaStreams...)
		d.items[id][s.Id] = s
	}
}
func (d *sourceSnapshot) get(id, src string) []track {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.items[id][src].MediaStreams
}
func (d *sourceSnapshot) version(id, src string) (source, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	v, ok := d.items[id][src]
	return v, ok && time.Since(d.stored[id]) < versionWindow
}
func mergeTracks(primary, fallback []track) []track {
	out := make([]track, 0, len(primary)+len(fallback))
	type key struct {
		kind  string
		index int
	}
	seen := map[key]int{}
	for _, list := range [][]track{primary, fallback} {
		for _, tr := range list {
			k := key{strings.ToLower(tr.Type), tr.Index}
			if k.kind == "subtitle" && !strings.EqualFold(tr.SubtitleLocationType, "InternalStream") {
				tr.IsExternal = tr.IsExternal || strings.HasPrefix(strings.ToLower(tr.SubtitleLocationType), "external") ||
					(strings.EqualFold(tr.DeliveryMethod, "external") && tr.DeliveryUrl != "" && !strings.Contains(strings.ToLower(tr.DeliveryUrl), "embedded"))
			}
			if i, ok := seen[k]; ok {
				dst := &out[i]
				if dst.DeliveryUrl == "" {
					dst.DeliveryUrl = tr.DeliveryUrl
				}
				if dst.Language == "" {
					dst.Language = tr.Language
				}
				if dst.DisplayTitle == "" {
					dst.DisplayTitle = tr.DisplayTitle
				}
				if k.kind == "video" && !hasDolbyVision([]track{*dst}) && hasDolbyVision([]track{tr}) {
					dst.VideoRangeType = "DOVI"
				}
				if dst.Width == 0 {
					dst.Width = tr.Width
				}
				if dst.Height == 0 {
					dst.Height = tr.Height
				}
				if dst.BitDepth == 0 {
					dst.BitDepth = tr.BitDepth
				}
				if dst.BitRate == 0 {
					dst.BitRate = tr.BitRate
				}
				if dst.Channels == 0 {
					dst.Channels = tr.Channels
				}
				if len(dst.DvProfile) == 0 || string(dst.DvProfile) == "null" {
					dst.DvProfile = tr.DvProfile
				}
				if dst.Profile == "" {
					dst.Profile = tr.Profile
				}
				if dst.Codec == "" {
					dst.Codec = tr.Codec
				}
				if tr.IsExternal && !strings.EqualFold(dst.SubtitleLocationType, "InternalStream") {
					dst.IsExternal = true
				}
				continue
			}
			seen[k] = len(out)
			out = append(out, tr)
		}
	}
	return out
}

// Auto prefers the server's real default track, then a Chinese sidecar,
// a Chinese internal track, and finally a lone sidecar.
func autoSubtitle(s source) *int {
	var chosen, external *int
	count := 0
	for _, tr := range s.MediaStreams {
		if !strings.EqualFold(tr.Type, "subtitle") {
			continue
		}
		idx := tr.Index
		if s.DefaultSubtitleStreamIndex != nil && *s.DefaultSubtitleStreamIndex == idx {
			return &idx
		}
		if tr.IsDefault && s.DefaultSubtitleStreamIndex == nil {
			return &idx
		}
		if tr.IsExternal {
			external = &idx
			count++
		}
		title := strings.ToLower(tr.Language + " " + tr.DisplayTitle + " " + tr.Title + " " + tr.DeliveryUrl)
		for _, lang := range []string{"中文", "简体", "繁体", "中英", "雙語", "双语", "zh-", "zh_", "zh ", "chs", "cht", "chi ", "zho", "chinese", "cmn "} {
			if strings.Contains(title, lang) {
				if tr.IsExternal {
					chosen = &idx
				} else if chosen == nil {
					chosen = &idx
				}
				break
			}
		}
	}
	if chosen == nil && count == 1 {
		return external
	}
	return chosen
}
