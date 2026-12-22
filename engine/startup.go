package main

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"
)

// File describes the source from Emby's perspective, not the physical
// storage. Never let it override a node's storage declaration or a redirect.
func (src source) embyFile() bool {
	return strings.EqualFold(src.Protocol, "File") && !src.IsRemote && !src.RequiresOpening &&
		!src.IsInfiniteStream && src.SupportsDirectStream && src.MediaStationRoute == ""
}

func (s *stream) quickStart(src source) bool {
	if s.constrained || src.IsInfiniteStream || src.RequiresOpening || s.check != nil || s.original == nil || s.snapshot().Received == 0 {
		return false
	}
	switch s.policy.kind {
	case storageLocal, legacyLocal:
		return true
	case storageUnknown:
		return src.embyFile() && s.c.isAPI(s.original) && s.snapshot().Redirects == 0
	}
	return false
}

// A short login-local history. A large sequential read during the last MKV
// startup is a sizing hint only. Never reuse a playback grant, URL or bytes.
type headerHints struct {
	sync.Mutex
	keys [16]string
	next int
}

func (h *headerHints) contains(key string) bool {
	if key == "" {
		return false
	}
	h.Lock()
	defer h.Unlock()
	for _, v := range h.keys {
		if v == key {
			return true
		}
	}
	return false
}
func (s *stream) decoderReady() {
	s.readyOnce.Do(func() {
		if s.resume || !s.session.QuickStart || s.largeHeader || !strings.EqualFold(s.session.Container, "mkv") || s.cacheKey == "" {
			return
		}
		s.diskMu.Lock()
		large := s.size > 4*mib && s.cache.through(0, 4*mib+1, s.size) > 4*mib
		s.diskMu.Unlock()
		if large {
			h := &s.c.largeHeaders
			h.Lock()
			h.keys[h.next] = s.cacheKey
			h.next = (h.next + 1) % len(h.keys)
			h.Unlock()
		}
	})
}

// Start only the HTTP exchange for a small trailing MP4 index. The decoder
// can keep reading the header while this is in flight. getRange consumes
// the response once, through the normal redirect, version and range checks.
type earlyRange struct {
	target, header string
	pair           *networkPair
	cancel         context.CancelFunc
	timer          *time.Timer
	result         chan earlyResult
}
type earlyResult struct {
	resp *http.Response
	err  error
	used videoRoute
}

func (s *stream) cancelIndex() {
	if p := s.early; p != nil {
		p.timer.Stop()
		p.cancel()
		s.early = nil
	}
}

func (s *stream) startIndex() {
	if !s.session.QuickStart || s.preparing || s.resume || s.ctx.Err() != nil {
		return
	}
	off := s.index.tail
	if s.lane.ctx == nil || s.tail != nil || off <= 0 || s.index.stopped || s.size-off > 2*mib ||
		s.early != nil || s.active == nil || s.active.end > off || s.snapshot().IndexPrefetch ||
		s.cache.through(off, s.size, s.size) > off || s.cache.gap(off, s.size, s.size) != s.size {
		return
	}
	switch strings.ToLower(s.session.Container) {
	case "mp4", "mov", "m4v":
	default:
		return
	}
	target := s.original
	if s.target != nil && time.Until(s.until) > 5*time.Second {
		target = s.target
	} else if s.snapshot().Redirects > 0 {
		return
	}
	header, end, _ := s.rangeRequest(off, s.size, s.policy.kind)
	if end != s.size {
		return
	}
	ctx, cancel := context.WithCancel(s.lane.ctx)
	p := &earlyRange{target: target.String(), header: header, pair: s.c.network.active.Load(), cancel: cancel, result: make(chan earlyResult)}
	if p.pair != s.versionRoute {
		cancel()
		return
	}
	ctx = context.WithValue(ctx, mediaPairKey{}, p.pair)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.target, nil)
	if err != nil {
		cancel()
		return
	}
	s.setRangeHeaders(req, header, target == s.original && s.c.isAPI(target))
	p.timer = time.AfterFunc(5*time.Second, cancel)
	s.early = p
	s.update(func(m *metrics) { m.Requests++; m.IndexPrefetch = true })
	go func() {
		var result earlyResult
		req = req.WithContext(context.WithValue(ctx, usedLaneKey{}, &result.used))
		result.resp, result.err = s.c.http.Do(mediaRequest(req))
		select {
		case p.result <- result:
		case <-ctx.Done():
			if result.resp != nil {
				result.resp.Body.Close()
			}
		}
		close(p.result)
	}()
}

func (s *stream) setRangeHeaders(req *http.Request, header string, auth bool) {
	req.Header.Set("User-Agent", agent)
	req.Header.Set("Range", header)
	req.Header.Set("Accept-Encoding", "identity")
	if auth {
		s.c.authorize(req)
	}
}
