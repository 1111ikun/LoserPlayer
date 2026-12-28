package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type chapter struct {
	Name, MarkerType, ImageTag string
	Title                      string `json:",omitempty"`
	DisplayTitle               string `json:",omitempty"`
	StartPositionTicks         int64
	ChapterIndex               *int
	EndPositionTicks           int64 `json:",omitempty"`
}
type track struct {
	Width, Height, BitDepth                                                      int
	BitRate                                                                      int64
	RealFrameRate, AverageFrameRate                                              json.RawMessage
	Channels                                                                     int
	IsForced                                                                     bool
	Type, Language, DisplayTitle, Title, Codec                                   string
	VideoRange, VideoRangeType, CodecTag, Profile, ColorTransfer, VideoDoViTitle string
	DvProfile                                                                    json.RawMessage `json:",omitempty"`
	Index                                                                        int
	IsExternal, IsDefault                                                        bool
	DeliveryUrl                                                                  string `json:",omitempty"`
	DeliveryMethod, SubtitleLocationType                                         string
}
type source struct {
	// Standard Emby capability fields. Some servers omit them entirely.
	Protocol                                            string `json:",omitempty"`
	IsRemote                                            bool   `json:",omitempty"`
	IsInfiniteStream                                    bool   `json:",omitempty"`
	RequiresOpening                                     bool   `json:",omitempty"`
	SupportsDirectStream                                bool   `json:",omitempty"`
	Chapters                                            []chapter
	ETag, DateModified                                  string
	Id, ItemId, Name, Container                         string
	Size, Bitrate, RunTimeTicks                         int64
	MediaStreams                                        []track
	DirectStreamUrl, MediaStationRoute                  string
	DefaultAudioStreamIndex, DefaultSubtitleStreamIndex *int
}
type info struct {
	Chapters      []chapter
	MediaSources  []source
	PlaySessionId string
}
type credit struct{ Id, Name, Role, Type, PrimaryImageTag string }

type item struct {
	// The banner may point to a parent series. Never mutate episode UserData.
	BannerFavorite                                        *bool           `json:",omitempty"`
	Status                                                string          `json:",omitempty"`
	ServerLabel                                           string          `json:",omitempty"`
	SourceCount                                           int             `json:",omitempty"`
	CrossKey                                              string          `json:",omitempty"`
	Draft                                                 *trackSelection `json:",omitempty"`
	ProviderIds                                           providerIDs     `json:",omitempty"`
	ResumeSourceId                                        string          `json:",omitempty"`
	PreferredSourceId                                     string          `json:",omitempty"`
	LocalPositionTicks                                    int64           `json:",omitempty"`
	PrimaryImageItemId, ParentThumbImageTag               string          `json:",omitempty"`
	ChildCount                                            int             `json:",omitempty"`
	Chapters                                              []chapter       `json:",omitempty"`
	IsMissing, IsVirtualItem                              bool            `json:",omitempty"`
	LocationType                                          string          `json:",omitempty"`
	People                                                []credit        `json:",omitempty"`
	SeasonId, OfficialRating, OriginalTitle, PremiereDate string          `json:",omitempty"`
	Role, PrimaryImageTag, CollectionType                 string          `json:",omitempty"`
	Id, Name, Type                                        string
	SeriesName, Overview                                  string            `json:",omitempty"`
	SeriesId, SeriesPrimaryImageTag                       string            `json:",omitempty"`
	ParentLogoItemId, ParentLogoImageTag                  string            `json:",omitempty"`
	ParentBackdropItemId, ParentThumbItemId               string            `json:",omitempty"`
	ImageTags                                             map[string]string `json:",omitempty"`
	BackdropImageTags, ParentBackdropImageTags, Genres    []string          `json:",omitempty"`
	CommunityRating                                       float64           `json:",omitempty"`
	IndexNumberEnd                                        int               `json:",omitempty"`
	IndexNumber, ParentIndexNumber                        int
	ProductionYear                                        int   `json:",omitempty"`
	RunTimeTicks                                          int64 `json:",omitempty"`
	UserData                                              struct {
		PlaybackPositionTicks int64
		UnplayedItemCount     int
		Played                bool
		HideFromResume        bool
		IsFavorite            bool
	}
	MediaSources []source `json:",omitempty"`
	MediaStreams []track  `json:",omitempty"`
}

func (m *item) sanitize() {
	m.MediaStreams = nil
	for i := range m.MediaSources {
		m.MediaSources[i].DirectStreamUrl = ""
		for j := range m.MediaSources[i].MediaStreams {
			m.MediaSources[i].MediaStreams[j].DeliveryUrl = ""
		}
	}
}
func (c *client) path() string { return "/Users/" + url.PathEscape(c.user) }

type itemPage struct {
	Items            []item
	TotalRecordCount int
}

func (c *client) browse(q command) (any, error) {
	if q.Kind == "banner-series" {
		return c.bannerSeries(q.ID)
	}
	if q.Kind == "season-reverse" {
		return c.reverseSeason(q)
	}
	if q.Kind == "favorites" {
		return c.favorites(q)
	}
	return c.query(q, "")
}

func (c *client) query(q command, types string) (*itemPage, error) {
	args := url.Values{"UserId": {c.user}, "Limit": {"24"}, "StartIndex": {strconv.Itoa(max(0, q.Offset))}, "Fields": {"Overview,ProductionYear,RunTimeTicks,UserData"}}
	path := c.path() + "/Items"
	switch q.Kind {
	case "resume", "home-resume":
		args.Set("Limit", "20")
		args.Set("EnableTotalRecordCount", "true")
		// The dedicated endpoint respects HideFromResume on Emby 4.8.
		// IsResumable alone may include manually hidden videos.
		path += "/Resume"
		args.Set("MediaTypes", "Video")
		args.Set("Fields", "SeriesName,SeriesId,ParentIndexNumber,IndexNumber,ProductionYear,RunTimeTicks,UserData")
		if q.Kind == "home-resume" {
			args.Set("Limit", "8")
		}
	case "views":
		// Views is the user's complete ordered library list, not a page
		// of movies. Do not cap a large server at 24 libraries.
		path = c.path() + "/Views"
		args = url.Values{}
	case "home-art":
		// Android requests this small metadata-only page when the recent
		// items cannot fill the carousel. Keep it separate from /Latest and
		// its offline snapshot. Some servers ignore ImageTypes or Limit.
		args.Set("Recursive", "true")
		args.Set("IncludeItemTypes", "Movie,Series")
		args.Set("ImageTypes", "Backdrop")
		args.Set("Fields", "Genres,ProductionYear,RunTimeTicks,UserData,ProviderIds")
		args.Set("SortBy", "DateCreated")
		args.Set("SortOrder", "Descending")
		args.Set("EnableTotalRecordCount", "false")
		args.Set("Limit", "16")
	case "latest", "shelf":
		path += "/Latest"
		if q.Kind == "shelf" {
			args.Set("ParentId", q.ID)
			args.Set("Limit", "12")
		}
		args.Set("IncludeItemTypes", "Movie,Episode,Series")
		if q.Kind == "latest" {
			args.Set("Fields", "SeriesName,SeriesId,Overview,Genres,ProductionYear,RunTimeTicks,UserData")
		} else {
			args.Set("Fields", "SeriesName,SeriesId,ProductionYear,RunTimeTicks,UserData")
		}
		args.Set("Fields", args.Get("Fields")+",ProviderIds")
		args.Set("GroupItems", "true")
	case "series", "detail-seasons":
		path = "/Shows/" + url.PathEscape(q.ID) + "/Seasons"
		if q.Kind == "detail-seasons" {
			args.Del("Limit")
			args.Set("Fields", "UserData,ChildCount")
		}
	case "playlist":
		path = "/Shows/" + url.PathEscape(q.Series) + "/Episodes"
		args.Set("Limit", strconv.Itoa(episodePageSize))
		args.Set("Fields", "SeriesId,SeasonId,ParentIndexNumber,IndexNumber")
		args.Set("EnableImages", "false")
		args.Set("EnableUserData", "false")
		args.Set("IsMissing", "false")
	case "episode-page":
		if q.Series == "" {
			return nil, errors.New("缺少剧集 ID")
		}
		path = "/Shows/" + url.PathEscape(q.Series) + "/Episodes"
		if q.ID != "" {
			args.Set("SeasonId", q.ID)
		}
		size, _ := strconv.Atoi(q.Text)
		if size < 1 || size > 20 {
			size = 20
		}
		args.Set("Limit", strconv.Itoa(size))
		args.Set("IsMissing", "false")
		args.Set("EnableTotalRecordCount", "true")
		args.Set("Fields", "SeriesName,SeriesId,ParentIndexNumber,IndexNumber,SeasonId,RunTimeTicks,UserData")
	case "season":
		args.Set("EnableTotalRecordCount", "true")
		path = "/Shows/" + url.PathEscape(q.Series) + "/Episodes"
		if q.ID != "" {
			args.Set("SeasonId", q.ID)
		}
	case "similar":
		path = "/Items/" + url.PathEscape(q.ID) + "/Similar"
		args.Set("Limit", "12")
	case "person":
		// ParentId scopes a query to a library/folder. A person is neither:
		// Emby can reject that parent and MG will filter out every credit.
		args.Set("Recursive", "true")
		args.Set("IncludeItemTypes", "Movie,Series")
		args.Set("EnableTotalRecordCount", "true")
		if id := strings.TrimSpace(q.ID); id != "" {
			args.Set("PersonIds", id)
		} else if name := strings.TrimSpace(q.Text); name != "" {
			args.Set("Person", name)
		} else {
			return nil, errors.New("缺少演职人员信息")
		}
		args.Set("SortBy", "DateCreated")
		args.Set("SortOrder", "Descending")
	case "favorites":
		args.Set("Recursive", "true")
		args.Set("Filters", "IsFavorite")
		args.Set("IsFavorite", "true")
		args.Set("IncludeItemTypes", types)
	case "search", "library":
		args.Set("Recursive", "true")
		args.Set("IncludeItemTypes", "Movie,Series,Video")
		if q.Kind == "search" {
			args.Set("SearchTerm", q.Text)
		} else {
			args.Set("ParentId", q.ID)
		}
		args.Set("SortBy", "DateCreated")
		args.Set("SortOrder", "Descending")
		args.Set("EnableTotalRecordCount", "true")
		if q.Kind == "library" {
			applyFilter(args, q.Text)
		} else {
			args.Del("SortBy")
			args.Del("SortOrder")
		}
	default:
		return nil, errors.New("无法识别的浏览方式")
	}
	if len(args) > 0 {
		path += "?" + args.Encode()
	}
	getPage := func(path string) (itemPage, error) {
		var page itemPage
		var raw json.RawMessage
		if err := c.call(c.ctx, path, nil, &raw); err != nil {
			return page, err
		}
		if len(raw) > 0 && raw[0] == '[' {
			if err := json.Unmarshal(raw, &page.Items); err != nil {
				return page, errors.New("无法解析影片列表")
			}
			if q.Kind != "resume" || len(page.Items) > 20 {
				page.TotalRecordCount = len(page.Items)
			}
		} else if json.Unmarshal(raw, &page) != nil {
			return page, errors.New("无法解析媒体库")
		}
		if q.Kind == "resume" {
			// Some compatible servers return the entire collection despite Limit.
			if len(page.Items) > 20 {
				start := 0
				if len(page.Items) >= page.TotalRecordCount {
					page.TotalRecordCount = len(page.Items)
					start = min(max(0, q.Offset), len(page.Items))
				}
				page.Items = page.Items[start:min(start+20, len(page.Items))]
			}
			if page.TotalRecordCount == 0 {
				page.TotalRecordCount = q.Offset + len(page.Items)
				if len(page.Items) == 20 {
					page.TotalRecordCount++
				}
			}
		}
		return page, nil
	}
	page, err := getPage(path)
	if q.Kind == "resume" {
		repeated := func() bool {
			return q.Offset >= 20 && len(page.Items) > 0 && c.pages.repeatedResume(q.Offset, page.Items[0].Id)
		}
		// Do not retry authentication, throttling, or network errors.
		if err == apiStatus(400) || err == apiStatus(404) || err == apiStatus(405) || err == apiStatus(501) || err == nil && repeated() {
			args.Set("Recursive", "true")
			args.Set("Filters", "IsResumable")
			args.Set("SortBy", "DatePlayed")
			args.Set("SortOrder", "Descending")
			page, err = getPage(c.path() + "/Items?" + args.Encode())
			if err == nil && repeated() {
				return nil, errors.New("服务器未返回新的续播记录，请刷新列表")
			}
		}
	}
	if err != nil {
		return nil, err
	}
	if q.Kind == "search" {
		exactFirst(page.Items, q.Text)
	}
	if q.Kind == "views" {
		orderViews(page.Items, c.viewOrder)
	}
	// Some Emby-compatible servers ignore pagination and return the entire season.
	if q.Kind == "episode-page" {
		// Some servers return a full season despite StartIndex. Some return
		// a fixed-size page (e.g. 24) starting at the requested offset.
		take, _ := strconv.Atoi(args.Get("Limit"))
		if len(page.Items) > take {
			start := 0
			if len(page.Items) >= page.TotalRecordCount {
				page.TotalRecordCount = len(page.Items)
				start = min(max(0, q.Offset), len(page.Items))
			}
			page.Items = page.Items[start:min(start+take, len(page.Items))]
		}
	}
	if q.Kind == "season" && len(page.Items) > 24 {
		start := 0
		if page.TotalRecordCount <= len(page.Items) {
			page.TotalRecordCount = len(page.Items)
			start = min(max(0, q.Offset), len(page.Items))
		}
		page.Items = page.Items[start:min(start+24, len(page.Items))]
	}
	if q.Kind == "home-art" {
		rows := page.Items[:0]
		for _, it := range page.Items {
			if it.Id == "" || (it.Type != "Movie" && it.Type != "Series") ||
				(len(it.BackdropImageTags) == 0 && it.ImageTags["Thumb"] == "" && it.ImageTags["Primary"] == "" && it.PrimaryImageTag == "") {
				continue
			}
			rows = append(rows, it)
			if len(rows) == 16 {
				break
			}
		}
		page.Items, page.TotalRecordCount = rows, len(rows)
	}
	if q.Kind == "latest" || q.Kind == "shelf" {
		// Emby may return an array of episodes; preserve ordering and open
		// the first actual item, not an invented server-specific series id.
		seen := make(map[string]bool)
		rows := page.Items[:0]
		for _, it := range page.Items {
			key := it.Id
			if it.Type == "Episode" && it.SeriesId != "" {
				key = it.SeriesId
			}
			if it.Id == "" || seen[key] {
				continue
			}
			rows = append(rows, it)
			seen[key] = true
			if len(rows) == 24 {
				break
			}
		}
		page.Items = rows
		page.TotalRecordCount = len(rows)
	}
	for i := range page.Items {
		page.Items[i].LocalPositionTicks = 0
		// Some servers include full detail fields despite Fields. Keep only
		// card data in the list cache and across the native UI bridge.
		page.Items[i].People = nil
		page.Items[i].Chapters = nil
		page.Items[i].MediaSources = nil
		page.Items[i].sanitize()
	}
	if q.Kind == "latest" && c.saved.Load() {
		go c.saveHome(page.Items)
	}
	return &page, nil
}

// Warm only the read-only metadata. PlaybackInfo can allocate a session or
// issue short-lived links, so request that only on an explicit user action.
func (c *client) metadata(id string) (item, error) {
	raw, err := c.pages.get(pageKey{kind: "metadata", id: id}, func() (any, error) {
		var it item
		err := c.call(c.ctx, c.path()+"/Items/"+url.PathEscape(id)+"?Fields=MediaSources,MediaStreams,Overview,UserData,Genres,People,OriginalTitle,Chapters,ProviderIds,Status,SeriesId,SeriesName,ParentIndexNumber,IndexNumber,ProductionYear,RunTimeTicks", nil, &it)
		for i := range it.MediaSources {
			it.MediaSources[i].DirectStreamUrl = ""
			src := &it.MediaSources[i]
			if len(src.Chapters) > 0 && (src.ItemId == "" || src.ItemId == it.Id) {
				src.Chapters = playbackChapters(*src, it.Chapters)
			}
		}
		return it, err
	})
	if err != nil {
		return item{}, err
	}
	it := raw.(item)
	// mergeTracks allocates fresh slices below. Don't mutate the shared snapshot.
	it.MediaSources = append([]source(nil), it.MediaSources...)
	return it, nil
}

// A details screen may expose versions without their stream lists. Only
// ask about the selected one. Never return direct or subtitle URLs to UI.
func (c *client) sourceTracks(q command) (any, error) {
	if q.ID == "" || q.Source == "" {
		return nil, errors.New("缺少版本信息")
	}
	return c.pages.get(pageKey{kind: "source-info", id: q.ID, text: q.Source}, func() (any, error) {
		var res info
		if err := c.call(c.ctx, "/Items/"+url.PathEscape(q.ID)+"/PlaybackInfo", map[string]any{"UserId": c.user, "IsPlayback": false, "MediaSourceId": q.Source}, &res); err != nil {
			return nil, err
		}
		for _, v := range res.MediaSources {
			if v.Id != q.Source {
				continue
			}
			v.MediaStreams = mergeTracks(v.MediaStreams, nil)
			v.DirectStreamUrl = ""
			for i := range v.MediaStreams {
				v.MediaStreams[i].DeliveryUrl = ""
			}
			return v, nil
		}
		return nil, errors.New("找不到该版本的音轨信息")
	})
}
func (c *client) ensureSources(ctx context.Context, it *item) error {
	if len(it.MediaSources) == 0 && it.Type != "Series" && it.Type != "Season" && it.Type != "Person" {
		var data info
		err := c.call(ctx, "/Items/"+url.PathEscape(it.Id)+"/PlaybackInfo", map[string]any{"UserId": c.user, "IsPlayback": false}, &data)
		if err != nil {
			return err
		}
		it.MediaSources = data.MediaSources
	}
	return nil
}

func (c *client) detail(id string) (any, error) {
	it, hit := c.next.detail(id)
	var err error
	if !hit {
		it, err = c.metadata(id)
	}
	if err != nil {
		return nil, err
	}
	if err = c.ensureSources(c.ctx, &it); err != nil {
		return nil, err
	}
	for i := range it.MediaSources {
		src := &it.MediaSources[i]
		if len(it.MediaSources) == 1 {
			src.MediaStreams = mergeTracks(src.MediaStreams, it.MediaStreams)
		} else {
			src.MediaStreams = mergeTracks(src.MediaStreams, nil)
		}
	}
	c.pages.Lock()
	it.UserData.HideFromResume = it.UserData.HideFromResume || c.pages.hidden[id]
	c.pages.Unlock()
	c.pages.applyFavorite(&it)
	it.PreferredSourceId, it.ResumeSourceId = "", ""
	if it.Type == "Episode" && len(it.MediaSources) > 1 {
		if v := c.preferredVersion(it.SeriesId); v != nil {
			if i := v.choose(it.MediaSources); i >= 0 {
				it.PreferredSourceId = it.MediaSources[i].Id
			}
		}
	}
	c.lastDetail.store(id, it.MediaSources)
	if len(it.MediaSources) > 0 && c.network.active.Load().plain() {
		c.node.prime(c.ctx)
	}
	it.sanitize()
	it.LocalPositionTicks = 0
	if len(it.MediaSources) > 0 && c.loginID != 0 {
		items := []item{it}
		c.localPositions(items)
		it = items[0]
	}
	return it, nil
}

var errNotFound = errors.New("资源 HTTP 404")

func (c *client) asset(ctx context.Context, path string, limit int64) ([]byte, error) {
	return c.fetchAsset(ctx, path, limit, nil)
}

func (c *client) fetchAsset(ctx context.Context, path string, limit int64, record *imageRecord) ([]byte, error) {
	return c.transferAsset(ctx, path, limit, record, nil)
}
func (c *client) transferAsset(ctx context.Context, path string, limit int64, record *imageRecord, dst io.Writer) ([]byte, error) {
	// A nil image record denotes a playback sidecar (including PGS/SUP).
	playback := record == nil
	u, err := c.resolveURL(path, playback)
	if err != nil {
		return nil, err
	}
	timeout := 10 * time.Second
	if dst != nil {
		timeout = 90 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for i := 0; i < 4; i++ {
		req, e := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
		if e != nil {
			return nil, errors.New("资源地址错误")
		}
		req.Header.Set("User-Agent", agent)
		if i == 0 && c.isAPI(u) {
			c.authorize(req)
			if record == nil && (strings.Contains(u.Path, "/api/subtitles/") || strings.Contains(u.Path, "/Subtitles/")) {
				// MG's browser route otherwise converts styled sidecars to VTT.
				// Never add this opt-in on a redirect or to an external CDN.
				req.Header.Set("X-Loser-Subtitle-Format", "original")
			}
			if record != nil && record.validator != "" {
				req.Header.Set("If-None-Match", record.validator)
			}
		}
		// The only non-image assets here are external playback subtitles.
		if record == nil {
			req = mediaRequest(req)
		}
		resp, e := c.http.Do(req)
		if e != nil {
			return nil, errors.New("资源加载失败")
		}
		if resp.StatusCode == http.StatusNotModified && req.Header.Get("If-None-Match") != "" {
			resp.Body.Close()
			return record.data, nil
		}
		if resp.StatusCode == 200 {
			if record != nil {
				cc := strings.ToLower(resp.Header.Get("Cache-Control"))
				record.save = !strings.Contains(cc, "no-store")
				record.validator = ""
				if strings.Contains(cc, "no-cache") || strings.Contains(cc, "max-age=0") {
					record.validator = resp.Header.Get("ETag")
					record.save = record.save && record.validator != "" && i == 0
				}
			}
			defer resp.Body.Close()
			if dst != nil {
				if resp.ContentLength > limit {
					return nil, errors.New("图形字幕超过 256 MiB")
				}
				n, e := io.Copy(dst, io.LimitReader(resp.Body, limit+1))
				if errors.Is(e, errSubtitleSpace) {
					return nil, e
				}
				if e != nil || n > limit {
					return nil, errors.New("图形字幕下载失败或超过 256 MiB")
				}
				return nil, nil
			}
			return readLimited(resp.Body, limit)
		}
		resp.Body.Close()
		if resp.StatusCode == 404 {
			return nil, errNotFound
		}
		if !strings.HasPrefix(resp.Status, "3") {
			return nil, fmt.Errorf("资源 HTTP %d", resp.StatusCode)
		}
		loc, e := resp.Location()
		if e != nil || !mediaTarget(loc) || (!playback && !allowedTarget(u, loc)) {
			return nil, errors.New("资源重定向错误")
		}
		u = loc
	}
	return nil, errors.New("重定向次数过多")
}
