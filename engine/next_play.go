package main

import (
	"context"
	"sync"
	"time"
)

// Separate from the read-only episode metadata slot. Only an opted-in
// automatic transition can take a prepared session. Never expose its key
// or send player events until the old episode really ends.
type nextPlayback struct {
	sync.Mutex
	job *nextJob
}
type nextJob struct {
	owner              int64
	id, source, series string
	version            string
	prefs              settings
	route              *networkPair
	cancel             context.CancelFunc
	done               chan struct{}
	stream             *stream
	timer              *time.Timer
}

func (c *client) canPrepare(g playGrant) bool {
	if g.target == nil || g.src.RequiresOpening || g.src.IsInfiniteStream {
		return false
	}
	kind := nodeRoute(g.src.MediaStationRoute)
	if k := legacyStorage(g.target); k.legacy() {
		kind = k
	}
	return kind == storageLocal || kind == legacyLocal || kind == storageUnknown && g.src.embyFile() && c.isAPI(g.target)
}

func (w *nextSlot) candidate(id, series string, localNode bool) (item, bool) {
	w.Lock()
	defer w.Unlock()
	if w.item == nil || w.id != id || w.item.Id != id || w.item.SeriesId != series || time.Now().After(w.expires) ||
		len(w.item.MediaSources) != 1 || w.item.MediaSources[0].Id == "" || w.item.UserData.PlaybackPositionTicks > 0 {
		return item{}, false
	}
	it := *w.item
	src := it.MediaSources[0]
	// MG marks STRM sources remote in details. Only consider those after
	// playing a confirmed local node. canPrepare rechecks the new grant.
	if src.IsInfiniteStream || src.RequiresOpening || nodeRoute(src.MediaStationRoute) == storageCloud {
		return item{}, false
	}
	return it, src.embyFile() || nodeRoute(src.MediaStationRoute) == storageLocal || localNode && src.SupportsDirectStream
}

func (s *stream) prepareNext(q command) bool {
	c := s.c
	if s.session.nextSeries != "" || !s.session.PreloadNext || q.Constrained || q.Metered || q.ID == "" || q.ID == s.session.item || q.LoginID == 0 ||
		q.Series == "" || s.session.series != seriesID(c, q.Series) || s.ctx.Err() != nil || c.ctx.Err() != nil || c.loginID != q.LoginID {
		return false
	}
	m := s.snapshot()
	if m.Checking || m.Rejected || m.Selected != 0 {
		return false
	}
	it, ok := c.next.candidate(q.ID, q.Series, s.session.localNode)
	if !ok {
		return false
	}
	src := it.MediaSources[0]
	w := &c.upcoming
	w.Lock()
	defer w.Unlock()
	if w.job != nil || s.ctx.Err() != nil {
		return false
	}
	parent, cancel := context.WithCancel(c.ctx)
	j := &nextJob{owner: s.session.Key, id: q.ID, series: q.Series, source: src.Id, version: videoKey(c, q, src), prefs: s.prefs,
		route: c.network.active.Load(), cancel: cancel, done: make(chan struct{})}
	w.job = j
	expire := func() {
		w.Lock()
		defer w.Unlock()
		if w.job == j {
			w.job = nil
			j.discard()
		}
	}
	j.timer = time.AfterFunc(12*time.Second, expire)
	context.AfterFunc(parent, expire)
	go func() {
		defer close(j.done)
		dir, err := j.prefs.directory()
		if err != nil {
			return
		}
		next := command{ID: it.Id, Series: q.Series, Source: src.Id, Duration: it.RunTimeTicks, Chapters: playbackChapters(src, it.Chapters)}
		st, err := c.openPlayback(parent, next, j.prefs, dir, true)
		if err != nil {
			return
		}
		if (!st.session.QuickStart && !st.session.LocalStart) || parent.Err() != nil || j.route != c.network.active.Load() {
			st.close()
			return
		}
		j.stream = st
	}()
	return true
}

func (j *nextJob) discard() {
	j.timer.Stop()
	j.cancel()
	go func() {
		<-j.done
		if j.stream != nil {
			j.stream.close()
		}
	}()
}

func (w *nextPlayback) drop(owner int64) {
	w.Lock()
	defer w.Unlock()
	if j := w.job; j != nil && (owner == 0 || j.owner == owner) {
		w.job = nil
		j.discard()
	}
}

func (c *client) takeNext(q command, prefs settings) *playback {
	w := &c.upcoming
	w.Lock()
	j := w.job
	w.job = nil
	w.Unlock()
	if j == nil {
		return nil
	}
	if !q.AutoAdvance || q.ID != j.id || q.Source != j.source || q.Series != j.series || q.Position != 0 || q.LoginID != c.loginID ||
		q.Audio != nil || q.Subtitle != nil || q.Constrained || q.Metered || j.prefs != prefs || j.route != c.network.active.Load() {
		j.discard()
		return nil
	}
	select {
	case <-j.done:
	case <-c.ctx.Done():
		j.discard()
		return nil
	case <-time.After(300 * time.Millisecond):
		j.discard()
		return nil
	}
	s := j.stream
	if !j.timer.Stop() || s == nil || s.ctx.Err() != nil || j.route != c.network.active.Load() {
		j.discard()
		return nil
	}
	if src, ok := c.lastDetail.version(q.ID, q.Source); !ok || videoKey(c, q, src) != j.version || src.Size > 0 && src.Size != s.size {
		j.discard()
		return nil
	}
	s.preparing = false
	s.log = newPlayLog(c, q, j.source)
	s.session.Preloaded = true
	s.session.mirrorID = q.MirrorID
	s.stats.Preloaded = true
	// Closing the adopted stream also releases the temporary parent context.
	oldCancel := s.cancel
	s.cancel = func() { oldCancel(); j.cancel() }
	p := s.publish()
	return &p
}
