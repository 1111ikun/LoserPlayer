package main

import (
	"container/list"
	"context"
	"errors"
	"net/url"
	"runtime"
	"runtime/debug"
	"strconv"
	"sync"
	"time"
)

// Encoded bytes only. Lifetime and in-flight requests belong to one login.
type artEntry struct {
	path    string
	done    chan struct{}
	data    []byte
	err     error
	expires time.Time
	el      *list.Element
}
type artworkCache struct {
	sync.Mutex
	entries map[string]*artEntry
	order   list.List
	bytes   int
	dir     string
}

func (a *artworkCache) remove(e *artEntry) {
	delete(a.entries, e.path)
	a.order.Remove(e.el)
	a.bytes -= len(e.data)
}

// Evict only completed entries. In-flight requests have no element in order
// and can finish normally even if the window is restored during a trim.
func (a *artworkCache) trimLocked(maxBytes int) {
	for a.order.Len() > 1200 || a.bytes > maxBytes {
		a.remove(a.order.Back().Value.(*artEntry))
	}
}

func trimTrayImages(login int64) {
	c := current.Load()
	if c == nil || c.loginID != login {
		return
	}
	c.links.Lock()
	clients := []*client{c}
	for _, p := range c.links.peers {
		clients = append(clients, p)
	}
	c.links.Unlock()
	for i, client := range clients {
		a := &client.art
		a.Lock()
		// Keep a small compressed tier for rapid restore and memory-only mode.
		budget := 8 * mib
		if i != 0 {
			budget = 2 * mib
		}
		a.trimLocked(budget)
		a.Unlock()
	}
	// This command runs once on a background thread after the browser has
	// been parked. Avoid forcing a collection during video playback.
	idle := true
	live.Range(func(_, _ any) bool { idle = false; return false })
	if idle {
		debug.FreeOSMemory()
	}
}

func (c *client) artwork(q command) ([]byte, error) {
	width, limit := 640, 3*mib
	// Keep the encoded and decoded tiers aligned. A 640x960 portrait
	// supplies a 320dp poster at 2x without requesting an original.
	if cacheDevice.encoded <= 12 {
		width = 480
	}
	remote := q.Kind == "TMDBMovie" || q.Kind == "TMDBSeries"
	var token string
	if remote {
		networkMu.Lock()
		if db, e := loadNetwork(); e == nil {
			token = db.TMDB[serverKey(c.root)]
		}
		networkMu.Unlock()
		if token == "" {
			return nil, errBanner
		}
	}
	if q.Offset == 1 {
		width = 960
		if cacheDevice.encoded <= 12 {
			width = 704
		}
	}
	if q.Offset == 2 {
		width, limit = 2048, 6*mib
		if cacheDevice.encoded <= 12 {
			width = 1280
		}
	}
	if q.Offset == 4 {
		width = 256
	}
	switch q.Kind {
	case "TMDBMovie", "TMDBSeries":
		limit = 10 * mib
	case "Primary", "Thumb", "Backdrop":
	case "Logo":
		// Only ask for logos advertised by this library. Preserve the alpha
		// channel so title artwork can be composited over the backdrop.
		if q.Text == "" {
			return nil, errors.New("缺少片名图标记")
		}
		width, limit = 800, 2*mib
	case "Chapter":
		if q.Offset < 0 || q.Offset > 100000 || q.Text == "" {
			return nil, errors.New("无效章节")
		}
		width = 320
		q.Kind += "/" + strconv.Itoa(q.Offset)
	default:
		return nil, errors.New("无效图片类型")
	}
	if q.ID == "" {
		return nil, errors.New("无效图片 ID")
	}
	params := url.Values{"MaxWidth": {strconv.Itoa(width)}, "Format": {"jpg"}, "Quality": {"95"}}
	if q.Kind == "Backdrop" && q.Offset == 7 {
		// Request the library original without a resize or JPEG transcode.
		params = url.Values{}
		limit = 10 * mib
	}
	if q.Kind == "Logo" {
		params.Set("Format", "png")
	}
	if q.Text != "" {
		params.Set("Tag", q.Text)
	}
	path := "/emby/Items/" + url.PathEscape(q.ID) + "/Images/" + q.Kind + "?" + params.Encode()
	if remote {
		path = "tmdb-v1/" + q.Kind + "/" + url.PathEscape(q.ID) + "/" + q.Text
	}
	a := &c.art
	a.Lock()
	if a.entries == nil {
		a.entries = map[string]*artEntry{}
	}
	if e := a.entries[path]; e != nil {
		if e.el == nil && q.LocalOnly {
			a.Unlock()
			return nil, nil
		}
		if e.el == nil || time.Now().Before(e.expires) {
			if e.el != nil {
				a.order.MoveToFront(e.el)
			}
			a.Unlock()
			<-e.done
			return e.data, e.err
		}
		a.remove(e)
	}
	dir := a.dir
	file := c.imageFile(dir, path)
	if q.LocalOnly {
		a.Unlock()
		record := diskImage(file, q.Text != "", int64(limit))
		if record.validator != "" {
			return nil, nil
		}
		return record.data, nil
	}
	e := &artEntry{path: path, done: make(chan struct{})}
	a.entries[path] = e
	a.Unlock()
	record := diskImage(file, q.Text != "", int64(limit))
	data := record.data
	var err error
	if data == nil || record.validator != "" {
		if remote {
			data, err = c.tmdbBanner(q, token, int64(limit), &record)
		} else {
			ctx := c.ctx
			if q.Kind == "Backdrop" && q.Offset == 7 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
			}
			data, err = c.fetchAsset(ctx, path, int64(limit), &record)
			if q.Offset == 7 && q.Kind == "Backdrop" && err == nil && !validBackdrop(data) {
				data, err = nil, errBanner
			}
		}
	}
	a.Lock()
	e.data, e.err = data, err
	e.expires = time.Now().Add(30 * time.Minute)
	if q.Text == "" {
		e.expires = time.Now().Add(5 * time.Minute)
	}
	if err != nil {
		e.expires = time.Now().Add(15 * time.Second)
		if remote {
			e.expires = time.Now().Add(3 * time.Minute)
		}
	}
	e.el = a.order.PushFront(e)
	a.bytes += len(data)
	budget := int(cacheDevice.encoded * mib)
	if runtime.GOOS == "windows" {
		budget = min(budget, 24*mib)
		if c.parent != nil {
			budget = min(budget, 12*mib)
		}
	}
	a.trimLocked(budget)
	close(e.done)
	save := record.save && err == nil && file != "" && a.dir == dir
	a.Unlock()
	if save {
		saveImage(file, data, record.validator)
	}
	return data, err
}
