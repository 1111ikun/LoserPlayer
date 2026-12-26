package main

import (
	"bytes"
	"compress/gzip"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

// Compact title/ID pairs from the public PGC directory. See tools/danmu_index.py.
// Build the alias map once, not for every episode change or keystroke.
//
//go:embed danmu_index.json.gz
var danmuIndex []byte

type commentWork struct {
	id, label string
	movie     bool
	year      int
}
type titleSeason struct {
	title  string
	season int
}
type commentIndex struct {
	byTitle map[titleSeason][]*commentWork
	byID    map[string]*commentWork
}

func (d *commentIndex) add(work *commentWork, title string) {
	key, n := splitSeason(title)
	if key == "" {
		return
	}
	k := titleSeason{key, max(1, n)}
	if !slices.Contains(d.byTitle[k], work) {
		d.byTitle[k] = append(d.byTitle[k], work)
	}
}

var commentTitles = sync.OnceValue(func() *commentIndex {
	d := &commentIndex{map[titleSeason][]*commentWork{}, map[string]*commentWork{}}
	var entries []struct {
		Season, Media int64
		Title         string
		Movie         bool
	}
	if z, err := gzip.NewReader(bytes.NewReader(danmuIndex)); err == nil {
		defer z.Close()
		if json.NewDecoder(z).Decode(&entries) != nil {
			entries = nil
		}
	}
	for _, e := range entries {
		id := fmt.Sprintf("ss:%d", e.Season)
		w := &commentWork{id: id, label: e.Title, movie: e.Movie}
		d.byID[id], d.byID[fmt.Sprintf("md:%d", e.Media)] = w, w
		d.add(w, e.Title)
	}
	for _, s := range seriesIndex().Shows {
		if len(s.Title) == 0 {
			continue
		}
		id := fmt.Sprintf("md:%d", s.ID)
		w := d.byID[id]
		if w == nil {
			w = &commentWork{id: id, label: s.Title[0], movie: s.Movie}
			d.byID[id] = w
		}
		w.year = s.Year
		for _, t := range s.Title {
			d.add(w, t)
		}
	}
	return d
})

var releaseEpisode = regexp.MustCompile(`(?i)^(.+?)[ ._-]+s([0-9]{1,2})[ ._-]*e([0-9]{1,4})(?:[ ._-].*)?$`)
var releaseYear = regexp.MustCompile(`\s*[(（\[]((?:19|20)[0-9]{2})[)）\]]$`)
var releaseExt = regexp.MustCompile(`(?i)\.(?:strm|mkv|mp4|avi|mov|ts|m4v)$`)

// Only use display metadata. Never inspect a source path, a redirect, or the
// bytes of a STRM pointer. Some servers put a release label in the title field.
func commentTitle(s string) string {
	s = shortDanmu(s, 200)
	if strings.ContainsAny(s, `\?&#`) || strings.Contains(s, "://") || strings.HasPrefix(s, "/") || strings.Count(s, "/") > 1 {
		return ""
	}
	s = releaseExt.ReplaceAllString(s, "")
	if m := releaseEpisode.FindStringSubmatch(s); m != nil {
		s = m[1]
	}
	return strings.TrimSpace(releaseYear.ReplaceAllString(s, ""))
}
func commentItem(it item) item {
	if it.Type == "Video" || it.Type == "Episode" && it.SeriesName == "" {
		if m := releaseEpisode.FindStringSubmatch(strings.TrimSpace(it.Name)); m != nil {
			sn, _ := strconv.Atoi(m[2])
			ep, _ := strconv.Atoi(m[3])
			if it.Type == "Video" {
				it.Type, it.ParentIndexNumber, it.IndexNumber = "Episode", sn, ep
			}
			if sn == it.ParentIndexNumber && (it.IndexNumber == 0 || it.IndexNumber == ep) {
				it.SeriesName, it.IndexNumber = m[1], ep
			}
		}
	}
	it.SeriesName = commentTitle(it.SeriesName)
	it.Name = commentTitle(it.Name)
	return it
}

// Treat a pasted public link as a number, never as a URL to request. Discard
// query strings (including tracking parameters) and reject unrelated hosts.
var commentCode = regexp.MustCompile(`(?i)^(ss|md|ep):?([1-9][0-9]{0,15})$`)

func publicCode(s string) string {
	if u, err := url.Parse(s); err == nil && u.IsAbs() && u.Host != "" {
		if u.Scheme != "https" || u.User != nil || (u.Host != "www.bilibili.com" && u.Host != "m.bilibili.com" && u.Host != "bilibili.com") {
			return ""
		}
		p := strings.TrimSuffix(u.Path, "/")
		if !strings.HasPrefix(p, "/bangumi/play/") && !strings.HasPrefix(p, "/bangumi/media/") {
			return ""
		}
		s = p[strings.LastIndex(p, "/")+1:]
	}
	if m := commentCode.FindStringSubmatch(s); m != nil {
		return strings.ToLower(m[1]) + ":" + m[2]
	}
	return ""
}

func (c *client) publicChoices(ctx context.Context, it item, query string, manual bool) ([]danmuChoice, bool) {
	it = commentItem(it)
	query = strings.TrimSpace(query)
	if manual {
		if id := publicCode(query); id != "" {
			return []danmuChoice{{id, "哔哩哔哩 · " + strings.ReplaceAll(id, ":", "")}}, false
		}
	}
	movie := it.Type == "Movie"
	names := []string{it.Name, it.OriginalTitle}
	year, season := it.ProductionYear, it.ParentIndexNumber
	md := int64(0)
	display := it.Name
	if it.Type == "Episode" {
		display = it.SeriesName
	}
	explicit := manual && query != "" && titleKey(commentTitle(query)) != titleKey(display)
	if explicit {
		names = []string{query}
		year = 0
	} else if movie {
		md = seriesIndex().Media["movie"+it.ProviderIds["Tmdb"]]
	} else if it.Type == "Episode" {
		names, year = []string{it.SeriesName}, 0
		if shareID(it.SeriesId) {
			var show item
			if manual && query != "" {
				show, _ = cachedAnchor(ctx, c, it.SeriesId)
			} else {
				show, _ = pickerAnchor(ctx, c, it.SeriesId)
			}
			if show.Type == "Series" {
				names = append(names, show.Name, show.OriginalTitle)
				year = show.ProductionYear
				if season == 1 {
					md = seriesIndex().Media["tv"+show.ProviderIds["Tmdb"]]
				}
			}
		}
	} else {
		return nil, false
	}
	catalog := commentTitles()
	var exact, alternatives []danmuChoice
	seen := map[string]bool{}
	add := func(w *commentWork, same bool) {
		if seen[w.id] {
			return
		}
		seen[w.id] = true
		label := w.label
		if w.year > 0 {
			label += fmt.Sprintf(" · %d", w.year)
		}
		v := danmuChoice{w.id, shortDanmu(label, 70)}
		if same {
			exact = append(exact, v)
		} else {
			alternatives = append(alternatives, v)
		}
	}
	if md > 0 {
		id := fmt.Sprintf("md:%d", md)
		if w := catalog.byID[id]; w != nil {
			add(w, true)
		} else {
			label := names[0]
			if label == "" && len(names) > 1 {
				label = names[1]
			}
			if label == "" {
				label = "TMDB 对应作品"
			}
			add(&commentWork{id: id, label: label}, true)
		}
		if !manual {
			return exact, true
		}
	}
	var keys []titleSeason
	for _, name := range names {
		k, n := splitSeason(commentTitle(name))
		if k == "" {
			continue
		}
		if n == 0 {
			n = max(1, season)
		}
		key := titleSeason{k, n}
		if slices.Contains(keys, key) {
			continue
		}
		keys = append(keys, key)
		for _, w := range catalog.byTitle[key] {
			if it.Type == "" || w.movie == movie {
				add(w, year == 0 || w.year == 0 || year == w.year || season > 1)
			}
		}
	}
	if len(keys) == 0 {
		return exact, false
	}
	// An unnumbered first season must never auto-match a sequel. Broader
	// candidates, including other seasons, are offered only for manual review.
	partial := func(title string) bool {
		return manual && slices.ContainsFunc(keys, func(k titleSeason) bool {
			return strings.Contains(title, k.title) || utf8.RuneCountInString(title) >= 3 && strings.HasPrefix(k.title, title)
		})
	}
	if !movie && (len(exact) == 0 || manual && query == "") {
		for _, w := range c.weekly(ctx, false) {
			if w.SeasonID <= 0 {
				continue
			}
			k, n := splitSeason(w.Title)
			same := slices.Contains(keys, titleSeason{k, max(1, n)})
			if same || partial(k) {
				add(&commentWork{id: fmt.Sprintf("ss:%d", w.SeasonID), label: w.Title}, same)
			}
		}
	}
	if !manual && len(exact) == 1 {
		return exact, true
	}
	// Some platforms publish one continuous list for several library seasons.
	// Offer the show without guessing an offset into that list.
	if !manual && len(exact) == 0 && season > 1 {
		for _, key := range keys {
			for _, w := range catalog.byTitle[titleSeason{key.title, 1}] {
				if !w.movie {
					add(w, false)
				}
			}
		}
	}
	if manual {
		for k, entries := range catalog.byTitle {
			if !partial(k.title) {
				continue
			}
			for _, w := range entries {
				if it.Type == "" || w.movie == movie {
					add(w, false)
				}
			}
		}
	}
	slices.SortFunc(alternatives, func(a, b danmuChoice) int {
		if diff := utf8.RuneCountInString(a.Label) - utf8.RuneCountInString(b.Label); diff != 0 {
			return diff
		}
		return strings.Compare(a.Label+a.ID, b.Label+b.ID)
	})
	list := append(exact, alternatives...)
	return list[:min(len(list), 80)], false
}
