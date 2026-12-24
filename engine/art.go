package main

import (
	"container/list"
	"errors"
	"net/url"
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
func (c *client) artwork(q command) ([]byte, error) {
	width, limit := 480, 2*mib
	if q.Offset == 1 {
		width = 704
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
	params := url.Values{"MaxWidth": {strconv.Itoa(width)}, "Format": {"jpg"}, "Quality": {"90"}}
	if q.Kind == "Logo" {
		params.Set("Format", "png")
	}
	if q.Text != "" {
		params.Set("Tag", q.Text)
	}
	path := "/emby/Items/" + url.PathEscape(q.ID) + "/Images/" + q.Kind + "?" + params.Encode()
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
		data, err = c.fetchAsset(c.ctx, path, int64(limit), &record)
	}
	a.Lock()
	e.data, e.err = data, err
	e.expires = time.Now().Add(30 * time.Minute)
	if q.Text == "" {
		e.expires = time.Now().Add(5 * time.Minute)
	}
	if err != nil {
		e.expires = time.Now().Add(15 * time.Second)
	}
	e.el = a.order.PushFront(e)
	a.bytes += len(data)
	for a.order.Len() > 1200 || a.bytes > int(cacheDevice.encoded*mib) {
		a.remove(a.order.Back().Value.(*artEntry))
	}
	close(e.done)
	save := record.save && err == nil && file != "" && a.dir == dir
	a.Unlock()
	if save {
		saveImage(file, data, record.validator)
	}
	return data, err
}
