package main

import (
	"context"
	"time"
)

// Keep an absolute endpoint. During a seek the decoder temporarily reports
// an empty packet queue. A previously measured end is still valid while the
// same contiguous disk run covers it. A hole or eviction must release it.
// Called under diskMu. Position and Duration are media ticks, Buffered is seconds.
func (s *stream) measureBuffer(q command, through int64) {
	ahead := through - s.cursor
	prior := s.bufferedThrough
	s.bufferedThrough = through
	s.update(func(m *metrics) {
		m.DiskAhead = ahead
		duration := q.Duration / 10000
		if duration <= 0 {
			m.BufferEndMs = 0
			return
		}
		queue := int64(min(float64(duration), max(0, q.Buffered)*1000))
		extra := int64(float64(ahead) / float64(s.size) * float64(duration))
		end := min(duration, max(0, q.Position/10000)+queue+extra)
		if ahead > 0 && s.cursor <= prior && prior <= through {
			end = max(end, min(duration, m.BufferEndMs))
		}
		m.BufferEndMs = end
	})
}

// mpv owns the packet queue. Only fill the shortfall on disk, after playback
// starts. Never issue a metadata probe or start a second body connection.
func (s *stream) buffer(q command) {
	s.diskMu.Lock()
	defer s.diskMu.Unlock()
	if s.ctx.Err() != nil || s.size <= 0 {
		return
	}
	if q.Paused {
		// Decoder reads may have moved after a paused seek. Sample only.
		s.measureBuffer(q, s.cache.through(s.cursor, s.size, s.size))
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
	s.update(func(m *metrics) { m.Plan = plan })
	s.measureBuffer(q, through)
	// mpv is still filling its first few packets. Avoid taking the stream
	// away from it or making tiny extra requests at every clock tick.
	if !s.filling && !s.fillFailed && s.limit-through >= page && (queued > 0 || q.Buffered > 0) {
		s.filling = true
		go s.fill(through)
	}
}

// Check the budget and arm cancellation for a blocking Do or Read in one
// critical section. A zero limit means the decoder no longer wants this fill.
func (s *stream) fillLimit(off int64, cancel context.CancelFunc) int64 {
	s.diskMu.Lock()
	defer s.diskMu.Unlock()
	if s.ctx.Err() != nil || off < s.cursor || off >= s.limit {
		return 0
	}
	s.abortFill = cancel
	return s.limit
}

// The decoder can take over the same response as soon as we release mu.
// Clear the speculative handle before writing the cache or handing it back.
func (s *stream) endFillIO() {
	s.diskMu.Lock()
	s.abortFill = nil
	s.diskMu.Unlock()
}

func (s *stream) fill(off int64) {
	defer func() {
		s.diskMu.Lock()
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
