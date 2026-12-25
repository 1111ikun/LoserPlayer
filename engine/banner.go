package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Keep only canonical public work IDs. Never send arbitrary metadata as a filter.
// An unexpected provider type must never make the library fail to parse.
type providerIDs map[string]string

func (ids *providerIDs) UnmarshalJSON(b []byte) error {
	*ids = nil
	var fields map[string]json.RawMessage
	if json.Unmarshal(b, &fields) != nil {
		return nil
	}
	for name, raw := range fields {
		var value string
		if json.Unmarshal(raw, &value) != nil {
			var n json.Number
			if json.Unmarshal(raw, &n) != nil {
				continue
			}
			value = n.String()
		}
		value = strings.TrimSpace(value)
		var key string
		switch strings.ToLower(name) {
		case "tmdb", "tvdb":
			n, err := strconv.ParseUint(value, 10, 32)
			if err != nil || n == 0 {
				continue
			}
			key = "Tmdb"
			if strings.EqualFold(name, "tvdb") {
				key = "Tvdb"
			}
			value = strconv.FormatUint(n, 10)
		case "imdb":
			if !imdbWork.MatchString(value) {
				continue
			}
			key = "Imdb"
		default:
			continue
		}
		if *ids == nil {
			*ids = providerIDs{}
		}
		(*ids)[key] = value
	}
	return nil
}

var (
	imdbWork       = regexp.MustCompile(`^tt[0-9]{6,12}$`)
	tmdbPath       = regexp.MustCompile(`^/[a-zA-Z0-9_-]{1,100}\.(jpg|png)$`)
	tmdbCredential = regexp.MustCompile(`^([a-fA-F0-9]{32}|[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+)$`)
	errBanner      = errors.New("未能取得高清横图")
	tmdbSlots      = make(chan struct{}, 2)
)

// Both hosts are constants. Never follow a redirect with API credentials,
// include Emby headers, or interpret a poster path as an arbitrary URL.
func (c *client) tmdbGet(ctx context.Context, endpoint, key string, limit int64) ([]byte, bool, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil {
		return nil, false, errBanner
	}
	if key != "" {
		if req.URL.Host != "api.themoviedb.org" || req.URL.Scheme != "https" {
			return nil, false, errBanner
		}
		if strings.Contains(key, ".") {
			req.Header.Set("Authorization", "Bearer "+key)
		} else {
			q := req.URL.Query()
			q.Set("api_key", key)
			req.URL.RawQuery = q.Encode()
		}
	}
	req.Header.Set("User-Agent", agent)
	resp, e := c.http.Do(req)
	if e != nil {
		return nil, false, errBanner
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode == 429 {
		delay := time.Minute
		if seconds, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil {
			delay = time.Duration(max(60, min(seconds, 3600))) * time.Second
		}
		c.tmdbAfter.Store(time.Now().Add(delay).Unix())
	}
	if resp.StatusCode != http.StatusOK || resp.ContentLength > limit {
		return nil, false, errBanner
	}
	data, e := readLimited(resp.Body, limit)
	if e != nil {
		return nil, false, errBanner
	}
	cc := strings.ToLower(resp.Header.Get("Cache-Control"))
	return data, !strings.Contains(cc, "no-store") && !strings.Contains(cc, "no-cache") && !strings.Contains(cc, "max-age=0"), nil
}

type backdropImage struct {
	Path          string `json:"file_path"`
	Width, Height int
	Language      string `json:"iso_639_1"`
}

// Prefer text-free backdrops, then the largest usable one in TMDB order.
func backdropPath(images []backdropImage) string {
	var best backdropImage
	for _, pic := range images {
		if pic.Width < 960 || pic.Height <= 0 || pic.Width <= pic.Height || pic.Width > 6000 || pic.Height > 3600 || int64(pic.Width)*int64(pic.Height) > 12_000_000 || !tmdbPath.MatchString(pic.Path) {
			continue
		}
		if best.Path == "" || (best.Language != "" && pic.Language == "") || (best.Language == "") == (pic.Language == "") && pic.Width > best.Width {
			best = pic
		}
	}
	return best.Path
}

func validBackdrop(data []byte) bool {
	cfg, _, e := image.DecodeConfig(bytes.NewReader(data))
	return e == nil && cfg.Width > cfg.Height && cfg.Height > 0 && cfg.Width <= 6000 && cfg.Height <= 3600 && int64(cfg.Width)*int64(cfg.Height) <= 12_000_000
}

func (c *client) tmdbBanner(q command, token string, limit int64, record *imageRecord) ([]byte, error) {
	if time.Now().Unix() < c.tmdbAfter.Load() {
		return nil, errBanner
	}
	ctx, cancel := context.WithTimeout(c.ctx, 3500*time.Millisecond)
	defer cancel()
	select {
	case tmdbSlots <- struct{}{}:
		defer func() { <-tmdbSlots }()
	case <-ctx.Done():
		return nil, errBanner
	}
	if time.Now().Unix() < c.tmdbAfter.Load() {
		return nil, errBanner
	}
	media, expected := "movie", "Movie"
	if q.Kind == "TMDBSeries" {
		media, expected = "tv", "Series"
	}
	id := q.Text
	if id == "" {
		// An episode's own TMDB ID can denote a different record. Ask for
		// the series by its Emby ID, never the episode or the season.
		var meta struct {
			Id, Type    string
			ProviderIds providerIDs
		}
		if q.ID == "." || q.ID == ".." || strings.ContainsAny(q.ID, "/\\") {
			return nil, errBanner
		}
		if e := c.call(ctx, c.path()+"/Items/"+url.PathEscape(q.ID)+"?Fields=ProviderIds", nil, &meta); e != nil || meta.Id != q.ID || meta.Type != expected {
			return nil, errBanner
		}
		id = meta.ProviderIds["Tmdb"]
	}
	n, e := strconv.ParseUint(id, 10, 32)
	if e != nil || n == 0 {
		return nil, errBanner
	}
	body, _, e := c.tmdbGet(ctx, "https://api.themoviedb.org/3/"+media+"/"+id+"/images", token, 2*mib)
	var result struct {
		ID        uint64
		Backdrops []backdropImage
	}
	if e != nil || json.Unmarshal(body, &result) != nil || result.ID != n {
		return nil, errBanner
	}
	path := backdropPath(result.Backdrops)
	if path == "" {
		return nil, errBanner
	}
	data, save, e := c.tmdbGet(ctx, "https://image.tmdb.org/t/p/original"+path, "", limit)
	if e != nil || !validBackdrop(data) {
		return nil, errBanner
	}
	record.save = save
	return data, nil
}
