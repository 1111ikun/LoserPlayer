package main

import (
	"context"
	"time"
)

// mpv owns the packet queue. Only fill the shortfall on disk, after playback
// starts. Never issue a metadata probe or start a second body connection.
func (s *stream) buffer(q command) {
	s.diskMu.Lock()
	defer s.diskMu.Unlock()
	if s.ctx.Err() != nil || s.size <= 0 {
		return
	}
	s.checkStorage(time.Now())
	plan := s.snapshot().Plan
	if s.session.Duration <= 0 && s.resolvedDuration == 0 && q.Duration > 0 {
		s.resolvedDuration = q.Duration
		plan = s.cache.fit(s.prefs.plan(s.size, q.Duration, 0))
		s.cache.configure(plan.Bytes, s.size)
	}
	queued := max(int64(0), q.Forward)
	if plan.Seconds > 0 && (plan.Basis == "时间" || queued == 0) {
		queued = int64(float64(plan.Bytes) * min(1, max(0, q.Buffered)/plan.Seconds))
	}
	cursor := s.cursor
	s.limit = min(s.size, cursor+max(int64(0), plan.Bytes-queued))
	if s.cache.stage != nil && !s.cache.frozen {
		if current := s.cache.lookup(cursor/page, s.size); current != nil && len(current.prior) > 0 {
			// The replay reached retained bytes. Let the next ordinary hole use
			// the full requested read-ahead again.
			s.cache.stage = nil
			s.cache.run = span{}
		} else {
			s.limit = min(s.limit, cursor+s.cache.stage.budget)
		}
	}
	through := s.cache.through(cursor, s.size, s.size)
	s.update(func(m *metrics) { m.Plan = plan; m.DiskAhead = through - cursor })
	// mpv is still filling its first few packets. Avoid taking the stream
	// away from it or making tiny extra requests at every clock tick.
	if !s.filling && !s.fillFailed && s.limit-through >= page && (queued > 0 || q.Buffered > 0) {
		s.filling = true
		go s.fill(through)
	}
}

// diskMu protects the cancellation handle even while Do or Read is blocked.
func (s *stream) wants(off int64, cancel context.CancelFunc) bool {
	s.diskMu.Lock()
	defer s.diskMu.Unlock()
	s.abortFill = cancel
	return s.ctx.Err() == nil && off >= s.cursor && off < s.limit
}

func (s *stream) fill(off int64) {
	defer func() {
		s.diskMu.Lock()
		s.abortFill = nil
		s.filling = false
		s.diskMu.Unlock()
	}()
	for {
		s.mu.Lock()
		s.diskMu.Lock()
		stop := s.closed || s.terminal != nil || s.ctx.Err() != nil || off < s.cursor || off >= s.limit
		if !stop {
			off = s.cache.through(off, s.limit, s.size)
			stop = off >= s.limit
		}
		s.diskMu.Unlock()
		if stop {
			s.mu.Unlock()
			return
		}
		n, err := s.fetch(nil, off, true)
		s.mu.Unlock()
		// A seek preempts a speculative read. A failed speculative request
		// is retried only by the decoder, at the first missing byte.
		if err != nil || n <= 0 {
			s.diskMu.Lock()
			if err != context.Canceled && off >= s.cursor && off < s.limit {
				s.fillFailed = true
			}
			s.diskMu.Unlock()
			return
		}
		off += int64(n)
	}
}
