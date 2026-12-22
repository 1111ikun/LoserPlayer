package main

import (
	"context"
	"errors"
	"sync"
)

type mediaPairKey struct{}
type playbackLane struct {
	mu            sync.Mutex
	ids           []string
	changed       bool
	next, current *networkPair
	ctx           context.Context
	cancel        context.CancelFunc
}

func (s *stream) choices() []string {
	names := []string{"跟随网络设置", "本次直连"}
	s.lane.ids = []string{"", "direct"}
	networkMu.Lock()
	defer networkMu.Unlock()
	if db, e := loadNetwork(); e == nil {
		for _, src := range db.Sources {
			for _, n := range src.Nodes {
				name := n.Name
				if src.Name != "" && src.Name != name {
					name += " · " + src.Name
				}
				names = append(names, name)
				s.lane.ids = append(s.lane.ids, n.ID)
			}
		}
	}
	return names
}
func (s *stream) switchLane(index int) (any, error) {
	l := &s.lane
	if index < 0 || index >= len(l.ids) {
		return nil, errors.New("该线路不可用")
	}
	id := l.ids[index]
	var pair *networkPair
	if id != "" {
		networkMu.Lock()
		db, e := loadNetwork()
		if e == nil {
			pair, e = buildPair(s.c.root, routeRules{Video: id}, db, nil)
		}
		networkMu.Unlock()
		if e != nil {
			return nil, e
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if s.ctx.Err() != nil {
		if pair != nil {
			pair.close()
		}
		return nil, context.Canceled
	}
	if l.next != nil {
		l.next.close()
	}
	l.next, l.changed = pair, true
	if l.cancel != nil {
		l.cancel()
	}
	s.diskMu.Lock()
	s.fillFailed = false
	s.diskMu.Unlock()
	s.update(func(m *metrics) { m.Selected = index })
	if s.session.PreloadNext {
		s.c.upcoming.drop(s.session.Key)
		s.c.episode.cancelJob(s.session.Key, false)
	}
	return true, nil
}
func (l *playbackLane) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cancel != nil {
		l.cancel()
	}
	if l.current != nil {
		l.current.close()
	}
	if l.next != nil {
		l.next.close()
	}
}

// Called under the upstream mutex. Cancellation interrupts both Do and Read;
// resume at the same missing byte without rebuilding the demuxer.
func (s *stream) fetch(dst []byte, off int64, filling bool) (int, error) {
	l := &s.lane
	for {
		l.mu.Lock()
		if l.changed {
			s.cancelIndex()
			s.active.close()
			s.tail.close()
			s.active = nil
			s.tail = nil
			s.target = nil
			s.tailBoundary = 0
			s.resetRange()
			if l.current != nil {
				l.current.close()
			}
			l.current, l.next, l.changed, l.ctx = l.next, nil, false, nil
		}
		if l.ctx == nil {
			l.ctx, l.cancel = context.WithCancel(s.ctx)
		}
		l.mu.Unlock()
		n, e := s.fetchOnce(dst, off, filling)
		l.mu.Lock()
		retry := l.changed && n == 0 && s.ctx.Err() == nil
		l.mu.Unlock()
		if !retry {
			return n, e
		}
	}
}
