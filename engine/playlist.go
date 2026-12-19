package main

import (
	"errors"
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
