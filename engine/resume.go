package main

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A decoder hint is private to one authenticated login and route. It carries
// no URL or session. Reads never extend its lifetime. A new PlaybackInfo is
// still required on every play, before any upstream read, subtitle or report.
type replayHint struct {
	item      string
	detailKey string
	src       source
	chapters  []chapter
	route     *networkPair
	issued    time.Time
}
type replayHints struct {
	sync.Mutex
	entries []replayHint
	blocked map[string]bool
}

func (c *client) replayHint(q command) *replayHint {
	if !q.FastResume || q.Position < 0 || q.Source == "" || c.loginID == 0 || c.ctx.Err() != nil {
		return nil
	}
	h := &c.replays
	h.Lock()
	defer h.Unlock()
	if h.blocked[q.ID] {
		return nil
	}
	// PlaybackInfo may omit fields present in detail (or vice versa). Reuse
	// its exact version only while the corresponding detail is unchanged.
	src, ok := c.lastDetail.version(q.ID, q.Source)
	var detailKey string
	if ok {
		detailKey = videoKey(c, q, src)
	}
	route := c.network.active.Load()
	for _, v := range h.entries {
		if v.item == q.ID && v.src.Id == q.Source && time.Since(v.issued) < versionWindow && v.route == route &&
			(!ok || detailKey == v.detailKey) {
			return &v
		}
	}
	if ok {
		return &replayHint{item: q.ID, src: src, route: route, detailKey: detailKey}
	}
	return nil
}
func (c *client) setReplay(q command, v *replayHint) {
	h := &c.replays
	h.Lock()
	defer h.Unlock()
	current := make([]replayHint, 0, 8)
	if v == nil {
		if h.blocked == nil {
			h.blocked = map[string]bool{}
		}
		h.blocked[q.ID] = true
	} else {
		delete(h.blocked, q.ID)
		clean := v.src
		clean.DirectStreamUrl = ""
		clean.MediaStreams = append([]track(nil), clean.MediaStreams...)
		for i := range clean.MediaStreams {
			clean.MediaStreams[i].DeliveryUrl = ""
		}
		copy := *v
		copy.src = clean
		current = append(current, copy)
	}
	for _, old := range h.entries {
		if (old.item != q.ID || old.src.Id != q.Source) && time.Since(old.issued) < versionWindow && len(current) < 8 {
			current = append(current, old)
		}
	}
	h.entries = current
}

type playGrant struct {
	replayHint
	session string
	target  *url.URL
}

func (c *client) authorizePlay(ctx context.Context, q command, params map[string]any) (playGrant, error) {
	route := c.network.active.Load()
	detail, hasDetail := c.lastDetail.version(q.ID, q.Source)
	var data info
	if err := c.call(ctx, "/Items/"+url.PathEscape(q.ID)+"/PlaybackInfo", params, &data); err != nil {
		return playGrant{}, err
	}
	for _, src := range data.MediaSources {
		if q.Source != "" && src.Id != q.Source {
			continue
		}
		raw := src.DirectStreamUrl
		if raw == "" {
			args := url.Values{"Static": {"true"}, "MediaSourceId": {src.Id}, "PlaySessionId": {data.PlaySessionId}, "DeviceId": {c.device}, "StartTimeTicks": {strconv.FormatInt(q.Position, 10)}}
			raw = "/emby/Videos/" + url.PathEscape(q.ID) + "/stream?" + args.Encode()
		}
		target, err := c.resolveURL(raw, true)
		if err != nil {
			return playGrant{}, err
		}
		hint := replayHint{item: q.ID, src: src, chapters: data.Chapters, route: route, issued: time.Now()}
		if hasDetail && q.Source != "" && compatibleDetail(detail, src) {
			hint.detailKey = videoKey(c, q, detail)
		}
		return playGrant{hint, data.PlaySessionId, target}, nil
	}
	return playGrant{}, errors.New("选中的版本不存在或不可播放")
}

// Missing metadata is common on compatible servers. Conflicting values
// indicate a different revision, so never associate those two fingerprints.
func compatibleDetail(a, b source) bool {
	same := func(x, y string) bool { return x == "" || y == "" || x == y }
	return a.Id == b.Id && same(a.ItemId, b.ItemId) && same(a.Container, b.Container) &&
		same(a.ETag, b.ETag) && same(a.DateModified, b.DateModified) &&
		(a.Size == 0 || b.Size == 0 || a.Size == b.Size) &&
		(a.RunTimeTicks == 0 || b.RunTimeTicks == 0 || a.RunTimeTicks == b.RunTimeTicks)
}

// Only the immutable, committed part of a disk file can be read optimistically.
// The upstream mutex stays locked until verification completes. Disk hits use
// diskMu independently, and a failed check cancels even subsequent local reads.
type resumeCheck struct {
	done   chan struct{}
	err    error
	grant  playGrant
	prefix []byte
	index  videoIndex
}

func (s *stream) awaitCheck() error {
	if s.check == nil {
		return nil
	}
	<-s.check.done
	return s.check.err
}

func (s *stream) beginCheck(q command, params map[string]any, grant playGrant) {
	r := s.check
	s.mu.Lock()
	s.update(func(m *metrics) { m.Checking = true })
	go func() {
		defer s.mu.Unlock()
		defer close(r.done)
		stop := context.AfterFunc(s.c.ctx, s.cancel)
		defer stop()
		r.grant = grant
		if grant.target == nil {
			start := time.Now()
			r.grant, r.err = s.c.authorizePlay(s.ctx, q, params)
			s.update(func(m *metrics) { m.InfoMs = time.Since(start).Milliseconds() })
		}
		if r.err == nil && (s.c.ctx.Err() != nil || r.grant.route != s.c.network.active.Load()) {
			r.err = errors.New("登录或线路已变化，请重新播放")
		}
		if r.err == nil && videoKey(s.c, q, r.grant.src) != s.cacheKey {
			r.err = errors.New("片源版本已变化，请重新播放")
		}
		if r.err == nil {
			s.original = r.grant.target
			s.policy.direct = nodeRoute(r.grant.src.MediaStationRoute)
			if len(r.prefix) > 0 {
				var valid bool
				valid, r.err = s.comparePrefix(r.index, r.prefix)
				r.index, r.prefix = videoIndex{}, nil
				if (r.err == nil && !valid) || errors.Is(r.err, errVersionChanged) {
					r.err = errVersionChanged
					// A retry must load the new version, never replay the stale prefix.
					s.discard = true
				}
			}
		}
		if r.err == nil && (s.c.ctx.Err() != nil || r.grant.route != s.c.network.active.Load()) {
			r.err = errors.New("登录或线路已变化，请重新播放")
		}
		if r.err == nil {
			r.err = s.ctx.Err()
		}
		if r.err != nil {
			s.versionRoute = nil
			if s.ctx.Err() == nil || s.c.ctx.Err() != nil {
				s.terminal = r.err
				s.c.setReplay(q, nil)
				s.update(func(m *metrics) { m.Problem = "缓存校验失败，" + r.err.Error(); m.Rejected = true })
				s.cancel()
			}
		} else {
			s.c.setReplay(q, &r.grant.replayHint)
		}
		s.update(func(m *metrics) { m.Checking = false })
	}()
}

func (s *stream) checkedSubtitle(index int) (track, bool) {
	if s.check != nil {
		for _, t := range s.check.grant.src.MediaStreams {
			if t.Index == index && strings.EqualFold(t.Type, "subtitle") && t.IsExternal {
				return t, true
			}
		}
	}
	t, ok := s.session.subs[index]
	return t, ok
}

var errVersionChanged = errors.New("文件版本已变化，请重新播放")
