package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type command struct {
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
	Offset                                                            int
	Audio, Subtitle                                                   *int
	Paused, Seeking                                                   bool
	Save, Metered                                                     bool
}
type playback struct {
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
	AutoNext                                     bool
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
func dispatch(q command) (any, error) {
	switch q.Op {
	case "update":
		return updateCommand(q)
	case "network":
		return networkCommand(q)
	case "clear-cache":
		return clearCache()
	case "trim-images":
		clearImageMemory()
		return true, nil
	case "cache-info":
		if err := q.Settings.validate(); err != nil {
			return nil, err
		}
		used := videoUsage(q.Settings)
		return map[string]any{"Cache": q.Settings.cacheState(used), "VideoUsed": used}, nil
	case "settings":
		v, err := readSettings()
		var notice string
		if err != nil {
			notice = err.Error()
		}
		dir, _ := defaults().directory()
		used := videoUsage(v)
		return map[string]any{"Values": v, "DefaultDir": dir, "Notice": notice, "VideoUsed": used, "Cache": v.cacheState(used)}, nil
	case "save-settings":
		return saveSettings(q.Settings)
	case "pick-directory":
		return folderDialog()
	case "switch", "profiles", "export", "import", "forget":
		return accounts(q)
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
		switch q.Op {
		case "switch-lane":
			return s.switchLane(q.Offset)
		case "finish":
			return s.finish(), nil
		case "stats":
			s.playbackState(q.Paused, q.Seeking)
			if q.Ready && !q.Paused && !q.Seeking {
				s.buffer(q)
			}
			return s.snapshot(), nil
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
	switch q.Op {
	case "history":
		h, e := history(c, q.Offset)
		if e != nil {
			return nil, errors.New("读取本机统计失败，请检查磁盘空间及配置目录权限")
		}
		return h, nil
	case "warm-episode":
		return c.warmEpisode(q)
	case "playlist":
		return c.episodeList(q.Series)
	case "preview":
		return c.preview(), nil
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
		return c.detail(q.ID)
	case "favorite":
		method := "POST"
		if q.Offset == 0 {
			method = "DELETE"
		}
		err := c.request(c.ctx, c.path()+"/FavoriteItems/"+url.PathEscape(q.ID), nil, nil, method)
		if err == nil {
			c.pages.reset()
		}
		return true, err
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
				_ = c.call(ctx, "/Sessions/Logout", struct{}{}, nil)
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
	if c.network.active.Load().plain() {
		endPreconnect := c.node.begin()
		defer endPreconnect()
	}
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
	start := time.Now()
	series := seriesID(c, q.Series)
	type loaded struct {
		options seriesOptions
		used    int64
	}
	pre := make(chan loaded, 1)
	go func() { v, used := preferences(c, series, prefs.QuotaGiB); pre <- loaded{v, used} }()
	var data info
	if err := c.call(context.Background(), "/Items/"+url.PathEscape(q.ID)+"/PlaybackInfo", params, &data); err != nil {
		return nil, err
	}
	ms := time.Since(start).Milliseconds()
	for _, src := range data.MediaSources {
		if q.Source != "" && src.Id != q.Source {
			continue
		}
		if src.DirectStreamUrl == "" {
			args := url.Values{"Static": {"true"}, "MediaSourceId": {src.Id}, "PlaySessionId": {data.PlaySessionId}, "DeviceId": {c.device}, "StartTimeTicks": {strconv.FormatInt(q.Position, 10)}}
			src.DirectStreamUrl = "/emby/Videos/" + url.PathEscape(q.ID) + "/stream?" + args.Encode()
		}
		target, err := c.resolveURL(src.DirectStreamUrl, true)
		if err != nil {
			return nil, err
		}
		key := videoKey(c, q, src)
		restore := time.Now()
		retireCancelled(key)
		d := prefs.openCache(dir, key)
		ctx, cancel := context.WithCancel(context.Background())
		s := &stream{cacheKey: key, log: newPlayLog(c, q, src.Id), ctx: ctx, cancel: cancel, cache: d, prefs: prefs, bitrate: src.Bitrate, sizeHint: src.Size, c: c, start: time.Now(), original: target, resume: q.Position > 0, stats: metrics{InfoMs: ms}}
		p := playback{AutoNext: prefs.AutoNext, Intro: prefs.Intro, Credits: prefs.Credits, dir: dir, Speed: prefs.Speed, Jump: prefs.Jump, Software: prefs.Software, Fullscreen: prefs.Fullscreen, Key: seq.Add(1), item: q.ID, source: src.Id, session: data.PlaySessionId, Container: src.Container, Duration: src.RunTimeTicks, subs: map[int]track{}, mu: &sync.Mutex{}}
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
		p.AudioDelay, p.SubDelay = prior.options.AudioDelay, prior.options.SubDelay
		p.SleepMinutes, p.EpisodeLimit, p.QuotaGiB, p.Keys = prefs.SleepMinutes, prefs.EpisodeLimit, prefs.QuotaGiB, prefs.Keys
		p.AutoIntro, p.AutoCredits = prefs.AutoIntro, prefs.AutoCredits
		detail := q.Chapters
		if len(data.Chapters) > 0 && (src.ItemId == "" || src.ItemId == q.ID) {
			detail = playbackChapters(source{Chapters: data.Chapters}, detail)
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
		s.restoreVideo(src)
		s.cacheStatus()
		s.stats.CacheMs = time.Since(restore).Milliseconds()
		// The first GET provides both the real file size and useful bytes.
		buf := [1]byte{}
		if _, err = s.readAt(buf[:], 0); err != nil {
			s.close()
			return nil, err
		}
		p.Size = s.size
		p.Plan = s.stats.Plan
		live.Store(p.Key, s)
		return p, nil
	}
	return nil, errors.New("选中的版本不存在或不可播放")
}
func (s *stream) report(q command) error {
	p := s.session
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
	if err := s.c.call(ctx, path, body, nil); err != nil {
		return err
	}
	if saved != nil {
		return errors.New("写入本机统计失败，请检查配置目录和磁盘空间")
	}
	return nil
}
func (s *stream) external(index int) (any, error) {
	tr, ok := s.session.subs[index]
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
