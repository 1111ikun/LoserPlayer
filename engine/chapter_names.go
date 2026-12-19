package main

import (
	"regexp"
	"sort"
	"strings"
)

// Some servers put the chapter timestamp in Name even when Title contains
// a useful scene title. A timestamp or sequence number conveys no semantics.
var genericChapter = regexp.MustCompile("(?i)^(?:(?:chapter|章节|章節)[[:space:]._#-]*[0-9]+|第[0-9]+章|[0-9]+(?::[0-9]{2}){1,2}(?:[.,][0-9]+)?|[0-9]+)$")

func sceneName(ch chapter) string {
	for _, s := range []string{ch.Name, ch.Title, ch.DisplayTitle} {
		s = strings.TrimSpace(s)
		if s != "" && !strings.EqualFold(s, "chapter") && !strings.EqualFold(s, ch.MarkerType) && !genericChapter.MatchString(s) {
			return s
		}
	}
	return ""
}

// Preserve the selected cut's order, marker positions and image indices.
// An explicitly empty list belongs to this cut and never imports another list.
func playbackChapters(src source, item []chapter) []chapter {
	rows := src.Chapters
	if rows == nil {
		rows, item = item, nil
	}
	if len(rows) == 0 {
		return rows
	}
	out := append([]chapter(nil), rows...)
	titles := append([]chapter(nil), item...)
	sort.SliceStable(titles, func(i, j int) bool { return titles[i].StartPositionTicks < titles[j].StartPositionTicks })
	const tolerance = 500000 // 50 ms in Emby ticks
	for i := range out {
		ch := &out[i]
		name := sceneName(*ch)
		at := ch.StartPositionTicks
		j := sort.Search(len(titles), func(k int) bool { return titles[k].StartPositionTicks >= at-tolerance })
		for ; j < len(titles) && titles[j].StartPositionTicks <= at+tolerance; j++ {
			other := titles[j]
			if name == "" {
				name = sceneName(other)
			}
			if (ch.MarkerType == "" || strings.EqualFold(ch.MarkerType, "Chapter")) && other.MarkerType != "" {
				ch.MarkerType = other.MarkerType
			}
		}
		ch.Name = name
	}
	return out
}
