package main

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Cold searches can take 10–14 seconds. All retries on a source share one
// playback deadline and are canceled as soon as a preferred source wins.
const dmRouteTimeout = 15 * time.Second
const dmFetchTimeout = 30 * time.Second

var (
	dmEpisodeNumber = regexp.MustCompile(`(?i)(?:第\s*([0-9]{1,5})\s*[集话話回期]|(?:^|[^a-z0-9])(?:s([0-9]{1,2})[ ._-]*)?ep?\s*([0-9]{1,5})(?:[^0-9]|$)|_([0-9]{1,5})$)`)
	dmAttribution   = regexp.MustCompile(`(?i)\s*(?:【[^】]*】(?:\s*from\s+.*)?|\s+from\s+[a-z0-9_.-]+)$`)
	dmLanguage      = regexp.MustCompile(`\s*[(（\[](?:日语|英语|普通话|国语|粤语|原声|中字)版?[)）\]]$`)
	dmMovie         = regexp.MustCompile(`(?i)电影|電影|剧场版|劇場版|movie|film`)
	dmAnimation     = regexp.MustCompile(`(?i)动漫|动画|動漫|動畫|番剧|番劇|国创|anime|animation`)
	dmSpecial       = regexp.MustCompile(`(?i)特别篇|特別篇|番外|特典|(?:^|[^a-z])(?:ova|oad|sp|specials?|tvspecial)(?:[^a-z]|$)`)
	dmSpecialTail   = regexp.MustCompile(`(?i)[\s._-]*(?:特别篇|特別篇|番外篇?|特典|ova|oad|sp|specials?)$`)
	dmSpecialNumber = regexp.MustCompile(`(?i)(?:特别篇|特別篇|番外篇?|特典|ova|oad|sp|specials?)\s*([0-9]{1,5})`)
	dmSpecialIndex  = regexp.MustCompile(`(?i)^s([0-9]{1,5})$`)
	dmSeries        = regexp.MustCompile(`(?i)电视剧|電視劇|番剧|番劇|动漫|動漫|tvseries|tmdbtv|jpdrama|网剧|網劇`)
	dmExtra         = regexp.MustCompile(`(?i)预告|預告|花絮|片花|访谈|解说版|先导片|trailer|teaser`)
)

func dmTitle(raw string) (string, int) {
	title := strings.TrimSpace(dmAttribution.ReplaceAllString(shortDanmu(raw, 256), ""))
	year := 0
	if m := releaseYear.FindStringSubmatch(title); m != nil {
		year, _ = strconv.Atoi(m[1])
		title = strings.TrimSpace(strings.TrimSuffix(title, m[0]))
	}
	return strings.TrimSpace(dmLanguage.ReplaceAllString(title, "")), year
}

func (h dmHit) tags() string {
	return h.Type + " " + h.TypeDescription + " " + dmAttribution.FindString(h.AnimeTitle)
}

// Check the work again after resolving an episode. A provider may select a
// live-action remake for an animated series with the same name.
func (h dmHit) workFits(it item, name string, strict bool) bool {
	title, year := dmTitle(h.AnimeTitle)
	tags := h.tags()
	movie := it.Type == "Movie"
	special := it.Type == "Episode" && it.ParentIndexNumber == 0
	if special {
		title = dmSpecialTail.ReplaceAllString(title, "")
		name = dmSpecialTail.ReplaceAllString(name, "")
	}
	key, season := splitSeason(title)
	want, explicit := splitSeason(dmLanguage.ReplaceAllString(name, ""))
	if key != "" && key != want || strict && key == "" {
		return false
	}
	if season > 0 && (explicit > 0 && season != explicit || it.Type == "Episode" && season != it.ParentIndexNumber) {
		return false
	}
	if movie || it.ParentIndexNumber == 1 {
		if year > 0 && it.ProductionYear > 0 && year != it.ProductionYear {
			return false
		}
		if strict && !h.byTMDB && it.ProductionYear > 0 && year == 0 {
			return false
		}
	}
	film := dmMovie.MatchString(tags)
	live := strings.Contains(tags, "电视剧") || strings.Contains(tags, "電視劇") || strings.EqualFold(h.Type, "jpdrama")
	if strings.EqualFold(h.Type, "musicvideo") || dmAnimation.MatchString(strings.Join(it.Genres, " ")) && live {
		return false
	}
	if movie {
		if live || (!film && (strings.EqualFold(h.Type, "tvseries") || strings.EqualFold(h.Type, "tmdbtv") || strings.EqualFold(h.Type, "web"))) {
			return false
		}
	} else if film {
		return false
	}
	if !special && dmSpecial.MatchString(tags) {
		return false
	}
	return true
}

func (w dmWork) canContain(it item, name string) bool {
	h := dmHit{AnimeTitle: w.AnimeTitle, Type: w.Type, TypeDescription: w.TypeDescription}
	return h.workFits(it, name, true)
}

// A unique /match result may omit metadata. A search result must positively
// identify the edition and the episode, even if it is the only candidate.
func (h dmHit) fits(it item, name string, strict bool) bool {
	if !h.workFits(it, name, strict) {
		return false
	}
	label := shortDanmu(h.EpisodeTitle, 256)
	if dmExtra.MatchString(label) && !dmExtra.MatchString(name) {
		return false
	}
	tags := h.tags()
	number := strings.Trim(string(h.EpisodeNumber), `"`)
	special := dmSpecial.MatchString(tags+" "+h.AnimeTitle+" "+label+" "+number) || dmSpecialIndex.MatchString(number) || dmSpecialIndex.MatchString(label)
	film := dmMovie.MatchString(tags) || (dmMovie.MatchString(label) && !dmMovie.MatchString(name))
	if it.Type == "Movie" {
		if special || dmEpisodeNumber.MatchString(label) && !film {
			return false
		}
		return film || !strict && !dmSeries.MatchString(tags)
	}
	if film && it.Type == "Episode" {
		return false
	}
	if it.Type != "Episode" || it.IndexNumber < 1 {
		return !strict
	}
	if special != (it.ParentIndexNumber == 0) {
		return false
	}
	title, _ := dmTitle(h.AnimeTitle)
	_, season := splitSeason(title)
	episode := 0
	if m := dmEpisodeNumber.FindStringSubmatch(label); m != nil {
		if m[2] != "" {
			season, _ = strconv.Atoi(m[2])
			if season != it.ParentIndexNumber {
				return false
			}
		}
		episode, _ = strconv.Atoi(m[1] + m[3] + m[4])
	} else if m := dmSpecialNumber.FindStringSubmatch(label + " " + number); special && m != nil {
		episode, _ = strconv.Atoi(m[1])
	} else {
		if special {
			if dmSpecialIndex.MatchString(label) {
				label = label[1:]
			}
			if dmSpecialIndex.MatchString(number) {
				number = number[1:]
			}
		}
		episode = regularNumber(label)
		if episode == 0 {
			episode = regularNumber(number)
		}
	}
	if strict && it.ParentIndexNumber > 1 && season != it.ParentIndexNumber {
		return false
	}
	if episode == 0 {
		return !strict && !special
	}
	return episode == it.IndexNumber
}
