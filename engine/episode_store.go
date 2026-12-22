package main

import (
	"context"
	"os"
	"path/filepath"
	"time"
)

// One committed slot per cache directory, across all series and accounts.
// The bytes are ordinary video pages. A matching play can move the file
// into the regular cache without copying the video or keeping a signed URL.
const episodeSlot = "next-episode.lpvideo"
const episodePart = "next-episode.partial"

func episodeKey(c *client, q command, src source) string {
	return digest(seriesID(c, q.Series) + "\x00" + videoKey(c, q, src))
}

// The catalog lease serializes inspection, replacement, pruning and promotion.
// Do not displace regular playback data, including another process's file.
func episodeMatch(dir, key string, size int64) bool {
	path := filepath.Join(dir, episodeSlot)
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() || st.Size() > minVideoStore {
		return false
	}
	f, e := os.OpenFile(path, os.O_RDWR, 0600)
	if e != nil {
		return false
	}
	defer f.Close()
	if !lockVideo(f) {
		return false
	}
	d := disk{file: f, store: &videoFile{cap: minVideoStore}, count: (minVideoStore - indexLimit) / page, slots: map[int64]*cachedPage{}}
	idx, ok := d.loadIndex()
	return ok && idx.Episode == key && (size <= 0 || size == idx.Size) && d.through(0, min(4096, idx.Size), idx.Size) == min(4096, idx.Size)
}

func (c *client) promoteEpisode(root string, q command, src source) bool {
	if !q.DiskNext || q.Series == "" || q.Source == "" || q.Position != 0 || c.loginID == 0 || c.ctx.Err() != nil {
		return false
	}
	dir := filepath.Join(root, videoFolder)
	if _, err := os.Lstat(filepath.Join(dir, episodeSlot)); err != nil {
		return false
	}
	taken := false
	withCatalog(dir, func() {
		normal := filepath.Join(dir, videoKey(c, q, src)+".lpvideo")
		if _, err := os.Lstat(normal); !os.IsNotExist(err) || !episodeMatch(dir, episodeKey(c, q, src), episodeSize(src)) {
			return
		}
		taken = os.Rename(filepath.Join(dir, episodeSlot), normal) == nil
	})
	return taken
}

// Long episodes can fill the whole cache ring on small Android devices.
// Leave space for the current slot and one bounded write. Nothing is
// preallocated. Existing large cache files keep their original layout.
func (v settings) openPlaybackCache(root, key string, next bool) disk {
	d := v.openCache(root, key)
	if !next || d.store == nil || d.frozen {
		return d
	}
	headroom := int64(maxEpisodeHead + maxEpisodeTail + page + indexLimit)
	if st, err := os.Lstat(filepath.Join(d.store.dir, episodeSlot)); err == nil && st.Mode().IsRegular() {
		headroom += min(st.Size(), int64(minVideoStore))
	}
	limit := max(int64(minVideoStore), d.store.cap-headroom)
	if st, err := d.file.Stat(); err == nil && st.Size() <= limit-indexLimit {
		d.store.nextReserve = d.store.cap - limit
		d.count = (limit - indexLimit) / page
		d.budget = forwardBudget(limit, v.aheadLimit())
	}
	return d
}

// Reserve in the existing quota before opening the video. A speculative
// download may not evict another video or consume the free-space reserve.
func reserveEpisode(root, key string, v settings, budget int64) (d disk) {
	dir := filepath.Join(root, videoFolder)
	if os.MkdirAll(dir, 0700) != nil {
		return
	}
	withCatalog(dir, func() {
		path := filepath.Join(dir, episodePart)
		if st, err := os.Lstat(path); err == nil {
			if !st.Mode().IsRegular() || !discardVideo(videoEntry{path, st.Size(), st.ModTime()}) {
				return
			}
		}
		_, used := scanVideo(dir)
		free, ok := freeBytes(dir)
		need := budget + page + indexLimit
		if !ok || need > minVideoStore || used+need > v.videoLimit() || free < reserveSpace+diskMargin+need {
			return
		}
		f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if e != nil {
			return
		}
		if !lockVideo(f) || f.Truncate(need) != nil {
			f.Close()
			os.Remove(path)
			return
		}
		d = disk{file: f, store: &videoFile{dir: dir, cap: need, allowed: need - indexLimit, episode: key}, count: (4096 << 30) / page, slots: map[int64]*cachedPage{}}
	})
	return
}

// Hold the same directory lease across close and unlink as the next writer.
// When busy leave the uncommitted file for the next reservation to reclaim.
func (d *disk) abortEpisode() {
	if d.file != nil && !withCatalog(d.store.dir, d.close) {
		d.file.Close()
		d.file = nil
	}
}

func (d *disk) commitEpisode(ctx context.Context, size int64, tag, modified string) bool {
	if ctx.Err() != nil {
		return false
	}
	d.persist(size, tag, modified)
	if !d.store.saved {
		return false
	}
	d.store.saved = false
	ok := false
	withCatalog(d.store.dir, func() {
		if ctx.Err() != nil {
			return
		}
		path := d.file.Name()
		err := d.file.Close()
		d.file = nil
		if err == nil && ctx.Err() == nil {
			ok = os.Rename(path, filepath.Join(d.store.dir, episodeSlot)) == nil
		}
		if !ok {
			os.Remove(path)
		}
	})
	return ok
}

func clearEpisode(root string) {
	dir := filepath.Join(root, videoFolder)
	withCatalog(dir, func() {
		for _, n := range []string{episodeSlot, episodePart} {
			path := filepath.Join(dir, n)
			if st, err := os.Lstat(path); err == nil && st.Mode().IsRegular() {
				discardVideo(videoEntry{path, st.Size(), time.Time{}})
			}
		}
	})
}
