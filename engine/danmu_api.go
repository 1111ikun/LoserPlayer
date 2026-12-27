package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
)

// Each endpoint can have a different shape. Keep the enclosing work on every
// episode so a search never loses the distinction between a movie and a series.
type dmWork struct {
	AnimeID                           json.Number
	AnimeTitle, Type, TypeDescription string
	Episodes                          []dmHit
}

func (work dmWork) hits() []dmHit {
	for i := range work.Episodes {
		h := &work.Episodes[i]
		if work.AnimeTitle != "" {
			h.AnimeTitle = work.AnimeTitle
		}
		if work.Type != "" {
			h.Type = work.Type
		}
		if work.TypeDescription != "" {
			h.TypeDescription = work.TypeDescription
		}
	}
	return work.Episodes
}

func validDanmuID(id string) bool {
	n, err := strconv.ParseUint(id, 10, 64)
	return err == nil && n != 0
}

type dmStatus struct {
	Success   *bool
	ErrorCode json.Number
}

func (s dmStatus) check() error {
	if s.Success != nil && !*s.Success {
		return dmAPIError(s.ErrorCode)
	}
	return nil
}

func (c *client) dmJSON(ctx context.Context, s dmProvider, path string, body []byte, result interface{ check() error }) error {
	attempt, stop := context.WithTimeout(ctx, dmRouteTimeout)
	defer stop()
	raw, err := c.dmRequest(attempt, &s, path, body)
	if err != nil {
		return err
	}
	if json.Unmarshal(raw, result) != nil {
		return errDanmu
	}
	return result.check()
}

func (c *client) dmDownload(ctx context.Context, s dmProvider, id string, ticks int64) ([]danmuLine, error) {
	return c.dmReadComments(ctx, s, id, ticks, false)
}

func (c *client) dmReadComments(ctx context.Context, s dmProvider, id string, ticks int64, probe bool) ([]danmuLine, error) {
	if !validDanmuID(id) {
		return nil, errors.New("无效的弹幕分集")
	}
	path := "/comment/" + id + "?format=json&withRelated=" + strconv.FormatBool(!probe)
	if !s.official() && ticks > 0 {
		path += "&duration=true"
	}
	attempt, stop := context.WithTimeout(ctx, dmRouteTimeout)
	defer stop()
	body, err := c.dmOpen(attempt, &s, path, nil)
	if err != nil || body == nil {
		return nil, err
	}
	defer body.Close()
	if probe {
		return decodeDanmuStream(attempt, body, 0, 64*1024, 5)
	}
	return decodeDanmu(attempt, body, ticks, 32*mib)
}

func (c *client) dmDetails(ctx context.Context, s dmProvider, work dmWork) ([]dmHit, error) {
	id := work.AnimeID.String()
	if !validDanmuID(id) {
		return nil, errors.New("无效的作品编号")
	}
	var data struct {
		dmStatus
		Bangumi dmWork
	}
	if e := c.dmJSON(ctx, s, "/bangumi/"+id, nil, &data); e != nil {
		return nil, e
	}
	detail := data.Bangumi
	if detail.Episodes == nil || detail.AnimeID != "" && detail.AnimeID != work.AnimeID {
		return nil, errDanmu
	}
	if detail.AnimeTitle == "" {
		detail.AnimeTitle = work.AnimeTitle
	}
	if detail.Type == "" {
		detail.Type = work.Type
	}
	if detail.TypeDescription == "" {
		detail.TypeDescription = work.TypeDescription
	}
	return detail.hits(), nil
}

func (c *client) dmSearch(ctx context.Context, s dmProvider, path string, args url.Values) ([]dmWork, error) {
	var result struct {
		dmStatus
		Animes []dmWork
	}
	if s.official() {
		args.Set("v2", "true")
	}
	if e := c.dmJSON(ctx, s, "/search/"+path+"?"+args.Encode(), nil, &result); e != nil {
		return nil, e
	}
	if result.Animes == nil {
		return nil, errDanmu
	}
	return result.Animes, nil
}

// LogVar's "movie" filter belongs to search/episodes. The official API
// instead accepts a typed TMDB work ID and special episode numbers.
func dmEpisodeArgs(s dmProvider, it item, name string, typed bool) url.Values {
	args := url.Values{"anime": {name}}
	switch it.Type {
	case "Movie":
		if !s.official() {
			args.Set("episode", "movie")
		}
	case "Episode":
		if !typed && it.IndexNumber > 0 {
			n := strconv.Itoa(it.IndexNumber)
			if s.official() && it.ParentIndexNumber == 0 {
				n = "S" + n
			}
			args.Set("episode", n)
		}
	}
	if id := it.ProviderIds["Tmdb"]; !typed && s.official() && validDanmuID(id) && (it.Type == "Movie" || it.Type == "Episode") {
		args.Set("tmdbId", id)
		if it.Type == "Movie" {
			args.Set("tmdbIdType", "1")
		} else {
			args.Set("tmdbIdType", "0")
		}
	}
	return args
}

func dmFilenames(it item, name string) []string {
	var suffix string
	if it.Type == "Episode" {
		if it.IndexNumber <= 0 || it.ParentIndexNumber < 0 {
			return nil
		}
		suffix = fmt.Sprintf(" S%02dE%02d", it.ParentIndexNumber, it.IndexNumber)
	}
	names := []string{name + suffix}
	if it.ProductionYear >= 1888 && it.ProductionYear <= 2100 && (it.Type == "Movie" || it.Type == "Episode" && it.ParentIndexNumber == 1) {
		names = append(names, fmt.Sprintf("%s (%d)%s", name, it.ProductionYear, suffix))
	}
	return names
}

func (c *client) dmFileMatch(ctx context.Context, s dmProvider, file string) ([]dmHit, bool, error) {
	body := map[string]string{"fileName": file}
	if s.official() {
		body["matchMode"] = "fileNameOnly"
	}
	raw, _ := json.Marshal(body)
	var data struct {
		dmStatus
		IsMatched bool
		Matches   []dmHit
	}
	if e := c.dmJSON(ctx, s, "/match", raw, &data); e != nil {
		return nil, false, e
	}
	return data.Matches, data.IsMatched && len(data.Matches) == 1, nil
}

func dmWorkChoices(works []dmWork) []danmuChoice {
	var list []danmuChoice
	seen := map[string]bool{}
	for _, w := range works {
		id := w.AnimeID.String()
		title := shortDanmu(w.AnimeTitle, 80)
		if validDanmuID(id) && !seen[id] && title != "" {
			seen[id] = true
			list = append(list, danmuChoice{"a" + id, title + " · 选择分集"})
			if len(list) >= 100 {
				break
			}
		}
	}
	return list
}
