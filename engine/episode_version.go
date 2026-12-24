package main

import (
	"regexp"
	"strconv"
	"strings"
)

// Source IDs identify files, not editions across episodes. Remember only a
// normalized signature, scoped to this account and series, never a path/URL.
type episodeVersion struct {
	series              string
	Quality             int
	Label, Codec, Range string
	Bitrate             int64
}

var qualityLabel = regexp.MustCompile(`(?i)(?:^|[^0-9])(4320|2160|1440|1080|720|576|480|360)(?:[pi]|[^0-9]|$)`)
var episodeNumber = regexp.MustCompile(`(?i)s[0-9]+[ ._-]*e[0-9]+|(?:episode|ep|第)[ ._-]*[0-9]+[集话]?`)

func videoQuality(t track, label string) int {
	// A cropped 1920x800 encode is normally labeled 1080p.
	switch {
	case t.Width >= 7000 || t.Height >= 4000:
		return 4320
	case t.Width >= 3500 || t.Height >= 2000:
		return 2160
	case t.Width >= 2400 || t.Height >= 1350:
		return 1440
	case t.Width >= 1800 || t.Height >= 1000:
		return 1080
	case t.Width >= 1200 || t.Height >= 700:
		return 720
	}
	if m := qualityLabel.FindStringSubmatch(label); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	if strings.Contains(label, "4k") || strings.Contains(label, "uhd") {
		return 2160
	}
	if strings.Contains(label, "fhd") || strings.Contains(label, "full hd") {
		return 1080
	}
	return max(0, t.Height)
}

func versionOf(src source) episodeVersion {
	var video track
	for _, t := range src.MediaStreams {
		if strings.EqualFold(t.Type, "video") {
			video = t
			break
		}
	}
	label := strings.ToLower(strings.TrimSpace(src.Name))
	v := episodeVersion{Quality: videoQuality(video, label+" "+strings.ToLower(video.DisplayTitle)), Bitrate: src.Bitrate,
		Codec: strings.ToLower(video.Codec), Range: strings.ToLower(video.VideoRangeType)}
	if v.Range == "" {
		v.Range = strings.ToLower(video.VideoRange)
	}
	if label != "" {
		v.Label = digest(episodeNumber.ReplaceAllString(label, "#"))
	}
	if v.Bitrate <= 0 {
		v.Bitrate = video.BitRate
	}
	return v
}

// One decision for prefetch, the Next button, automatic playback and the
// default selection after reopening. Never assume a stable server ordering.
func (want *episodeVersion) choose(sources []source) int {
	best, quality, score := -1, int64(0), -1
	var delta int64
	for i, src := range sources {
		if src.Id == "" || src.IsInfiniteStream || src.RequiresOpening {
			continue
		}
		if want == nil {
			return i
		}
		v := versionOf(src)
		var distance int64
		if want.Quality > 0 {
			distance = int64(want.Quality) - int64(v.Quality)
			if distance < 0 {
				distance = -distance
			}
			if v.Quality == 0 {
				distance = 1 << 32
			}
		}
		n := 0
		if want.Label != "" && want.Label == v.Label {
			n += 8
		}
		if want.Range != "" && want.Range == v.Range {
			n += 4
		}
		if want.Codec != "" && want.Codec == v.Codec {
			n += 2
		}
		if v.Quality < want.Quality {
			n++
		}
		var diff int64
		if want.Bitrate > 0 {
			diff = want.Bitrate - max(0, v.Bitrate)
			if diff < 0 {
				diff = -diff
			}
			if v.Bitrate <= 0 {
				diff = 1<<63 - 1
			}
		}
		if best < 0 || distance < quality || distance == quality && (n > score || n == score && diff < delta) {
			best, quality, score, delta = i, distance, n, diff
		}
	}
	return best
}

func (c *client) preferredVersion(series string) *episodeVersion {
	if series == "" || c.loginID == 0 {
		return nil
	}
	key := seriesID(c, series)
	// Stopped reports run asynchronously and may still be waiting for
	// the server when the next episode's detail is requested.
	if v := c.version.Load(); v != nil && v.series == key {
		return v
	}
	options, _ := preferences(c, key, 0)
	return options.Version
}

// A detail screen may have an explicit selection before any playback exists.
// Match by format and track identity, never by IDs or indexes across episodes.
type trackSelection struct {
	Source          string
	Audio, Subtitle *int
}

func matchedTracks(q command, dst source) trackSelection {
	match := func(kind string, id *int) *int {
		if q.Previous == nil || id == nil {
			return nil
		}
		if kind == "subtitle" && *id == -1 {
			return id
		}
		for _, t := range q.Previous.MediaStreams {
			if t.Index == *id && strings.EqualFold(t.Type, kind) {
				return signature(t).match(dst.MediaStreams, kind)
			}
		}
		return nil
	}
	return trackSelection{dst.Id, match("audio", q.Audio), match("subtitle", q.Subtitle)}
}
func (it *item) transfer(q command) {
	pref := versionOf(*q.Previous)
	if i := pref.choose(it.MediaSources); i >= 0 {
		dst := it.MediaSources[i]
		it.PreferredSourceId = dst.Id
		draft := matchedTracks(q, dst)
		it.Draft = &draft
	}
}
