package main

import (
	"context"
	"errors"
	"io"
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
	retried   bool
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
	w.owner, w.attempted, w.retried, w.retry = key, false, false, time.Time{}
}

func (w *episodeDownload) cancelJob(owner int64, stop bool) *episodeJob {
	w.Lock()
	defer w.Unlock()
	if owner != 0 && owner != w.owner {
		return nil
	}
	if stop {
		if s := lookup(w.owner); s != nil {
			s.update(func(m *metrics) { m.NextState = "已停止预缓存"; m.NextQuality = 0 })
		}
		w.owner = 0
		w.attempted = true
	}
	if w.current != nil {
		w.current.cancel()
		if !stop {
			w.retry = time.Now().Add(500 * time.Millisecond)
		}
	}
	return w.current
}

// Let a canceled file writer close and unlink its partial file before
// counting freed bytes. Don't wait on a slow shared metadata request.
func (w *episodeDownload) stopAndWait() {
	if j := w.cancelJob(0, true); j != nil {
		select {
		case <-j.done:
		case <-time.After(time.Second):
		}
	}
}

func (s *stream) episodeProgress(q command) string {
	if s.session.nextSeries == "" || !s.session.PreloadNext {
		return ""
	}
	w := &s.c.episode
	m := s.snapshot()
	duration := q.Duration
	if duration <= 0 {
		duration = s.session.Duration
	}
	// Compare in ticks, rounding the threshold up without overflowing.
	threshold := duration/10*7 + (duration%10*7+9)/10
	var waiting string
	switch {
	case !q.Ready || q.Seeking || m.Rejected || s.ctx.Err() != nil || q.NextID == s.session.item:
		w.cancelJob(s.session.Key, false)
		return ""
	case q.Metered || s.constrained && !q.DiskNext:
		waiting = "等待非计费网络"
	case q.Paused:
		waiting = "等待继续播放"
	case q.Constrained:
		waiting = "等待播放稳定"
	case m.Checking:
		waiting = "等待本集校验"
	case m.Selected != 0:
		waiting = "等待恢复默认线路"
	case duration <= 0:
		waiting = "等待获取时长"
	case q.Position < threshold:
		waiting = "进度到 70% 后预缓存"
	case q.Position >= duration || q.NextID == "" && !q.DiskNext:
		w.cancelJob(s.session.Key, false)
		return ""
	}
	if waiting != "" {
		w.cancelJob(s.session.Key, false)
		return waiting
	}
	w.Lock()
	defer w.Unlock()
	if w.owner != s.session.Key || w.current != nil || w.attempted || time.Now().Before(w.retry) {
		return ""
	}
	ctx, cancel := context.WithTimeout(s.ctx, 90*time.Second)
	j := &episodeJob{cancel: cancel, done: make(chan struct{})}
	w.current = j
	s.update(func(m *metrics) { m.NextState = "正在预缓存" })
	go func() {
		defer close(j.done)
		status, transient := s.downloadEpisode(ctx, q.NextID)
		w.Lock()
		defer w.Unlock()
		if w.owner == s.session.Key {
			if ctx.Err() == context.Canceled && status != "已缓存" {
				status = ""
			} else if transient && !w.retried && !w.attempted {
				// The first lookup can coincide with a burst of seek requests.
				// Allow one retry, driven by a fresh eligible progress sample.
				w.retried = true
				w.retry = time.Now().Add(3 * time.Second)
				status += "，稍后重试"
			} else {
				w.attempted = true
			}
			s.update(func(m *metrics) { m.NextState = status })
		}
		w.current = nil
		cancel()
	}()
	return ""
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
	// Older Emby builds may only advertise a direct URL and omit the
	// capability flags. Never infer a file from a transcoding manifest.
	if src.Protocol == "" && src.DirectStreamUrl != "" && !strings.Contains(strings.ToLower(src.DirectStreamUrl), ".m3u8") {
		return true
	}
	return src.embyFile() || src.SupportsDirectStream && (src.Protocol == "" || src.IsRemote ||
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

func episodeBounds(src source) (head, tailBudget int64) {
	head = episodeHead(src)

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
	return
}
func episodeTail(src source, head, tailBudget, size, indexTail int64) int64 {
	tail := size
	switch strings.ToLower(src.Container) {
	case "mkv", "webm", "matroska":
		tail = max(head, size-tailBudget)
	case "mp4", "mov", "m4v":
		if indexTail > 0 {
			tail = max(head, indexTail)
		}
	}
	return min(tail, size)
}

func episodeRetry(err error) bool {
	if err == nil || errors.Is(err, errUnauthorized) || errors.Is(err, context.Canceled) {
		return false
	}
	var status apiStatus
	if errors.As(err, &status) {
		return status == 408 || status >= 500
	}
	return true
}

func (s *stream) downloadEpisode(ctx context.Context, requested string) (string, bool) {
	c := s.c
	series := s.session.nextSeries
	route := c.network.active.Load()
	list, err := c.playlistFor(series, s.session.item)
	if err != nil || ctx.Err() != nil {
		return "选集列表加载失败", episodeRetry(err)
	}
	id := followingEpisode(list, s.session.item)
	if id == "" {
		return "没有可用的下一集", false
	}
	if requested != "" && id != requested {
		return "选集列表已变化", false
	}
	it, err := c.metadata(id)
	if err != nil || ctx.Err() != nil {
		return "获取剧集信息失败", episodeRetry(err)
	}
	if it.Id != id || it.SeriesId != "" && it.SeriesId != series || it.Type != "Episode" || it.IsMissing || it.IsVirtualItem || strings.EqualFold(it.LocationType, "Virtual") {
		return "剧集不可用", false
	}
	rows := []item{it}
	c.localPositions(rows)
	pos := it.UserData.PlaybackPositionTicks
	if rows[0].LocalPositionTicks > 0 || !it.UserData.Played && pos > 0 && (it.RunTimeTicks <= 0 || pos < it.RunTimeTicks) {
		return "已有续播进度", false
	}
	if err = c.ensureSources(ctx, &it); err != nil {
		return "获取版本失败", episodeRetry(err)
	}
	i := s.session.remembered.Version.choose(it.MediaSources)
	if i < 0 {
		return "没有可用版本", false
	}
	src := it.MediaSources[i]
	if quality := versionOf(src).Quality; quality > 0 {
		s.update(func(m *metrics) { m.NextQuality = quality })
	}
	q := command{Series: series, ID: id, Source: src.Id}
	root := s.session.dir
	dir := filepath.Join(root, videoFolder)
	match := false
	withCatalog(dir, func() {
		slot := episodeDirectory(root)
		match = episodeMatch(slot, episodeKey(c, q, src), episodeSize(src))
	})
	if match || copyEpisode(ctx, root, filepath.Join(dir, videoKey(c, q, src)+".lpvideo"), episodeKey(c, q, src), src) {
		return "已缓存", false
	}
	if ctx.Err() != nil || route != c.network.active.Load() {
		return "线路已变化", false
	}
	// MG only resolves signed direct node routes with IsPlayback enabled.
	// Never report a Start event or use this grant for the actual play.
	params := c.playParams(q)
	params["IsPlayback"] = !src.embyFile()
	g, err := c.authorizePlay(ctx, q, params)
	if err != nil || ctx.Err() != nil {
		return "获取播放地址失败", episodeRetry(err)
	}
	if g.route != route || !c.allowEpisode(g) {
		return "不支持直传", false
	}
	if g.src.Id != q.Source || (episodeSize(src) > 0 && episodeSize(g.src) > 0 && src.Size != g.src.Size) {
		return "片源已变化", false
	}
	src = g.src
	head, tailBudget := episodeBounds(src)
	if head <= 0 {
		return "片源已变化", false
	}
	d := reserveEpisode(root, episodeKey(c, q, src), head+tailBudget)
	if d.file == nil {
		return "磁盘不足或缓存被占用", false
	}
	defer d.abortEpisode()
	// Use the normal authenticated Range and version checks, but no player
	// handle, history entry, playback event, decoder or idle body connection.
	reader := &stream{c: c, ctx: ctx, original: g.target, preparing: true, episodeRead: true, start: time.Now(), policy: rangePolicy{direct: nodeRoute(src.MediaStationRoute)}}
	var index mp4Index
	transientRead := false
	read := func(lo, hi int64) bool {
		for lo < hi {
			if ctx.Err() != nil || route != c.network.active.Load() {
				return false
			}
			t, e := reader.getRange(lo, hi, false)
			if e != nil {
				transientRead = errors.Is(e, errMediaConnection)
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
		return "预缓存中断", reader.snapshot().Requests == 1 && reader.size == 0 && reader.backoffUntil.IsZero() && transientRead
	}
	size := reader.size
	tail := episodeTail(src, head, tailBudget, size, index.tail)
	if tail < size && (size-tail > tailBudget || !read(tail, size)) {
		return "索引预缓存未完成", false
	}
	if route != c.network.active.Load() || ctx.Err() != nil {
		return "片源已变化", false
	}
	if !d.commitEpisode(ctx, size, reader.tag, reader.modified) {
		return "预缓存未保存", false
	}
	// Share the usual short-lived version validation for an immediate
	// transition. A new PlaybackInfo is still required, even on this hit.
	reader.rememberValidatedVideo(videoKey(c, q, src))
	return "已缓存", false
}
