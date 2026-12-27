package main

import (
	"sync"
	"time"
)

// A short-lived per-login cache coalesces simultaneous visits. List responses are
// sanitized. Private detail metadata is kept in Go under a separate key namespace.
type pageKey struct {
	kind, id, series, text string
	offset                 int
}
type pageResult struct {
	done    chan struct{}
	data    any
	err     error
	expires time.Time
}
type pageCache struct {
	sync.Mutex
	rows                    map[pageKey]*pageResult
	resumeFirst, resumeLast string
	resumeOffset            int
	hearts                  map[string]heartState
	hidden                  map[string]bool // Emby 4.8 omits HideFromResume from item details
}

func (p *pageCache) reset() {
	p.Lock()
	p.rows = nil
	p.resumeFirst, p.resumeLast, p.resumeOffset = "", "", 0
	p.Unlock()
}

func (c *client) page(q command) (any, error) {
	if q.Kind == "library" && q.Text == "" {
		q.Text = optionsFor(c).Filters[digest(q.ID)]
	}
	k := pageKey{"list/" + q.Kind, q.ID, q.Series, q.Text, q.Offset}
	if q.Refresh {
		c.pages.Lock()
		// Bypass completed snapshots, but join an in-flight fetch for the
		// same user and page (e.g. returning to the foreground twice).
		if r := c.pages.rows[k]; r != nil && !r.expires.IsZero() {
			delete(c.pages.rows, k)
		}
		c.pages.Unlock()
	}
	data, err := c.pages.get(k, func() (any, error) { return c.browse(q) })
	if page, ok := data.(*itemPage); err == nil && ok && (q.Kind == "latest" || q.Kind == "shelf" || q.Kind == "home-art") {
		return c.pages.withHearts(*page), nil
	}
	if page, ok := data.(*itemPage); err == nil && ok && (q.Kind == "home-resume" || q.Kind == "resume") {
		c.pages.Lock()
		for _, it := range page.Items {
			delete(c.pages.hidden, it.Id)
		}
		if q.Kind == "resume" && len(page.Items) > 0 {
			c.pages.resumeLast, c.pages.resumeOffset = page.Items[0].Id, q.Offset
			if q.Offset == 0 {
				c.pages.resumeFirst = page.Items[0].Id
			}
		}
		c.pages.Unlock()
		copyPage := *page
		copyPage.Items = append([]item(nil), page.Items...)
		c.localPositions(copyPage.Items)
		return &copyPage, nil
	}
	return data, err
}
func (p *pageCache) get(k pageKey, fetch func() (any, error)) (any, error) {
	p.Lock()
	if r := p.rows[k]; r != nil && (r.expires.IsZero() || time.Now().Before(r.expires)) {
		p.Unlock()
		<-r.done
		return r.data, r.err
	}
	if p.rows == nil {
		p.rows = make(map[pageKey]*pageResult)
	}
	if len(p.rows) >= 32 {
		var oldest pageKey
		var stamp time.Time
		for key, r := range p.rows {
			if !r.expires.IsZero() && (stamp.IsZero() || r.expires.Before(stamp)) {
				oldest, stamp = key, r.expires
			}
		}
		delete(p.rows, oldest)
	}
	r := &pageResult{done: make(chan struct{})}
	p.rows[k] = r
	p.Unlock()
	r.data, r.err = fetch()
	p.Lock()
	r.expires = time.Now().Add(30 * time.Second)
	if r.err != nil && p.rows[k] == r {
		delete(p.rows, k)
	}
	close(r.done)
	p.Unlock()
	return r.data, r.err
}

// Explicit Series+Episode forces a whole-library hierarchy scan on MG.
// Treat Series and the remaining videos as two consecutive disjoint lists.
// On the first page both offsets are always zero, so query in parallel.
func (c *client) favorites(q command) (*itemPage, error) {
	fallback := func() (*itemPage, error) { return c.query(q, "Movie,Series,Episode,Video") }
	const videoTypes = "Movie,Episode,Video"
	q.Offset = max(q.Offset, 0)
	var series, videos *itemPage
	var err, videoErr error
	video := q
	if q.Offset == 0 {
		var wg sync.WaitGroup
		wg.Go(func() { series, err = c.query(q, "Series") })
		videos, videoErr = c.query(video, videoTypes)
		wg.Wait()
	} else {
		series, err = c.query(q, "Series")
		if err == nil {
			video.Offset = max(0, q.Offset-series.TotalRecordCount)
			videos, videoErr = c.query(video, videoTypes)
		}
	}
	// Some servers ignore a type filter, pagination or TotalRecordCount.
	valid := func(p *itemPage, offset int, wantSeries bool) bool {
		if p == nil || p.TotalRecordCount < 0 || len(p.Items) != min(24, max(0, p.TotalRecordCount-offset)) {
			return false
		}
		for _, v := range p.Items {
			if wantSeries && v.Type != "Series" || !wantSeries && v.Type != "Movie" && v.Type != "Episode" && v.Type != "Video" {
				return false
			}
		}
		return true
	}
	if err != nil || videoErr != nil || !valid(series, q.Offset, true) || !valid(videos, video.Offset, false) {
		if c.ctx.Err() != nil {
			return nil, c.ctx.Err()
		}
		return fallback()
	}
	take := min(24-len(series.Items), len(videos.Items))
	series.Items = append(series.Items, videos.Items[:take]...)
	series.TotalRecordCount += videos.TotalRecordCount
	return series, nil
}

// Detect servers that accept StartIndex but silently return page one.
// Keep only IDs, including when the full list snapshot has already expired.
func (p *pageCache) repeatedResume(offset int, id string) bool {
	p.Lock()
	defer p.Unlock()
	return id != "" && (id == p.resumeFirst || offset > p.resumeOffset && id == p.resumeLast)
}
