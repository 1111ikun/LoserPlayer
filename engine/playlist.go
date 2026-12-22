package main

import (
	"errors"
	"slices"
	"sort"
	"strings"
)

const episodePageSize = 200

type episodeRef struct {
	Id, Name, SeriesId, SeasonId, Type string
	IndexNumber, ParentIndexNumber     int
}

// Keep lightweight episode metadata across progress reports. Use the
// returned page length, as servers may bound or ignore our page size.
func (c *client) episodeList(series string) (any, error) {
	if series == "" {
		return nil, errors.New("缺少剧集 ID")
	}
	return c.lists.get(pageKey{kind: "playlist", series: series}, func() (any, error) {
		var out []episodeRef
		seen := map[string]bool{}
		for offset := 0; offset < 20000; {
			p, err := c.query(command{Kind: "playlist", Series: series, Offset: offset}, "")
			if err != nil {
				return nil, err
			}
			before := len(seen)
			for _, it := range p.Items {
				if it.Id == "" || seen[it.Id] {
					continue
				}
				seen[it.Id] = true
				if it.SeriesId != "" && it.SeriesId != series || it.IsMissing || it.IsVirtualItem || strings.EqualFold(it.LocationType, "Virtual") || it.Type != "" && !strings.EqualFold(it.Type, "Episode") {
					continue
				}
				out = append(out, episodeRef{it.Id, it.Name, series, it.SeasonId, "Episode", it.IndexNumber, it.ParentIndexNumber})
			}
			offset += len(p.Items)
			if before == len(seen) || (p.TotalRecordCount > 0 && offset >= p.TotalRecordCount) || (p.TotalRecordCount == 0 && len(p.Items) < episodePageSize) {
				break
			}
		}
		sort.SliceStable(out, func(i, j int) bool {
			a, b := out[i], out[j]
			if a.ParentIndexNumber != b.ParentIndexNumber {
				return a.ParentIndexNumber < b.ParentIndexNumber
			}
			return a.IndexNumber < b.IndexNumber
		})
		return out, nil
	})
}

// Emby-compatible servers may ignore SortOrder on /Shows/{id}/Episodes.
// Read the slice counting backwards from the season's end. Never mutate
// the shared ascending page used by other windows and the playback queue.
func (c *client) reverseSeason(q command) (*itemPage, error) {
	const limit = 24
	fetch := func(offset int) (*itemPage, error) {
		raw, err := c.page(command{Kind: "season", ID: q.ID, Series: q.Series, Offset: offset})
		if err != nil {
			return nil, err
		}
		return raw.(*itemPage), nil
	}
	first, err := fetch(0)
	if err != nil {
		return nil, err
	}
	total := first.TotalRecordCount
	if total <= 0 {
		// Without a count, find the last page. Stop on a repeated page
		// from a server that ignores StartIndex.
		p := first
		for len(p.Items) > 0 {
			total += len(p.Items)
			if len(p.Items) < limit || total >= 20000 {
				break
			}
			p, err = fetch(total)
			if err != nil {
				return nil, err
			}
			if len(p.Items) > 0 && p.Items[0].Id != "" && p.Items[0].Id == first.Items[0].Id {
				break
			}
		}
	}
	out := &itemPage{TotalRecordCount: total}
	end := max(0, total-max(q.Offset, 0))
	for at := max(0, end-limit); at < end; {
		p, err := fetch(at)
		if err != nil {
			return nil, err
		}
		n := min(end-at, len(p.Items))
		if n == 0 {
			break
		}
		out.Items = append(out.Items, p.Items[:n]...)
		at += n
	}
	slices.Reverse(out.Items)
	return out, nil
}

// A resume row may point at a concrete file while the show lists the
// representative of a merged episode. Resolve it only inside the same show
// and season, without ever changing the shared playlist.
func (c *client) playlistFor(series, id string) ([]episodeRef, error) {
	raw, err := c.episodeList(series)
	if err != nil {
		return nil, err
	}
	rows := raw.([]episodeRef)
	if id == "" || len(rows) == 0 || slices.ContainsFunc(rows, func(e episodeRef) bool { return e.Id == id }) {
		return rows, nil
	}
	cur, err := c.metadata(id)
	if err != nil {
		return nil, err
	}
	if cur.Id != id || cur.SeriesId != series || cur.Type != "Episode" || cur.IndexNumber <= 0 {
		return rows, nil
	}
	for i, e := range rows {
		if e.IndexNumber == cur.IndexNumber && e.ParentIndexNumber == cur.ParentIndexNumber &&
			(e.SeasonId == "" || cur.SeasonId == "" || e.SeasonId == cur.SeasonId) {
			rows = slices.Clone(rows)
			rows[i].Id = id
			break
		}
	}
	return rows, nil
}
