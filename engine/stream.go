package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The decoder and disk read-ahead share one sequential transfer.
type transfer struct {
	route             videoRoute
	body              io.ReadCloser
	cancel            context.CancelFunc
	at, end, expected int64
}

func (t *transfer) close() {
	if t != nil {
		t.cancel()
		t.body.Close()
	}
}

type metrics struct {
	NextQuality                                                          int    `json:",omitempty"`
	NextState                                                            string `json:",omitempty"`
	NextBytes                                                            int64  `json:",omitempty"`
	IndexPrefetch, IndexHit, Preloaded                                   bool
	Checking, Rejected                                                   bool
	Selected                                                             int
	CacheMs, WaitMs                                                      int64
	Plan                                                                 cachePlan
	Route, CacheNotice, CacheMode                                        string
	CacheLimit                                                           int64
	ProxyBytes, RouteBytes, Reused                                       int64
	DiskAhead, BufferEndMs                                               int64
	EntryMs, ConnectMs, IndexMs, IndexReadMs                             int64
	Size, Received, Unique, Cached, Requests, Redirects, InfoMs, FirstMs int64
	ReadPolicy, LastRange, LastMode, Problem                             string
}
type stream struct {
	early                               *earlyRange
	episodeRead                         bool
	largeHeader, preparing, constrained bool
	readyOnce                           sync.Once

	check             *resumeCheck
	discard           bool
	entryRoute        string
	versionRoute      *networkPair
	lane              playbackLane
	cacheKey          string
	detailKey         string
	validated         time.Time
	activeAt          time.Time
	backoffUntil      time.Time
	backoffReason     string
	ctx               context.Context
	cancel            context.CancelFunc
	mu                sync.Mutex
	statMu            sync.Mutex
	stats             metrics
	traffic           map[videoRoute]int64
	log               playLog
	modified          string
	c                 *client
	original, target  *url.URL
	until             time.Time
	tag               string
	size              int64
	cache             disk
	prefs             settings
	bitrate, sizeHint int64
	// mu serializes upstream reads. Hot disk reads never wait for the network.
	diskMu                          sync.Mutex
	cursor, limit, resolvedDuration int64
	bufferedThrough                 int64
	filling, fillFailed             bool
	abortFill                       context.CancelFunc
	bytes                           coverage
	priorReads                      coverage
	index                           mp4Index
	active, tail                    *transfer
	bounded                         bool
	policy                          rangePolicy
	pausedSince                     time.Time
	parked                          bool
	tailBoundary                    int64
	resume                          bool
	scratch                         [128 * 1024]byte
	start                           time.Time
	closed, sealed                  bool
	terminal                        error
	session                         playback
}

func (s *stream) snapshot() metrics {
	s.statMu.Lock()
	defer s.statMu.Unlock()
	m := s.stats
	if !s.activeAt.IsZero() {
		m.WaitMs = time.Since(s.activeAt).Milliseconds()
	}
	return m
}
func (s *stream) update(f func(*metrics)) { s.statMu.Lock(); defer s.statMu.Unlock(); f(&s.stats) }

// Stop fetching before taking the final counters. A slow progress endpoint
// must not allow another window of prefetch after a user has pressed Stop.
func (s *stream) finish() metrics {
	s.cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	// Release the file before waiting for serialized progress reports.
	if !s.sealed {
		s.sealed = true
		s.cancelIndex()
		s.active.close()
		s.tail.close()
		s.active, s.tail = nil, nil
		s.lane.close()
		s.diskMu.Lock()
		if s.discard && s.cache.store != nil {
			s.cache.store.saved = false
		} else {
			s.cache.persist(s.size, s.tag, s.modified)
			s.rememberVersion()
		}
		s.cache.close()
		s.diskMu.Unlock()
	}
	return s.snapshot()
}
func (s *stream) close() {
	s.finish()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	s.session.cleanup()
	if s.cache.store != nil {
		if v, e := readSettings(); e == nil && v.videoLimit() != s.prefs.videoLimit() {
			v.trim(filepath.Dir(s.cache.store.dir))
		}
	}
}

// Only wait for a local commit on the same key, never for remote Stopped.
func retireCancelled(key string) {
	live.Range(func(_, value any) bool {
		s := value.(*stream)
		if s.cacheKey == key && s.ctx.Err() != nil {
			s.finish()
		}
		return true
	})
}

func (s *stream) readAt(dst []byte, off int64) (int, error) {
	if off < 0 || len(dst) == 0 {
		return 0, errors.New("读取参数不正确")
	}
	s.diskMu.Lock()
	if s.ctx.Err() != nil {
		s.diskMu.Unlock()
		return 0, context.Canceled
	}
	if s.size > 0 && off >= s.size {
		s.diskMu.Unlock()
		return 0, nil
	}
	if off != s.cursor {
		s.limit = 0
		s.fillFailed = false
		if s.abortFill != nil {
			s.abortFill()
		}
	}
	n, err := s.readCache(off, dst)
	if n > 0 {
		s.cursor = off + int64(n)
	}
	s.diskMu.Unlock()
	if n > 0 || err != nil {
		s.update(func(m *metrics) { m.Cached += int64(n) })
		return n, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.ctx.Err() != nil {
		return 0, context.Canceled
	}
	if s.terminal != nil {
		return 0, s.terminal
	}
	// A fill may have completed while we were waiting for the network lock.
	s.diskMu.Lock()
	n, err = s.readCache(off, dst)
	s.diskMu.Unlock()
	if n > 0 {
		s.update(func(m *metrics) { m.Cached += int64(n) })
	} else if err == nil {
		n, err = s.fetch(dst, off, false)
	}
	if n > 0 {
		s.diskMu.Lock()
		s.cursor = off + int64(n)
		s.diskMu.Unlock()
	}
	if err != nil && s.ctx.Err() == nil {
		s.terminal = err
		s.update(func(m *metrics) { m.Problem = err.Error() })
	}
	return n, err
}

// Stream until EOF unless we know where the next cached extent starts.
// Short responses are allowed. Retry only from the first missing byte.
func (s *stream) fetchOnce(dst []byte, off int64, filling bool) (int, error) {
	// Allow a tail-index lookup without replacing the header/body connection.
	slot := &s.active
	isTail := s.size > 0 && off > 0 && (s.size-off <= 8*mib || s.index.atTail(off))
	// Small movies can fit entirely inside the "tail" band. An in-flight
	// header may already cover an early resume. Use that socket up to its
	// boundary instead of asking the proxy to fetch the same bytes twice.
	if isTail && (s.active == nil || off < s.active.at || off >= s.active.end || off-s.active.at > page && (s.active.end > 4*mib || off-s.active.at > mib)) {
		slot = &s.tail
	}
	var failures int
	for {
		if filling && s.fillLimit(off, nil) == 0 {
			return 0, context.Canceled
		}
		if err := s.ctx.Err(); err != nil {
			return 0, err
		}
		t := *slot
		keepAhead := int64(page)
		if t != nil && t.end <= 4*mib {
			keepAhead = mib
		}
		if t == nil || off < t.at || off >= t.end || off-t.at > keepAhead {
			if slot == &s.active && (t != nil || off != s.policy.next) {
				s.policy.run = 0
			}
			t.close()
			*slot = nil
			end := s.size
			if end == 0 && s.resume {
				end = mib
			} // a short header before the resume seek
			if s.size > 0 {
				// Once the decoder has found moov, do not also fetch it as
				// part of a later body window after a seek or cache eviction.
				if off < s.index.start {
					end = min(end, s.index.start)
				}
				s.diskMu.Lock()
				end = s.cache.gap(off, end, s.size)
				s.diskMu.Unlock()
				if end <= off {
					return 0, context.Canceled
				}
			}
			began := time.Now()
			next, err := s.getRange(off, end, filling)
			if err != nil {
				return 0, err
			}
			if s.index.atTail(off) && s.index.began.IsZero() && s.index.end == 0 {
				s.index.began = began
			}
			if slot == &s.tail && (s.tailBoundary == 0 || off < s.tailBoundary) {
				s.tailBoundary = off
			}
			if isTail {
				s.update(func(m *metrics) {
					if m.IndexMs == 0 {
						m.IndexMs = max(int64(1), time.Since(began).Milliseconds())
					}
				})
			}
			t = next
			*slot = t
		}
		// A seek within the current buffer may advance over a small gap.
		// Save those bytes as well; never read from offset 0 just to skip.
		from := t.at
		readEnd := t.end
		// A separate tail lookup may have filled the end of an open stream.
		if slot == &s.active && s.tailBoundary > from {
			readEnd = min(readEnd, s.tailBoundary)
		}
		buf := s.scratch[:min(int64(len(s.scratch)), readEnd-from)]
		if filling {
			// Stop reading at the budget, leaving this Range open for the
			// next decoder read or refill. No timer runs while it is parked.
			limit := s.fillLimit(off, t.cancel)
			if limit == 0 {
				return 0, context.Canceled
			}
			buf = buf[:min(int64(len(buf)), limit-from)]
		}
		timer := time.AfterFunc(20*time.Second, t.cancel)
		var n int
		var err error
		if batch := s.index.batch(from, len(buf)); batch > 0 {
			n, err = io.ReadAtLeast(t.body, buf[:min(int64(len(buf)), s.index.end-from)], batch)
		} else {
			n, err = t.body.Read(buf)
		}
		timer.Stop()
		if filling {
			s.endFillIO()
		}
		t.at += int64(n)
		if err != nil || n == 0 || t.at >= readEnd {
			if slot == &s.active {
				if t.at == t.expected {
					s.policy.next = t.at
					s.policy.run = min(5, s.policy.run+1)
				} else {
					s.policy.run = 0
				}
			}
			t.close()
			*slot = nil
		}
		if n == 0 {
			if failures >= 1 {
				return 0, errors.New("节点提前结束响应，已停止重试")
			}
			failures++
			continue
		}
		unique := s.bytes.add(from, t.at)
		s.index.observe(from, s.size, buf[:n])
		complete := s.index.completed(s.bytes)
		s.accountDownload(t.route, int64(n), unique, complete)
		s.diskMu.Lock()
		e := s.cache.put(from, s.size, buf[:n])
		if s.cache.stage != nil {
			s.limit = min(s.limit, s.cursor+s.cache.stage.budget)
		}
		if e != nil {
			if errors.Is(e, errNoCacheRoom) {
				s.freezeWrites()
			} else {
				s.toMemory()
			}
			e = s.cache.put(from, s.size, buf[:n])
		}
		if e == nil && !filling && !s.resume && from < 64*1024 && s.index.tail > 0 {
			s.startIndex()
		}
		s.diskMu.Unlock()
		if e != nil {
			return 0, errors.New("临时缓存写入失败，请检查磁盘空间")
		}
		if off < t.at {
			if filling {
				return int(t.at - off), nil
			}
			return copy(dst, buf[off-from:n]), nil
		}
	}
}

func redirectAge(h http.Header) time.Duration {
	var age time.Duration
	for _, v := range strings.Split(strings.ToLower(h.Get("Cache-Control")), ",") {
		k, n, _ := strings.Cut(strings.TrimSpace(v), "=")
		switch k {
		case "no-store", "no-cache":
			return 0
		case "max-age":
			seconds, _ := strconv.ParseInt(strings.Trim(n, " \""), 10, 32)
			age = time.Duration(max(int64(0), seconds-5)) * time.Second
		}
	}
	return min(age, 30*time.Minute)
}

var errMediaConnection = errors.New("无法连接播放节点或等候响应超时")

func (s *stream) getRange(start, end int64, filling bool) (*transfer, error) {
	if s.preparing && !s.episodeRead && (start != 0 || s.snapshot().Requests != 0) {
		return nil, context.Canceled
	}
	if time.Now().Before(s.backoffUntil) {
		return nil, s.backoffError()
	}
	target := s.original
	usedCache := s.target != nil && time.Now().Before(s.until)
	if usedCache {
		target = s.target
	} else {
		s.entryRoute = ""
	}
	var ttl time.Duration
	limit := end
	kind := s.policy.initial(target)
	for hops := 0; hops <= 5; hops++ {
		if s.episodeRead && (limit <= start || s.snapshot().Requests >= 6) {
			return nil, context.Canceled
		}
		rangeHeader, end, open := s.rangeRequest(start, limit, kind)
		parent := s.lane.ctx
		if parent == nil {
			parent = s.ctx
		}
		pairAtRequest := s.c.network.active.Load()
		if s.lane.current != nil {
			parent = context.WithValue(parent, mediaPairKey{}, s.lane.current)
		}
		ctx, cancel := context.WithCancel(parent)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
		if err != nil {
			cancel()
			return nil, errors.New("无效的播放地址")
		}
		s.setRangeHeaders(req, rangeHeader, hops == 0 && !usedCache && s.c.isAPI(target))
		beganRequest := time.Now()
		s.update(func(m *metrics) { m.LastRange = rangeHeader; s.activeAt = beganRequest })
		if s.size == 0 {
			began := time.Now()
			req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
				GotConn: func(httptrace.GotConnInfo) {
					s.update(func(m *metrics) { m.ConnectMs = time.Since(began).Milliseconds() })
				},
			}))
		}
		var used videoRoute
		req = req.WithContext(context.WithValue(req.Context(), usedLaneKey{}, &used))
		var resp *http.Response
		reusedIndex := false
		if p := s.early; p != nil {
			s.early = nil
			if p.timer.Stop() && p.target == target.String() && p.header == rangeHeader && p.pair == pairAtRequest && !filling {
				select {
				case result, ok := <-p.result:
					if ok && result.err == nil {
						resp, used = result.resp, result.used
						cancel()
						cancel = p.cancel
						reusedIndex = true
					}
				case <-ctx.Done():
				}
			}
			if resp == nil {
				p.cancel()
			}
		}
		if resp == nil {
			if filling && s.fillLimit(start, cancel) == 0 {
				cancel()
				s.update(func(m *metrics) { s.activeAt = time.Time{} })
				return nil, context.Canceled
			}
			s.update(func(m *metrics) { m.Requests++ })
			resp, err = s.c.http.Do(mediaRequest(req))
			if filling {
				s.endFillIO()
			}
		}
		s.update(func(m *metrics) { s.activeAt = time.Time{} })
		if err != nil {
			cancel()
			return nil, errMediaConnection
		}
		closeResp := func() { cancel(); resp.Body.Close() }
		if resp.StatusCode >= 301 && resp.StatusCode <= 308 && resp.StatusCode != 304 {
			if s.preparing {
				loc, e := resp.Location()
				if !s.episodeRead || e != nil || !allowedTarget(target, loc) {
					closeResp()
					return nil, errors.New("预加载不跟随未知的重定向")
				}
			}
			if used.Edge != "" {
				s.entryRoute = used.label()
			}
			loc, err := resp.Location()
			age := redirectAge(resp.Header)
			if hops == 0 {
				ttl = age
			} else {
				ttl = min(ttl, age)
			}
			closeResp()
			if err != nil || !mediaTarget(loc) {
				return nil, errors.New("播放跳转缺少有效的 HTTP 或 HTTPS 地址")
			}
			kind = s.policy.redirected(loc, resp.Header, kind)
			target = loc
			s.update(func(m *metrics) {
				m.Redirects++
				if s.size == 0 {
					m.EntryMs = time.Since(s.start).Milliseconds()
				}
			})
			continue
		}
		if resp.StatusCode == http.StatusServiceUnavailable && resp.Header.Get("X-MediaStation-Backoff") != "" {
			closeResp()
			s.quotaWait(resp.Header)
			return nil, s.backoffError()
		}
		if usedCache && (resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode == 410) {
			closeResp()
			s.target = nil
			s.resetRange()
			return s.getRange(start, limit, filling)
		}
		if (open || !s.bounded && end-start > 32*mib) && (resp.StatusCode == 400 || resp.StatusCode == 416 && (resp.Header.Get("Content-Range") == "" || strings.HasPrefix(resp.Header.Get("Content-Range"), "bytes */")) || resp.StatusCode == 501) {
			closeResp()
			s.bounded = true
			return s.getRange(start, limit, filling)
		}
		if resp.StatusCode != 206 {
			closeResp()
			if resp.StatusCode == 200 {
				return nil, errors.New("节点未按 Range 返回 206，已停止以免整片重传")
			}
			return nil, fmt.Errorf("播放节点 HTTP %d", resp.StatusCode)
		}
		var a, b, total int64
		cr := resp.Header.Get("Content-Range")
		_, err = fmt.Sscanf(cr, "bytes %d-%d/%d", &a, &b, &total)
		if err != nil || a != start || b < a || end > 0 && b >= end || total <= b || total > 1<<55 || cr != fmt.Sprintf("bytes %d-%d/%d", a, b, total) || (resp.ContentLength >= 0 && resp.ContentLength != b-a+1) {
			closeResp()
			return nil, errors.New("节点返回的字节范围或长度不匹配")
		}
		// A direct signed URL may reveal storage for the first time on 206.
		// Use the bytes already arriving; never add a HEAD or re-probe.
		if actual := storageHeader(resp.Header); !kind.legacy() && actual != storageUnknown {
			kind = actual
		}
		if s.policy.kind != kind {
			s.policy.run = 0
		}
		s.policy.kind, s.policy.destination = kind, target.String()
		expected := s.rangeEnd(start, limit, kind)
		if expected == 0 {
			expected = total
		}
		if end > 0 {
			expected = min(end, expected)
		}
		expected = min(expected, total)
		tag := resp.Header.Get("ETag")
		exact := s.check != nil && s.check.prefix != nil && start == 0
		tagChanged := (exact || s.tag != "") && s.tag != tag
		modifiedChanged := (exact || s.modified != "") && s.modified != resp.Header.Get("Last-Modified")
		if s.size != 0 && (s.size != total || tagChanged || modifiedChanged) {
			closeResp()
			return nil, errVersionChanged
		}
		// A matching 206 from the same route revalidates the cached version.
		// Local reads do not extend its lifetime.
		if s.lane.current == nil && pairAtRequest == s.c.network.active.Load() {
			s.validated = time.Now()
			s.versionRoute = pairAtRequest
		} else {
			s.versionRoute = nil
		}
		if s.size == 0 {
			s.tag = tag
			s.modified = resp.Header.Get("Last-Modified")
			s.diskMu.Lock()
			s.size = total
			if s.prefs.Speed > 0 {
				plan := s.cache.fit(s.prefs.plan(total, s.session.Duration, s.bitrate))
				s.cache.configure(plan.Bytes, total)
				s.update(func(m *metrics) { m.Plan = plan })
			}
			s.diskMu.Unlock()
		}
		if s.lane.current == nil && s.c.network.active.Load().plain() && (kind == storageUnknown || kind.adaptive()) {
			s.c.node.remember(s.c.root, target)
		}
		destination := origin(target)
		s.c.lastMedia.Store(&destination)
		if hops > 0 && ttl > 0 {
			s.target = target
			s.until = time.Now().Add(ttl)
		}
		s.update(func(m *metrics) {
			m.IndexHit = m.IndexHit || reusedIndex
			m.Size = total
			m.ReadPolicy = s.describeRange(kind)
			if s.c.root.Scheme == "https" && target.Scheme == "http" {
				m.ReadPolicy += " · HTTP 明文"
			}
			m.LastMode = resp.Header.Get("X-MediaStation-Range-Mode")
		})
		if used.Edge == "" {
			used.Entry = s.entryRoute
		}
		return &transfer{route: used, body: resp.Body, at: a, end: min(expected, b+1), expected: expected, cancel: cancel}, nil
	}
	return nil, errors.New("播放重定向次数过多")
}
