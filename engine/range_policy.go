package main

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type storageKind uint8

const (
	storageUnknown storageKind = iota
	storageLocal
	storageCloud
	storageFull
	legacyLocal
	legacyCloud
)

func nodeRoute(route string) storageKind {
	switch strings.ToLower(strings.TrimSpace(route)) {
	case "primary", "stream-node-primary", "stream-node-primary-failover", "local-direct", "strm-local-direct":
		return storageLocal
	case "secondary", "stream-node-secondary", "stream-node-secondary-failover":
		return storageCloud
	}
	return storageUnknown
}

// Use the selected node's response first. A panel route is a hint, never an
// access decision. No inference from the API hostname, proxy, port parity or
// query parameters such as server=1 (the legacy router uses it for both).
func storageHeader(h http.Header) storageKind {
	switch strings.ToLower(strings.TrimSpace(h.Get("X-MediaStation-Storage"))) {
	case "local":
		return storageLocal
	case "cloud":
		if strings.EqualFold(h.Get("X-MediaStation-VFS-Cache"), "full") {
			return storageFull
		}
		return storageCloud
	}
	return nodeRoute(h.Get("X-MediaStation-Playback-Path"))
}

// Only the legacy router emits this explicit routing parameter. It cannot
// alter authorization, redirect targets, the proxy, or the user's login.
func legacyStorage(u *url.URL) storageKind {
	if u == nil || !strings.Contains(u.RawQuery, "lp_route=") {
		return storageUnknown
	}
	values := u.Query()["lp_route"]
	if len(values) != 1 {
		return storageUnknown
	}
	switch values[0] {
	case "legacy-local":
		return legacyLocal
	case "legacy-cloud":
		return legacyCloud
	}
	return storageUnknown
}
func (k storageKind) legacy() bool { return k == legacyCloud || k == legacyLocal }
func (k storageKind) adaptive() bool {
	return k == storageLocal || k == legacyLocal
}

type rangePolicy struct {
	kind        storageKind
	direct      storageKind
	destination string
	run         int
	next        int64
}

func (p *rangePolicy) initial(u *url.URL) storageKind {
	if k := legacyStorage(u); k.legacy() {
		return k
	}
	if p.destination != "" && p.destination == u.String() {
		return p.kind
	}
	return p.direct
}

func (p *rangePolicy) redirected(u *url.URL, h http.Header, current storageKind) storageKind {
	if k := legacyStorage(u); k.legacy() {
		return k
	}
	if current.legacy() {
		return current
	}
	hint := storageHeader(h)
	same := p.destination != "" && p.destination == u.String()
	if same && (hint == storageUnknown || hint == storageCloud && p.kind == storageFull && h.Get("X-MediaStation-Storage") == "") {
		return p.kind
	}
	if hint != storageUnknown {
		return hint
	}
	return current
}

const maxSmartRange int64 = 512 * mib

// Start a fresh region conservatively, then size a fully sequential request
// for about 1/96 of a movie or one minute of media, whichever is larger.
// Range size is a ceiling, not a download target. The fill limit, existing
// cache extents, MP4 index, pause and cancellation keep their own boundaries.
func (s *stream) smartWindow(run int) int64 {
	base := int64(8 * mib)
	if d := s.session.Duration; d >= 10_000_000 {
		n := min(float64(64*mib), float64(s.size)*120_000_000/float64(d))
		base = max(4, (int64(n)+mib-1)/mib) * mib
	} else if s.bitrate > 0 {
		base = max(4*mib, min(s.bitrate, 64*mib)*3/2)
	}
	if s.size < 2<<30 {
		return max(base, min(32*mib, base<<min(3, max(0, run-1))))
	}
	// A new seek must not inherit a large request from a stale offset.
	if run <= 0 {
		return min(8*mib, base)
	}
	if s.size < 8<<30 && run <= 3 {
		return max(base, min(32*mib, base<<min(3, run-1)))
	}
	minute := base * 5
	chunk := max(s.size/96, minute)
	steady := min(maxSmartRange, ((chunk+32*mib-1)/(32*mib))*(32*mib))
	step := []int64{8, 16, 64, 128, 256, 512}
	if s.size < 8<<30 {
		steady = min(128*mib, steady)
	}
	return min(steady, step[min(run, len(step)-1)]*mib)
}

// Wait for the first 206 to identify unmarked storage. Emby's "File" can
// also be a remote mount, so only confirmed local nodes use the smart ramp.
func (s *stream) rangeEnd(start, end int64, kind storageKind) int64 {
	if s.episodeRead {
		return end
	}
	var window int64
	switch {
	case s.size == 0 && (kind == storageUnknown || kind.adaptive()):
		window = mib
		if !s.resume && strings.EqualFold(s.session.Container, "mkv") {
			window = 4 * mib
			if s.largeHeader {
				window = 8 * mib
			}
		}
	case kind.adaptive():
		// Only completed adjacent responses grow the next local window.
		run := s.policy.run
		if start != s.policy.next || kind != s.policy.kind {
			run = 0
		}
		if s.resume && start < 4*mib {
			window = mib
		} else {
			window = s.smartWindow(run)
			if start < 2*mib {
				window = min(window, 8*mib)
			}
		}
	case kind == storageFull:
		window = 128 * mib
	default:
		// Both cloud and unmarked playback stay bounded after a seek.
		// A small STRM file size is not a video size.
		window = maxSmartRange
		if s.size == 0 && s.sizeHint >= mib {
			window = min(window, s.sizeHint)
		}
	}
	if s.preparing && start == 0 {
		window = min(window, 512<<10)
	}
	if s.bounded && (window == 0 || window > 32*mib) {
		window = 32 * mib
	}
	if window > 0 && (end == 0 || end-start > window) {
		return start + window
	}
	return end
}

func (s *stream) rangeRequest(start, limit int64, kind storageKind) (string, int64, bool) {
	end := s.rangeEnd(start, limit, kind)
	// Only known cloud routes use the open-ended EOF shortcut. Keep
	// explicit bounds for generic Emby, including trailing MP4 indexes.
	openEOF := kind == storageCloud || kind == legacyCloud
	if end == 0 || (!s.episodeRead && !s.bounded && openEOF && end == s.size && s.size > 4096 && s.size <= maxSmartRange) {
		return fmt.Sprintf("bytes=%d-", start), end, true
	}
	return fmt.Sprintf("bytes=%d-%d", start, end-1), end, false
}

func (s *stream) describeRange(kind storageKind) string {
	if s.bounded {
		return "兼容分段 · ≤32 MiB"
	}
	switch kind {
	case storageLocal, legacyLocal:
		return "本地节点 · 智能分段"
	case storageFull:
		return "网盘节点 · 128 MiB 分段"
	case storageCloud, legacyCloud:
		return "网盘节点 · 长分段"
	default:
		return "通用 Emby · 长分段"
	}
}

func (s *stream) resetRange() {
	s.policy = rangePolicy{direct: s.policy.direct}
	s.bounded = false
}

const pauseGrace = 15 * time.Second

// An idle demuxer may still have a half-open response and an active fill.
// Interrupt the speculative job first; don't cancel a foreground decoder read.
func (s *stream) playbackState(paused, seeking bool) {
	if paused || seeking {
		if s.session.PreloadNext {
			s.c.upcoming.drop(s.session.Key)
		}
		if s.mu.TryLock() {
			s.cancelIndex()
			s.mu.Unlock()
		}
	}
	s.diskMu.Lock()
	if !paused {
		s.pausedSince = time.Time{}
		s.parked = false
	}
	if paused && s.pausedSince.IsZero() {
		s.pausedSince = time.Now()
	}
	park := paused && !s.parked && time.Since(s.pausedSince) >= pauseGrace
	if seeking || paused {
		s.limit = 0
		if s.abortFill != nil {
			s.abortFill()
		}
	}
	if park {
		s.parked = true
	}
	s.diskMu.Unlock()
	if park && s.mu.TryLock() {
		s.cancelIndex()
		s.active.close()
		s.tail.close()
		s.active, s.tail = nil, nil
		s.policy.run = 0
		s.mu.Unlock()
	} else if park {
		s.diskMu.Lock()
		s.parked = false
		s.diskMu.Unlock()
	}
}

func (s *stream) quotaWait(h http.Header) {
	seconds, _ := strconv.Atoi(h.Get("Retry-After"))
	s.backoffUntil = time.Now().Add(time.Duration(max(1, min(seconds, 900))) * time.Second)
	s.backoffReason = "网盘读取暂时不可用"
	if h.Get("X-MediaStation-Backoff") == "quota" {
		s.backoffReason = "网盘下载额度受限"
	}
}
func (s *stream) backoffError() error {
	return fmt.Errorf("%s，请在 %d 秒后重试", s.backoffReason, max(1, int(time.Until(s.backoffUntil).Seconds())+1))
}
