package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type command struct {
	FromSeason, FromEpisode, ToSeason, ToEpisode                      int
	DanmuAuth                                                         *dmAuth
	Caption                                                           *captionStyle
	Job                                                               int64
	Profile, MirrorID                                                 string
	Previous                                                          *source
	DiskNext                                                          bool
	NextID                                                            string
	Constrained, AutoAdvance, UseResumeSetting                        bool
	FastResume, Refresh                                               bool
	Via                                                               string
	AudioDelay, SubDelay                                              float64
	PickedSubtitle, PickedAudio                                       bool
	Chapters                                                          []chapter
	Title                                                             string
	WatchedMs                                                         int64
	Completed                                                         bool
	Rules                                                             routeRules
	LoginID                                                           int64
	LocalOnly                                                         bool
	Op, Server, User, Password, Kind, ID, Series, Text, Source, Event string
	Settings                                                          settings
	Ready                                                             bool
	Buffered                                                          float64
	Forward                                                           int64
	Key, Position, Duration                                           int64
	Offset, Days                                                      int
	Audio, Subtitle                                                   *int
	Paused, Seeking                                                   bool
	Save, Metered                                                     bool
}
type playback struct {
	mirrorID                                     string
	localNode                                    bool
	nextSeries                                   string
	QuickStart, PreloadNext, Preloaded           bool
	LocalStart                                   bool
	Video                                        *track `json:",omitempty"`
	Bitrate                                      int64
	Chapters                                     []chapter
	Lanes                                        []string
	Keys, ChapterPreview, Preview, ChapterItemID string
	AutoIntro, AutoCredits                       bool
	SleepMinutes, EpisodeLimit, QuotaGiB         int
	MonthProxy                                   int64
	AudioDelay, SubDelay                         float64
	ChosenAudio, ChosenSubtitle                  *int
	series                                       string
	remembered                                   seriesOptions
	Key, Size, Duration                          int64
	Plan                                         cachePlan
	Speed                                        float64
	Jump                                         int
	AutoNext, DanmuDefault, DanmuDisabled        bool
	DanmuStyle                                   danmuStyle
	Intro, Credits                               int
	Software, Fullscreen                         bool
	SDR, DolbyVision, AutoDolbySW                bool
	dir                                          string
	Audio, Subtitle                              int
	AudioTracks, SubTracks                       []int
	Tracks                                       []track
	AutoSubtitle                                 *int
	Container                                    string
	item, source, session                        string
	subs                                         map[int]track
	mu                                           *sync.Mutex
	temp                                         []string
}

func (p *playback) cleanup() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, f := range p.temp {
		os.Remove(f)
	}
}

var current atomic.Pointer[client]
var live sync.Map
var seq atomic.Int64

func lookup(key int64) *stream {
	v, _ := live.Load(key)
	s, _ := v.(*stream)
	return s
}

// The settings window and the independent mpv window may both write.
var settingsMu sync.Mutex

func dispatch(q command) (any, error) {
	switch q.Op {
	case "update":
		return updateCommand(q)
	case "network":
		return networkCommand(q)
	case "clear-cache":
		return clearCache()
	case "trim-images":
		if q.Kind == "tray" {
			trimTrayImages(q.LoginID)
		} else {
			clearImageMemory()
		}
		return true, nil
	case "cache-info":
		if err := q.Settings.validate(); err != nil {
			return nil, err
		}
		used := videoUsage(q.Settings)
		return map[string]any{"Cache": q.Settings.cacheState(used), "VideoUsed": used}, nil
	case "lan-remote":
		return localDevice.lanCommand(q)
	case "caption":
		return captions(nil)
	case "save-caption":
		return captions(q.Caption)
	case "follow-check":
		return checkFollowing(q)
	case "window-options":
		v, _ := readSettings()
		return map[string]bool{"ExitOnClose": v.ExitOnClose}, nil
	case "danmu-settings":
		settingsMu.Lock()
		defer settingsMu.Unlock()
		v, err := readSettings()
		if q.Kind == "" || err != nil {
			return v, err
		}
		switch q.Kind {
		case "master":
			v.DanmuDisabled = !q.Save
		case "auto":
			v.DanmuDefault = q.Save
		case "scale":
			v.DanmuStyle.Scale = q.Offset
		case "colors":
			v.DanmuStyle.Monochrome = !q.Save
		case "faces":
			v.DanmuStyle.ConvertFaces = q.Save
		case "style":
			v.DanmuStyle = q.Settings.DanmuStyle
		default:
			return nil, errors.New("未知弹幕选项")
		}
		return saveSettings(v)
	case "settings":
		v, err := readSettings()
		var notice string
		if err != nil {
			notice = err.Error()
		}
		dir, _ := defaults().directory()
		used := videoUsage(v)
		caption, _ := captions(nil)
		return map[string]any{"Caption": caption, "Values": v, "DefaultDir": dir, "Notice": notice, "VideoUsed": used, "Cache": v.cacheState(used)}, nil
	case "save-settings":
		settingsMu.Lock()
		defer settingsMu.Unlock()
		if q.Kind == "preferences" {
			if saved, err := readSettings(); err == nil {
				q.Settings.DanmuDefault = saved.DanmuDefault
				q.Settings.DanmuDisabled = saved.DanmuDisabled
				q.Settings.DanmuStyle = saved.DanmuStyle
			}
		}
		v, err := saveSettings(q.Settings)
		if err == nil && q.Caption != nil {
			_, err = captions(q.Caption)
		}
		return v, err
	case "pick-directory":
		return folderDialog()
	case "switch", "profiles", "export", "import", "forget":
		return accounts(q)
	}
	if q.Op == "tv" {
		return tvCommand(q)
	}
	if q.Op == "login" {
		c, err := newClient(q.Server)
		if err != nil {
			return nil, err
		}
		c.device = deviceID()
		if err = c.login(q.User, q.Password); err != nil {
			return nil, err
		}
		use(c)
		if q.Save {
			view, e := remember(c, q)
			if e != nil {
				return accountView{LoginID: c.loginID, Notice: "本次已登录，但未保存账号：" + e.Error()}, nil
			}
			c.saved.Store(true)
			view.LoginID = c.loginID
			return view, nil
		}
		return accountView{LoginID: c.loginID}, nil
	}
	if q.Key > 0 {
		s := lookup(q.Key)
		if s == nil {
			return nil, errors.New("播放已结束")
		}
		// Commands keyed to a playing peer still carry UI-scoped playlist IDs.
		if s.c != nil && s.c.parent != nil && (q.Op == "prepare-next" || q.Op == "stats" && q.NextID != "") {
			peer, e := s.c.parent.route(&q)
			if e != nil || peer != s.c {
				return nil, errScope
			}
		}
		switch q.Op {
		case "prepare-next":
			return s.prepareNext(q), nil
		case "switch-lane":
			return s.switchLane(q.Offset)
		case "finish":
			return s.finish(), nil
		case "stats":
			s.playbackState(q.Paused, q.Seeking)
			status := s.episodeProgress(q)
			if q.Ready && !q.Seeking {
				if !q.Paused {
					s.decoderReady()
				}
				s.buffer(q)
			}
			m := s.snapshot()
			if m.NextState == "" {
				m.NextState = status
			}
			return m, nil
		case "report":
			return true, s.report(q)
		case "subtitle":
			return s.external(q.Offset)
		case "close":
			s.close()
			live.Delete(q.Key)
			return true, nil
		}
	}
	c := current.Load()
	if c == nil || q.LoginID != 0 && c.loginID != q.LoginID {
		return nil, errors.New("请先登录")
	}
	if q.Op == "follow-sync" {
		return c.shareCommand(q)
	}
	if q.Op == "explore" {
		return c.explore(q)
	}
	switch q.Op {
	case "detail", "poster", "browse", "source-info", "playlist", "warm-episode", "warm-detail", "coverage", "play", "favorite", "mark-played", "mark-unplayed", "hide-resume", "show-resume", "follow":
		routed, err := c.route(&q)
		if err != nil {
			return nil, err
		}
		return routed.presentResult(routed.invoke(q))
	}
	return c.invoke(q)
}
func (c *client) invoke(q command) (any, error) {
	switch q.Op {
	case "calendar":
		return c.airCalendar(q)
	case "air-posters":
		v, err := c.airCalendar(q)
		if q.Text == "schedule" {
			return map[string]any{"Posters": v.Posters, "CheckInMs": v.CheckInMs, "Complete": v.Complete}, err
		}
		return v.Posters, err
	case "danmaku":
		return c.danmaku(q)
	case "watch-batch":
		return c.batchWatch(q)
	case "follow":
		return c.follow(q)
	case "emby-receiver":
		return c.receiverCommand(q)
	case "emby-remote":
		return c.embyRemote(q)
	case "display":
		return c.display(q)
	case "home-sections":
		return c.homeSections(q.Save)
	case "find-all":
		return c.searchAll(q.Text)
	case "coverage":
		return c.coverage(q)
	case "diagnostics":
		return map[string]string{"Report": safeReport(q)}, nil
	case "history":
		h, e := historyRange(c, q.Offset, q.Days)
		if e != nil {
			return nil, errors.New("读取本机统计失败，请检查磁盘空间及配置目录权限")
		}
		return h, nil
	case "warm-episode":
		return c.warmEpisode(q)
	case "playlist":
		return c.playlistFor(q.Series, q.ID)
	case "preview":
		return c.pages.withHearts(c.preview()), nil
	case "browse":
		return c.page(q)
	case "warm-detail":
		if q.ID == "" {
			return false, nil
		}
		n := c.warming.Add(1)
		defer c.warming.Add(-1)
		if n > 2 {
			return false, nil
		}
		_, err := c.metadata(q.ID)
		return err == nil, err
	case "source-info":
		return c.sourceTracks(q)
	case "detail":
		data, err := c.detail(q.ID)
		if it, ok := data.(item); ok && err == nil && q.Previous != nil && q.Series != "" && it.SeriesId == q.Series && it.Type == "Episode" {
			it.transfer(q)
			return it, nil
		}
		return data, err
	case "match-tracks":
		var selected source
		if err := json.Unmarshal([]byte(q.Text), &selected); err != nil {
			return nil, err
		}
		return matchedTracks(q, selected), nil
	case "hide-resume", "show-resume", "mark-played", "mark-unplayed":
		if q.ID == "" {
			return false, errors.New("缺少影片 ID")
		}
		path := "/Items/" + url.PathEscape(q.ID) + "/HideFromResume?Hide=true"
		method := "POST"
		if q.Op == "show-resume" {
			path = "/Items/" + url.PathEscape(q.ID) + "/HideFromResume?Hide=false"
		}
		if q.Op == "mark-unplayed" {
			method = "DELETE"
		}
		if q.Op == "mark-played" || q.Op == "mark-unplayed" {
			path = "/PlayedItems/" + url.PathEscape(q.ID)
		}
		err := c.request(c.ctx, c.path()+path, nil, nil, method)
		if err == nil {
			c.pages.Lock()
			if q.Op == "hide-resume" {
				if c.pages.hidden == nil {
					c.pages.hidden = make(map[string]bool)
				}
				c.pages.hidden[q.ID] = true
			} else {
				delete(c.pages.hidden, q.ID)
			}
			c.pages.Unlock()
			c.pages.reset()
		}
		if err == nil {
			c.updateFollowing(q.ID, q.Op, 0)
		}
		if err == nil && (q.Op == "mark-played" || q.Op == "mark-unplayed") {
			c.clearPending(q.ID)
		}
		return err == nil, err
	case "favorite":
		return c.setFavorite(q.ID, q.Offset != 0)
	case "poster":
		return c.artwork(q)
	case "play":
		return c.play(q)
	case "logout":
		if current.CompareAndSwap(c, nil) {
			c.cancel()
			// Revoke the detached session with its own credentials. No later
			// login or account change can redirect this request.
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				defer c.http.CloseIdleConnections()
				// A LAN sign-in borrows the phone session. Only its owner may revoke it.
				if !c.shared {
					_ = c.call(ctx, "/Sessions/Logout", struct{}{}, nil)
				}
			}()
			if q.ID != "" && q.ID == profileKey(c.root.String(), c.user) {
				return accounts(command{Op: "forget", ID: q.ID})
			}
		}
		return true, nil
	}
	return nil, errors.New("未知的请求")
}

func (c *client) play(q command) (any, error) {
	if q.MirrorID != "" && !c.allowMirror(q.ID, q.MirrorID, false) {
		return nil, errors.New("原剧集匹配已失效，请重新选择版本")
	}
	prefs, err := readSettings()
	if err != nil {
		return nil, err
	}
	if q.Metered {
		prefs.Percent, prefs.Seconds, prefs.MiB = 0, 15, 0
	}
	dir, err := prefs.directory()
	if err != nil {
		return nil, err
	}
	if q.UseResumeSetting {
		q.FastResume = prefs.InstantResume
	}
	if q.DiskNext {
		c.episode.foreground(0)
	}
	if p := c.takeNext(q, prefs); p != nil {
		return *p, nil
	}
	s, err := c.openPlayback(c.ctx, q, prefs, dir, false)
	if err != nil {
		return nil, err
	}
	return s.publish(), nil
}

func (s *stream) publish() playback {
	s.startIndex()
	if v := s.session.remembered.Version; v != nil && v.series != "" {
		s.c.version.Store(v)
	}
	if s.session.nextSeries != "" {
		s.c.episode.foreground(s.session.Key)
	}
	p := s.session
	live.Store(p.Key, s)
	return p
}

func (c *client) playParams(q command) map[string]any {
	params := map[string]any{
		"UserId": c.user, "MediaSourceId": q.Source, "StartTimeTicks": q.Position,
		"EnableDirectPlay": true, "EnableDirectStream": true, "EnableTranscoding": false,
		"IsPlayback": true, "DeviceProfile": map[string]any{
			"DirectPlayProfiles": []map[string]string{{"Type": "Video"}},
			"SubtitleProfiles":   subtitleProfiles(),
		},
	}
	if q.Audio != nil {
		params["AudioStreamIndex"] = *q.Audio
	}
	if q.Subtitle != nil {
		params["SubtitleStreamIndex"] = *q.Subtitle
	}
	return params
}

func (c *client) openPlayback(parent context.Context, q command, prefs settings, dir string, preparing bool) (*stream, error) {
	var err error
	if c.network.active.Load().plain() {
		endPreconnect := c.node.begin()
		defer endPreconnect()
	}
	params := c.playParams(q)
	start := time.Now()
	series := seriesID(c, q.Series)
	type loaded struct {
		options seriesOptions
		used    int64
	}
	pre := make(chan loaded, 1)
	go func() { v, used := preferences(c, series, prefs.QuotaGiB); pre <- loaded{v, used} }()
	var grant playGrant
	var d disk
	var idx videoIndex
	var cached, preloaded bool
	persistent := q.DiskNext
	q.DiskNext = persistent && !preparing && prefs.PreloadNext && prefs.mode() != "memory" && series != "" && c.loginID != 0 && q.LoginID == c.loginID
	var h *replayHint
	if !preparing {
		h = c.replayHint(q)
	}
	if q.DiskNext && q.Position == 0 && q.Source != "" {
		if src, ok := c.lastDetail.version(q.ID, q.Source); ok && c.promoteEpisode(dir, q, src) {
			preloaded = true
			h = &replayHint{item: q.ID, src: src, route: c.network.active.Load()}
		}
	}
	var key string
	if h != nil && prefs.mode() != "memory" {
		key = videoKey(c, q, h.src)
		if h.issued.IsZero() && h.detailKey != "" && !preloaded {
			db, _ := openHistory()
			stored := c.storedVersion(db, q, h.src, key)
			if db != nil {
				db.Close()
			}
			if stored != key {
				key = stored
				// A tag from detail alone cannot verify the previous grant.
				h.src.ETag, h.src.DateModified = "", ""
			}
		}
		retireCancelled(key)
		if st, e := os.Lstat(filepath.Join(dir, videoFolder, key+".lpvideo")); e == nil && st.Mode().IsRegular() {
			d = prefs.openCache(dir, key)
		}
		if d.store != nil {
			idx, cached = d.loadIndex()
			cached = cached && d.through(0, min(4096, idx.Size), idx.Size) > 0
		}
		if cached {
			grant.replayHint = *h
		} else {
			d.close()
		}
	}
	if !cached {
		grant, err = c.authorizePlay(parent, q, params)
		if err != nil {
			if q.FastResume {
				c.setReplay(q, nil)
			}
			return nil, err
		}
	}
	ms := time.Since(start).Milliseconds()
	src := grant.src
	if preparing && !c.canPrepare(grant) {
		return nil, context.Canceled
	}
	restore := time.Now()
	if !cached {
		key = videoKey(c, q, src)
		retireCancelled(key)
		if q.DiskNext {
			preloaded = c.promoteEpisode(dir, q, src)
		}
		d = prefs.openCache(dir, key)
	}
	ctx, cancel := context.WithCancel(parent)
	s := &stream{cacheKey: key, log: newPlayLog(c, q, src.Id), ctx: ctx, cancel: cancel, cache: d, prefs: prefs, bitrate: src.Bitrate, sizeHint: src.Size, c: c, start: time.Now(), original: grant.target, resume: q.Position > 0, stats: metrics{InfoMs: ms}}
	if d.store != nil {
		s.detailKey = grant.detailKey
	}
	s.preparing, s.constrained = preparing, q.Metered || q.Constrained
	s.largeHeader = !s.constrained && c.largeHeaders.contains(key)
	p := playback{mirrorID: q.MirrorID, AutoNext: prefs.AutoNext, Intro: prefs.Intro, Credits: prefs.Credits, dir: dir, Speed: prefs.Speed, Jump: prefs.Jump, Software: prefs.Software, Fullscreen: prefs.Fullscreen, Key: seq.Add(1), item: q.ID, source: src.Id, session: grant.session, Container: src.Container, Duration: src.RunTimeTicks, subs: map[int]track{}, mu: &sync.Mutex{}}
	if p.Duration == 0 {
		p.Duration = q.Duration
	}
	fallback := c.lastDetail.get(q.ID, src.Id)
	p.SDR, p.AutoDolbySW = prefs.SDR, !prefs.DisableDolbySW
	p.DolbyVision = hasDolbyVision(src.MediaStreams) || hasDolbyVision(fallback)
	// Software is the user's explicit preference. The platform player
	// selects a decoder after inspecting the actual Dolby Vision profile.
	p.Bitrate = src.Bitrate
	src.MediaStreams = mergeTracks(src.MediaStreams, fallback)
	prior := <-pre
	p.series, p.remembered, p.MonthProxy = series, prior.options, prior.used
	if persistent && series != "" {
		edition := versionOf(src)
		if detail, ok := c.lastDetail.version(q.ID, src.Id); ok {
			// PlaybackInfo can be much sparser than the detail response.
			other := versionOf(detail)
			if edition.Quality == 0 {
				edition.Quality = other.Quality
			}
			if edition.Codec == "" {
				edition.Codec = other.Codec
			}
			if edition.Range == "" {
				edition.Range = other.Range
			}
			if other.Label != "" {
				edition.Label = other.Label
			}
		}
		edition.series = series
		p.remembered.Version = &edition
	}
	p.AudioDelay, p.SubDelay = prior.options.AudioDelay, prior.options.SubDelay
	p.SleepMinutes, p.EpisodeLimit, p.QuotaGiB, p.Keys = prefs.SleepMinutes, prefs.EpisodeLimit, prefs.QuotaGiB, prefs.Keys
	p.AutoIntro, p.AutoCredits = prefs.AutoIntro, prefs.AutoCredits
	p.DanmuDisabled, p.DanmuStyle = prefs.DanmuDisabled, prefs.DanmuStyle
	p.DanmuDefault = prefs.DanmuDefault && !prefs.DanmuDisabled
	detail := q.Chapters
	if len(grant.chapters) > 0 && (src.ItemId == "" || src.ItemId == q.ID) {
		detail = playbackChapters(source{Chapters: grant.chapters}, detail)
	}
	p.Chapters = playbackChapters(src, detail)
	p.ChapterItemID = src.ItemId
	if p.ChapterItemID == "" {
		p.ChapterItemID = q.ID
	}
	p.Lanes = s.choices()
	if q.Audio == nil {
		q.Audio = prior.options.Audio.match(src.MediaStreams, "audio")
	}
	if q.Subtitle == nil {
		q.Subtitle = prior.options.Subtitle.match(src.MediaStreams, "subtitle")
	}
	p.AutoSubtitle = autoSubtitle(src)
	if q.Subtitle == nil {
		q.Subtitle = p.AutoSubtitle
	}
	if q.Audio == nil {
		q.Audio = src.DefaultAudioStreamIndex
	}
	for _, tr := range src.MediaStreams {
		if p.Video == nil && strings.EqualFold(tr.Type, "video") {
			v := tr
			v.DeliveryUrl = ""
			p.Video = &v
		}
		if strings.EqualFold(tr.Type, "subtitle") || strings.EqualFold(tr.Type, "audio") {
			label := tr
			label.DeliveryUrl = ""
			p.Tracks = append(p.Tracks, label)
		}
		switch strings.ToLower(tr.Type) {
		case "audio":
			p.AudioTracks = append(p.AudioTracks, tr.Index)
			if q.Audio != nil && *q.Audio == tr.Index {
				p.Audio = len(p.AudioTracks)
			}
		case "subtitle":
			if tr.IsExternal {
				p.subs[tr.Index] = tr
				if q.Subtitle != nil && tr.Index == *q.Subtitle {
					p.Subtitle = -2
				}
			} else {
				p.SubTracks = append(p.SubTracks, tr.Index)
				if q.Subtitle != nil && *q.Subtitle == tr.Index {
					p.Subtitle = len(p.SubTracks)
				}
			}
		}
	}
	if q.Subtitle != nil && *q.Subtitle < 0 {
		p.Subtitle = -1
	}
	p.ChosenAudio, p.ChosenSubtitle = q.Audio, q.Subtitle
	if platformCache == "" {
		if f, e := os.CreateTemp("", "lp-preview-*.bgra"); e == nil {
			f.Close()
			p.Preview = f.Name()
			p.temp = append(p.temp, p.Preview)
		}
		if f, e := os.CreateTemp("", "lp-chapter-*.bgra"); e == nil {
			f.Close()
			p.ChapterPreview = f.Name()
			p.temp = append(p.temp, p.ChapterPreview)
		}
	}
	s.session = p
	s.policy.direct = nodeRoute(src.MediaStationRoute)
	if cached {
		s.check = &resumeCheck{done: make(chan struct{})}
		s.restoreIndex(src, idx, true, true)
	} else if q.FastResume && !preparing && d.store != nil {
		idx, ok := s.cache.loadIndex()
		s.restoreIndex(src, idx, ok, true)
	} else {
		s.restoreVideo(src)
	}
	s.cacheStatus()
	s.stats.CacheMs = time.Since(restore).Milliseconds()
	// The first GET provides both the real file size and useful bytes.
	buf := [1]byte{}
	if cached {
		// Never fall through to an uninitialized network target if storage fails.
		s.diskMu.Lock()
		n, e := s.readCache(0, buf[:])
		s.diskMu.Unlock()
		if e != nil || n != 1 {
			s.close()
			c.setReplay(q, nil)
			return nil, errors.New("无法读取缓存文件头，请重试")
		}
		s.stats.Cached += int64(n)
		s.cursor = int64(n)
	} else if _, err = s.readAt(buf[:], 0); err != nil {
		s.close()
		return nil, err
	}
	p.Size = s.size
	p.Plan = s.stats.Plan
	p.LocalStart = s.stats.Reused > 0
	p.QuickStart = s.quickStart(src)
	p.localNode = s.policy.kind == storageLocal
	p.PreloadNext = !persistent && prefs.PreloadNext && prefs.AutoNext && p.QuickStart && series != ""
	if q.DiskNext {
		p.nextSeries = q.Series
		p.Preloaded = preloaded && p.LocalStart
		s.stats.Preloaded = p.Preloaded
		// The one-episode disk slot uses bounded reads on local and cloud
		// storage alike. Keep QuickStart specific to the local playback path.
		p.PreloadNext = !src.RequiresOpening && !src.IsInfiniteStream
	}
	s.session = p
	if preparing {
		return s, nil
	}
	if s.check != nil {
		s.beginCheck(q, params, grant)
	} else if q.FastResume && d.store != nil && grant.target != nil && c.loginID != 0 {
		c.setReplay(q, &grant.replayHint)
	}
	return s, nil
}
func (s *stream) report(q command) error {
	// Asynchronous reports may arrive after the first settled post-seek
	// sample. Only live playback state (or a stop) controls the disk job.
	if s.session.nextSeries != "" && q.Event == "Stopped" {
		s.c.episode.cancelJob(s.session.Key, false)
	}
	if s.session.PreloadNext && (q.Event == "Pause" || q.Event == "Seek" || q.Event == "Seeked" || q.Event == "Stopped" && !q.Completed) {
		s.c.upcoming.drop(s.session.Key)
	}
	if err := s.awaitCheck(); err != nil {
		// Exit before the server answered. Keep a private bookmark, never
		// invent a play session or post the unverified position upstream.
		if q.Event == "Stopped" && q.Position > 0 && !q.Completed && s.ctx.Err() != nil &&
			s.c.ctx.Err() == nil && !s.snapshot().Rejected {
			if s.saveHistory(q) == nil && s.setSyncResult(true) == nil {
				s.c.pages.reset()
				return errors.New("进度已存本机，退出时尚未完成播放校验")
			}
		}
		return err
	}
	p := s.session
	if s.check != nil {
		p.session = s.check.grant.session
	}
	body := map[string]any{"ItemId": p.item, "MediaSourceId": p.source, "PlaySessionId": p.session, "PlayMethod": "DirectPlay", "PositionTicks": q.Position, "RunTimeTicks": q.Duration, "IsPaused": q.Paused, "CanSeek": true, "EventName": q.Event}
	if q.Audio != nil {
		body["AudioStreamIndex"] = *q.Audio
	}
	if q.Subtitle != nil {
		body["SubtitleStreamIndex"] = *q.Subtitle
	}
	path := "/Sessions/Playing"
	switch q.Event {
	case "Start":
	case "Stopped":
		s.c.pages.reset()
		path += "/Stopped"
	default:
		path += "/Progress"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	saved := s.saveHistory(q)
	err := s.c.call(ctx, path, body, nil)
	if q.Event == "Stopped" && (q.Completed || q.Position > 0) {
		op := "progress"
		if q.Completed {
			op = "mark-played"
		}
		s.c.updateFollowing(p.item, op, q.Position)
		if p.mirrorID != "" && s.c.allowMirror(p.item, p.mirrorID, false) && s.c.parent.ctx.Err() == nil {
			if q.Completed {
				if _, e := s.c.parent.invoke(command{Op: "mark-played", ID: p.mirrorID}); e != nil && err == nil {
					return errors.New("播放记录已保存，原账号同步失败")
				}
			} else {
				s.c.parent.updateFollowing(p.mirrorID, op, q.Position)
			}
		}
	}
	// Stopped is sent asynchronously and may finish after the user removes
	// the item. Only a new playback should restore the resume action.
	if err == nil && q.Event == "Start" {
		s.c.pages.Lock()
		delete(s.c.pages.hidden, p.item)
		s.c.pages.Unlock()
	}
	if q.Event == "Stopped" && saved == nil {
		saved = s.setSyncResult(err != nil && !q.Completed)
		s.c.pages.reset()
	}
	if err != nil {
		if saved == nil && q.Event == "Stopped" && !q.Completed {
			return fmt.Errorf("进度已存本机，未同步到服务器 · %w", err)
		}
		return err
	}
	if saved != nil {
		return errors.New("写入本机统计失败，请检查配置目录和磁盘空间")
	}
	return nil
}
func (s *stream) external(index int) (any, error) {
	if err := s.awaitCheck(); err != nil {
		return nil, err
	}
	tr, ok := s.checkedSubtitle(index)
	if !ok {
		return nil, errors.New("未找到外挂字幕")
	}
	ext := strings.ToLower(tr.Codec)
	switch ext {
	case "ass", "ssa", "srt", "vtt", "sup":
	case "webvtt":
		ext = "vtt"
	case "pgssub", "hdmv_pgs_subtitle", "pgs", "pgssubtitle", "hdmv_pgs", "pgs_subtitle":
		ext = "sup"
	default:
		ext = "srt"
	}
	path := tr.DeliveryUrl
	// The panel's /api route uses web auth. The equivalent Emby mount
	// accepts the playback token in X-Emby-Token, also below a proxy prefix.
	if strings.HasPrefix(path, "/api/subtitles/") {
		path = "/emby" + path
	}
	canonical := fmt.Sprintf("/emby/Videos/%s/%s/Subtitles/%d/0/Stream.%s", url.PathEscape(s.session.item), url.PathEscape(s.session.source), index, ext)
	if path == "" {
		path = canonical
	}
	if ext == "sup" {
		return s.downloadSUP(path, canonical)
	}
	data := s.c.next.take(s.session.item, s.session.source, index)
	var err error
	if data == nil {
		data, err = s.c.asset(s.ctx, path, 24*mib)
	}
	if path != canonical && (errors.Is(err, errNotFound) || (err == nil && invalidSubtitle(data))) {
		data, err = s.c.asset(s.ctx, canonical, 24*mib)
	}
	if err != nil {
		return nil, err
	}
	if invalidSubtitle(data) {
		return nil, errors.New("没有收到有效字幕文件")
	}
	// MediaStationGo converts even an original ASS/SRT to WebVTT on the
	// authenticated subtitle route; tell libmpv about the actual payload.
	if strings.HasPrefix(strings.TrimPrefix(string(data[:min(16, len(data))]), "\uFEFF"), "WEBVTT") {
		ext = "vtt"
	}
	s.session.mu.Lock()
	defer s.session.mu.Unlock()
	if s.ctx.Err() != nil {
		return nil, context.Canceled
	}
	f, err := s.subtitleFile(ext)
	if err != nil {
		return nil, err
	}
	writer := subtitleWriter{file: f}
	_, err = writer.Write(data)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		os.Remove(f.Name())
		if errors.Is(err, errSubtitleSpace) {
			return nil, err
		}
		return nil, errors.New("字幕缓存失败")
	}
	s.session.temp = append(s.session.temp, f.Name())
	return f.Name(), nil
}

func invalidSubtitle(b []byte) bool {
	head := strings.ToLower(strings.TrimSpace(string(b[:min(128, len(b))])))
	return head == "" || strings.HasPrefix(head, "<!doctype html") || strings.HasPrefix(head, "<html")
}
