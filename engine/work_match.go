package main

import (
	"cmp"
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"
)

// Only compare identifiers from the same level. A TMDB episode, season and
// series have unrelated IDs. A title is a lookup hint, never a match.
func workMatch(a, b providerIDs) (same, conflict bool) {
	for _, key := range []string{"Tmdb", "Tvdb", "Imdb"} {
		if a[key] != "" && b[key] != "" {
			return a[key] == b[key], a[key] != b[key]
		}
	}
	return false, false
}

func pickerItem(it item) bool {
	return it.Id != "" && !strings.HasPrefix(it.Id, "lp~") && !it.IsVirtualItem && !it.IsMissing && it.LocationType != "Virtual"
}

func (j *exploreJob) matched(ctx context.Context, c *client) ([]item, string, error) {
	if c == j.base {
		return []item{j.anchor}, "", nil
	}
	work := j.work
	if len(work.ProviderIds) == 0 || work.Type != "Series" && work.Type != "Movie" {
		return nil, "缺少作品 ID，未合并", nil
	}
	episode := j.anchor.Type == "Episode"
	if episode && (j.anchor.ParentIndexNumber < 1 || j.anchor.IndexNumber < 1) {
		return nil, "特别篇需手动选集", nil
	}

	// Some Emby versions ignore the provider filter, reject it or return only
	// the first unrelated page. Fall back to the localized and original names.
	type lookup struct{ key, value string }
	var attempts []lookup
	for _, key := range []string{"Tmdb", "Tvdb", "Imdb"} {
		if id := work.ProviderIds[key]; id != "" {
			attempts = append(attempts, lookup{"AnyProviderIdEquals", strings.ToLower(key) + "." + id})
			break
		}
	}
	for _, name := range []string{work.Name, work.OriginalTitle} {
		name = strings.TrimSpace(name)
		if name != "" && len(name) <= 512 && (len(attempts) == 0 || !strings.EqualFold(name, attempts[len(attempts)-1].value)) {
			attempts = append(attempts, lookup{"SearchTerm", name})
		}
	}
	var out []item
	seen := map[string]bool{}
	parents := map[string]bool{}
	budget := 8
	reason := "未找到相同作品"
	var lastErr error
	queried := false
	for _, try := range attempts {
		args := url.Values{"UserId": {c.user}, "Recursive": {"true"}, "IncludeItemTypes": {work.Type}, try.key: {try.value}, "Fields": {"ProviderIds,OriginalTitle,ProductionYear"}, "EnableImages": {"false"}, "Limit": {"32"}}
		var page itemPage
		if e := c.call(ctx, c.path()+"/Items?"+args.Encode(), nil, &page); e != nil {
			if errors.Is(e, errUnauthorized) || ctx.Err() != nil {
				return nil, "", e
			}
			lastErr = e
			continue
		}
		queried = true
		exactFirst(page.Items, work.Name)
		for _, row := range page.Items[:min(32, len(page.Items))] {
			if row.Type != work.Type || !pickerItem(row) || seen[row.Id] {
				continue
			}
			same, conflict := workMatch(work.ProviderIds, row.ProviderIds)
			if conflict {
				continue
			}
			var detail item
			if !same {
				// An ID-less row from an unfiltered library is not evidence.
				if budget <= 0 || try.key != "SearchTerm" && row.Name != "" && !strings.EqualFold(row.Name, work.Name) && !strings.EqualFold(row.Name, work.OriginalTitle) {
					continue
				}
				budget--
				d, e := readLibraryItem(ctx, c, row.Id)
				if e != nil {
					lastErr = e
					continue
				}
				if ok, _ := workMatch(work.ProviderIds, d.ProviderIds); !ok || d.Type != work.Type || !pickerItem(d) {
					continue
				}
				detail = d
			}
			seen[row.Id] = true
			if episode {
				reason = "缺少当前集"
				episodes, e := j.matchEpisodes(ctx, c, row.Id, parents)
				if e != nil {
					lastErr = e
					continue
				}
				out = append(out, episodes...)
			} else {
				if detail.Id == "" {
					d, e := readLibraryItem(ctx, c, row.Id)
					if e != nil {
						lastErr = e
						continue
					}
					detail = d
				}
				if _, wrong := workMatch(work.ProviderIds, detail.ProviderIds); !wrong && detail.Type == j.anchor.Type && pickerItem(detail) {
					out = append(out, detail)
				}
			}
		}
		if len(out) > 0 {
			return out, "", nil
		}
	}
	if !queried || lastErr != nil && len(seen) > 0 {
		return nil, "", lastErr
	}
	return nil, reason, nil
}

func (j *exploreJob) matchEpisodes(ctx context.Context, c *client, series string, parents map[string]bool) ([]item, error) {
	anchor := j.anchor
	base := "/Shows/" + url.PathEscape(series)
	checked := map[string]bool{}
	var lastErr error
	var out []item
	// Emby can group several library folders into one show. A later season
	// (and its episodes) may refer to a different, physical series record.
	// Verify each such parent once per remote search, never by title alone.
	sameSeries := func(id string) bool {
		if id == "" || id == series {
			return true
		}
		if ok, known := parents[id]; known {
			return ok
		}
		if len(parents) >= 8 || strings.HasPrefix(id, "lp~") || ctx.Err() != nil {
			return false
		}
		parent, err := readLibraryItem(ctx, c, id)
		if err != nil {
			lastErr = err
		}
		same, _ := workMatch(j.work.ProviderIds, parent.ProviderIds)
		parents[id] = err == nil && parent.Type == "Series" && pickerItem(parent) && same
		return parents[id]
	}
	// Season takes a number. SeasonId takes the remote season's library id.
	// Never pass the local season id to a different server.
	for pass := 0; pass < 2; pass++ {
		args := url.Values{"UserId": {c.user}, "EnableImages": {"false"}, "EnableTotalRecordCount": {"true"}, "Fields": {"SeriesId,SeasonId,ParentIndexNumber,IndexNumber"}, "IsMissing": {"false"}, "Limit": {"100"}}
		seasonID := ""
		if pass == 0 {
			args.Set("Season", strconv.Itoa(anchor.ParentIndexNumber))
		} else {
			if j.work.Name == "" && j.work.OriginalTitle == "" && anchor.SeasonId == "" && anchor.SeriesId == "" {
				break
			}
			var seasons itemPage
			if e := c.call(ctx, base+"/Seasons?"+url.Values{"UserId": {c.user}, "EnableImages": {"false"}}.Encode(), nil, &seasons); e != nil {
				break
			}
			for _, s := range seasons.Items {
				if pickerItem(s) && (s.Type == "" || s.Type == "Season") && s.IndexNumber == anchor.ParentIndexNumber && sameSeries(s.SeriesId) {
					seasonID = s.Id
					break
				}
			}
			if seasonID == "" {
				break
			}
			args.Set("SeasonId", seasonID)
		}
		visited := map[string]bool{}
		for start := 0; start < 2000; {
			args.Set("StartIndex", strconv.Itoa(start))
			var page itemPage
			if e := c.call(ctx, base+"/Episodes?"+args.Encode(), nil, &page); e != nil {
				lastErr = e
				break
			}
			before := len(visited)
			for _, row := range page.Items {
				visited[row.Id] = true
				if !pickerItem(row) || checked[row.Id] || row.IndexNumber != anchor.IndexNumber || row.ParentIndexNumber != 0 && row.ParentIndexNumber != anchor.ParentIndexNumber {
					continue
				}
				if (seasonID != "" && row.SeasonId != "" && row.SeasonId != seasonID) || !sameSeries(row.SeriesId) {
					continue
				}
				it, e := readLibraryItem(ctx, c, row.Id)
				if e != nil {
					lastErr = e
					continue
				}
				if !pickerItem(it) || it.Type != "Episode" || it.IndexNumber != 0 && it.IndexNumber != anchor.IndexNumber || it.ParentIndexNumber != 0 && it.ParentIndexNumber != anchor.ParentIndexNumber {
					continue
				}
				if (seasonID != "" && it.SeasonId != "" && it.SeasonId != seasonID) || !sameSeries(it.SeriesId) {
					continue
				}
				if row.ParentIndexNumber == 0 && it.ParentIndexNumber == 0 && (seasonID == "" || it.SeasonId != seasonID && row.SeasonId != seasonID) {
					continue
				}
				checked[row.Id] = true
				it.IndexNumber = anchor.IndexNumber
				it.ParentIndexNumber = anchor.ParentIndexNumber
				it.SeriesId = cmp.Or(it.SeriesId, row.SeriesId, series)
				out = append(out, it)
				if len(out) >= 12 {
					break
				}
			}
			start += len(page.Items)
			if len(out) > 0 || len(visited) == before || page.TotalRecordCount > 0 && start >= page.TotalRecordCount || page.TotalRecordCount <= 0 && len(page.Items) < 100 {
				break
			}
		}
		if len(out) > 0 {
			return out, nil
		}
	}
	return nil, lastErr
}
