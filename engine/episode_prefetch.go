package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The foreground playback owns the only writer. Sampling progress is cheap:
// list lookup, metadata, network reads and fsync all happen on the worker.
type episodeDownload struct {
	sync.Mutex
	owner     int64
	current   *episodeJob
	attempted bool
	retry     time.Time
}
type episodeJob struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (w *episodeDownload) foreground(key int64) {
	w.Lock()
	defer w.Unlock()
	if w.current != nil {
		w.current.cancel()
	}
	w.owner, w.attempted, w.retry = key, false, time.Time{}
}

func (w *episodeDownload) cancelJob(owner int64, stop bool) {
	w.Lock()
	defer w.Unlock()
	if owner != 0 && owner != w.owner {
		return
	}
	if stop {
		w.attempted = true
	}
	if w.current != nil {
		w.current.cancel()
		if !stop {
			w.retry = time.Now().Add(3 * time.Second)
		}
	}
}

func (s *stream) episodeProgress(q command) {
	if s.session.nextSeries == "" || !s.session.PreloadNext {
		return
	}
	w := &s.c.episode
	m := s.snapshot()
	duration := q.Duration
	if duration <= 0 {
		duration = s.session.Duration
	}
	// Compare in ticks, rounding the threshold up without overflowing.
	threshold := duration/10*7 + (duration%10*7+9)/10
	if !q.Ready || q.Paused || q.Seeking || q.Constrained || q.Metered || m.Selected != 0 || m.Checking || m.Rejected || q.NextID == "" ||
		q.NextID == s.session.item || duration <= 0 || q.Position < threshold || q.Position >= duration || s.ctx.Err() != nil {
		w.cancelJob(s.session.Key, false)
		return
	}
	w.Lock()
	defer w.Unlock()
	if w.owner != s.session.Key || w.current != nil || w.attempted || time.Now().Before(w.retry) {
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, 90*time.Second)
	j := &episodeJob{cancel: cancel, done: make(chan struct{})}
	w.current = j
	s.update(func(m *metrics) { m.NextState = "正在预缓存" })
	go func() {
		defer close(j.done)
		status := s.downloadEpisode(ctx, q.NextID)
		w.Lock()
		defer w.Unlock()
		if w.owner == s.session.Key {
			if ctx.Err() == context.Canceled && status != "已缓存" {
				status = ""
			} else {
				w.attempted = true
			}
			s.update(func(m *metrics) { m.NextState = status })
		}
		w.current = nil
		cancel()
	}()
}

// Match the playable playlist, including normal season boundaries. Alternate
// rows of the same episode and the transition out of Specials are excluded.
func followingEpisode(rows []episodeRef, id string) string {
	var cur *episodeRef
	for i := range rows {
		e := &rows[i]
		if cur == nil {
			if e.Id == id {
				cur = e
			}
			continue
		}
		if cur.ParentIndexNumber == 0 && e.ParentIndexNumber != 0 {
			break
		}
		if e.ParentIndexNumber > cur.ParentIndexNumber || e.ParentIndexNumber == cur.ParentIndexNumber && e.IndexNumber > cur.IndexNumber {
			return e.Id
		}
	}
	return ""
}

const maxEpisodeHead = 32 * mib
const maxEpisodeTail = 16 * mib

func episodeHead(src source) int64 {
	// Eight seconds at the larger of declared and average bitrate. One byte
	// per bit/s represents eight seconds. Round up to a whole MiB.
	n := min(src.Bitrate, int64(maxEpisodeHead))
	if src.RunTimeTicks > 0 && episodeSize(src) > 0 {
		n = max(n, int64(min(float64(maxEpisodeHead), float64(src.Size)*8e7/float64(src.RunTimeTicks))))
	}
	if n <= 0 {
		n = 12 * mib
	}
	return max(8*mib, (n+mib-1)/mib*mib)
}

// A small size on MG may be the STRM pointer, not the stream length.
// Keep the original metadata in the cache identity. Verify real bytes via 206.
func episodeSize(src source) int64 {
	if src.Size < mib && (src.IsRemote || strings.EqualFold(src.Protocol, "http")) {
		return 0
	}
	return src.Size
}

// A remote source may be an MG STRM pointer, a signed node or an
// ordinary Emby HTTP source. Only consider directly streamable files.
func (src source) episodeDirect() bool {
	if src.RequiresOpening || src.IsInfiniteStream {
		return false
	}
	if nodeRoute(src.MediaStationRoute) != storageUnknown {
		return true
	}
	return src.embyFile() || src.SupportsDirectStream && (src.IsRemote ||
		strings.EqualFold(src.Protocol, "http") || strings.EqualFold(src.Protocol, "https"))
}

func (c *client) allowEpisode(g playGrant) bool {
	if !g.src.episodeDirect() || !mediaTarget(g.target) {
		return false
	}
	// An external path must come from this PlaybackInfo, never from a
	// stale metadata URL. No Emby credentials follow a cross-origin hop.
	return c.isAPI(g.target) || legacyStorage(g.target).legacy() ||
		nodeRoute(g.src.MediaStationRoute) != storageUnknown ||
		g.src.DirectStreamUrl != "" && allowedTarget(c.root, g.target)
}

func (s *stream) downloadEpisode(ctx context.Context, id string) string {
	const skip = "已跳过"
	c := s.c
	series := s.session.nextSeries
	route := c.network.active.Load()
	list, err := c.episodeList(series)
	if err != nil || ctx.Err() != nil || followingEpisode(list.([]episodeRef), s.session.item) != id {
		return skip
	}
	it, err := c.metadata(id)
	if err != nil || ctx.Err() != nil || it.Id != id || it.SeriesId != series || it.Type != "Episode" || it.IsMissing || it.IsVirtualItem || strings.EqualFold(it.LocationType, "Virtual") ||
		len(it.MediaSources) != 1 || it.UserData.PlaybackPositionTicks > 0 {
		return skip
	}
	rows := []item{it}
	c.localPositions(rows)
	if rows[0].LocalPositionTicks > 0 {
		return skip
	}
	src := it.MediaSources[0]
	if src.Id == "" || !src.episodeDirect() {
		return skip
	}
	q := command{Series: series, ID: id, Source: src.Id}
	root := s.session.dir
	dir := filepath.Join(root, videoFolder)
	if _, err := os.Lstat(filepath.Join(dir, videoKey(c, q, src)+".lpvideo")); err == nil {
		return "已有播放缓存"
	}
	match := false
	withCatalog(dir, func() { match = episodeMatch(dir, episodeKey(c, q, src), episodeSize(src)) })
	if match {
		return "已缓存"
	}
	if ctx.Err() != nil || route != c.network.active.Load() {
		return skip
	}
	// MG only resolves signed direct node routes with IsPlayback enabled.
	// Never report a Start event or use this grant for the actual play.
	params := c.playParams(q)
	params["IsPlayback"] = !src.embyFile()
	g, err := c.authorizePlay(ctx, q, params)
	if err != nil || ctx.Err() != nil || g.route != route || !c.allowEpisode(g) || g.src.Id != q.Source || (episodeSize(src) > 0 && episodeSize(g.src) > 0 && src.Size != g.src.Size) {
		return skip
	}
	src = g.src
	head := episodeHead(src)
	tailBudget := int64(0)
	container := strings.ToLower(src.Container)
	switch container {
	case "mkv", "webm", "matroska":
		tailBudget = 2 * mib
	case "mp4", "mov", "m4v":
		tailBudget = maxEpisodeTail
	}
	if episodeSize(src) > 0 && src.Size <= 1<<55 {
		head = min(head, src.Size)
		tailBudget = min(tailBudget, src.Size-head)
	}
	if head <= 0 {
		return skip
	}
	d := reserveEpisode(root, episodeKey(c, q, src), s.prefs, head+tailBudget)
	if d.file == nil {
		return "磁盘空间不足或缓存占用"
	}
	defer d.abortEpisode()
	// Use the normal authenticated Range and version checks, but no player
	// handle, history entry, playback event, decoder or idle body connection.
	reader := &stream{c: c, ctx: ctx, original: g.target, preparing: true, episodeRead: true, start: time.Now(), policy: rangePolicy{direct: nodeRoute(src.MediaStationRoute)}}
	var index mp4Index
	read := func(lo, hi int64) bool {
		for lo < hi {
			if ctx.Err() != nil || route != c.network.active.Load() {
				return false
			}
			t, e := reader.getRange(lo, hi, false)
			if e != nil {
				return false
			}
			if episodeSize(src) > 0 && reader.size != src.Size {
				t.close()
				return false
			}
			hi = min(hi, reader.size)
			for lo < t.end {
				buf := reader.scratch[:min(int64(len(reader.scratch)), t.end-lo)]
				n, e := io.ReadFull(t.body, buf)
				if n > 0 {
					s.update(func(m *metrics) {
						s.recordTraffic(t.route, int64(n))
						m.NextBytes += int64(n)
					})
				}
				if e != nil || n == 0 || ctx.Err() != nil || route != c.network.active.Load() {
					t.close()
					return false
				}
				if e = d.put(lo, reader.size, buf[:n]); e != nil {
					t.close()
					return false
				}
				index.observe(lo, reader.size, buf[:n])
				lo += int64(n)
			}
			t.close()
		}
		return true
	}
	if !read(0, head) {
		return "预缓存中断"
	}
	size := reader.size
	tail := size
	switch container {
	case "mkv", "webm", "matroska":
		tail = max(head, size-tailBudget)
	case "mp4", "mov", "m4v":
		if index.tail > 0 {
			tail = max(head, index.tail)
		}
	}
	if tail < size && (size-tail > tailBudget || !read(tail, size)) {
		return "索引预缓存未完成"
	}
	if route != c.network.active.Load() || ctx.Err() != nil {
		return skip
	}
	if !d.commitEpisode(ctx, size, reader.tag, reader.modified) {
		return "预缓存未保存"
	}
	// Share the usual short-lived version validation for an immediate
	// transition. A new PlaybackInfo is still required, even on this hit.
	reader.rememberValidatedVideo(videoKey(c, q, src))
	return "已缓存"
}
