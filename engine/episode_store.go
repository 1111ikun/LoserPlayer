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
const episodeFolder = "episode-v1"
const episodeSlot = "next-episode.lpvideo"
const episodePart = "next-episode.partial"

func episodeKey(c *client, q command, src source) string {
	return digest(seriesID(c, q.Series) + "\x00" + videoKey(c, q, src))
}

// Open an existing file without modifying it or reserving any space.
// A nil file can mean another player is still using it.
func inspectVideo(path string, limit int64) (disk, videoIndex, bool) {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > limit {
		return disk{}, videoIndex{}, false
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0600)
	if err != nil {
		return disk{}, videoIndex{}, false
	}
	if !lockVideo(f) {
		f.Close()
		return disk{}, videoIndex{}, false
	}
	d := disk{file: f, store: &videoFile{cap: limit}, frozen: true, slots: map[int64]*cachedPage{}}
	idx, ok := d.loadIndex()
	return d, idx, ok
}

func episodeMatch(dir, key string, size int64) bool {
	if !realFolder(dir) {
		return false
	}
	d, idx, ok := inspectVideo(filepath.Join(dir, episodeSlot), minVideoStore)
	if d.file == nil {
		return false
	}
	defer d.file.Close()
	return ok && idx.Episode == key && (size <= 0 || size == idx.Size) && d.through(0, min(4096, idx.Size), idx.Size) == min(4096, idx.Size)
}

// Pin a usable startup range even when it is already in the ordinary LRU.
// Copy bounded local bytes only, never the entire cache file.
func copyEpisode(ctx context.Context, root, normal, key string, src source) bool {
	var existing disk
	var idx videoIndex
	var ok bool
	withCatalog(filepath.Join(root, videoFolder), func() {
		existing, idx, ok = inspectVideo(normal, 4096<<30)
	})
	if existing.file == nil {
		return false
	}
	defer existing.file.Close()
	if !ok || episodeSize(src) > 0 && idx.Size != src.Size {
		return false
	}
	head, budget := episodeBounds(src)
	head = min(head, idx.Size)
	if existing.through(0, head, idx.Size) != head {
		return false
	}
	d := reserveEpisode(root, key, head+budget)
	if d.file == nil {
		return false
	}
	defer d.abortEpisode()
	var index mp4Index
	buf := make([]byte, page)
	copyRange := func(lo, hi int64) bool {
		for lo < hi {
			if ctx.Err() != nil {
				return false
			}
			n, err := existing.get(lo, idx.Size, buf[:min(hi-lo, page)])
			if n <= 0 || err != nil || d.put(lo, idx.Size, buf[:n]) != nil {
				return false
			}
			index.observe(lo, idx.Size, buf[:n])
			lo += int64(n)
		}
		return true
	}
	if !copyRange(0, head) {
		return false
	}
	tail := episodeTail(src, head, budget, idx.Size, index.tail)
	return idx.Size-tail <= budget && copyRange(tail, idx.Size) && d.commitEpisode(ctx, idx.Size, idx.Tag, idx.Modified)
}

// Both directories use the video catalog lock so moving the slot to a
// playing video is atomic with respect to other players and cache cleanup.
// Adopt the 1.0.4 slot on first use. Only the two fixed names belong to us.
func episodeDirectory(root string) string {
	dir := filepath.Join(root, episodeFolder)
	old := filepath.Join(root, videoFolder, episodeSlot)
	if st, err := os.Lstat(old); err == nil && st.Mode().IsRegular() {
		if os.MkdirAll(dir, 0700) == nil && realFolder(dir) {
			path := filepath.Join(dir, episodeSlot)
			if _, err := os.Lstat(path); os.IsNotExist(err) {
				_ = os.Rename(old, path)
			}
		}
	}
	return dir
}

func (c *client) promoteEpisode(root string, q command, src source) bool {
	if !q.DiskNext || q.Series == "" || q.Source == "" || q.Position != 0 || c.loginID == 0 || c.ctx.Err() != nil {
		return false
	}
	catalog := filepath.Join(root, videoFolder)
	if !realFolder(catalog) && os.MkdirAll(catalog, 0700) != nil {
		return false
	}
	taken := false
	withCatalog(catalog, func() {
		dir := episodeDirectory(root)
		if !episodeMatch(dir, episodeKey(c, q, src), episodeSize(src)) {
			return
		}
		normal := filepath.Join(catalog, videoKey(c, q, src)+".lpvideo")
		slot := filepath.Join(dir, episodeSlot)
		if _, err := os.Lstat(normal); !os.IsNotExist(err) {
			// Never overwrite a playing file. A previous complete playback
			// already has its own valid index and may contain many more bytes.
			ordinary, idx, valid := inspectVideo(normal, 4096<<30)
			if ordinary.file == nil {
				return
			}
			usable := valid && (episodeSize(src) <= 0 || idx.Size == src.Size) && ordinary.through(0, min(idx.Size, 4096), idx.Size) == min(idx.Size, 4096)
			ordinary.file.Close()
			if usable {
				taken = os.Remove(slot) == nil
				return
			}
		}
		taken = os.Rename(slot, normal) == nil
	})
	return taken
}

// The staging file and the one committed slot are outside the playback
// quota. Bound each write independently and retain the free-space guard.
func reserveEpisode(root, key string, budget int64) (d disk) {
	catalog := filepath.Join(root, videoFolder)
	if budget <= 0 || budget > maxEpisodeHead+maxEpisodeTail || os.MkdirAll(catalog, 0700) != nil {
		return
	}
	withCatalog(catalog, func() {
		dir := episodeDirectory(root)
		if os.MkdirAll(dir, 0700) != nil || !realFolder(dir) {
			return
		}
		path := filepath.Join(dir, episodePart)
		if st, err := os.Lstat(path); err == nil {
			if !st.Mode().IsRegular() || !discardVideo(videoEntry{path, st.Size(), st.ModTime()}) {
				return
			}
		}
		free, ok := freeBytes(dir)
		need := budget + page + indexLimit
		if !ok || free < reserveSpace+diskMargin+need {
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
		d = disk{file: f, store: &videoFile{dir: catalog, cap: need, allowed: need - indexLimit, episode: key}, count: (4096 << 30) / page, slots: map[int64]*cachedPage{}}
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
			ok = os.Rename(path, filepath.Join(filepath.Dir(path), episodeSlot)) == nil
		}
		if !ok {
			os.Remove(path)
		}
	})
	return ok
}

func clearEpisode(root string) (removed int64, kept int) {
	catalog := filepath.Join(root, videoFolder)
	if !realFolder(catalog) && (!realFolder(filepath.Join(root, episodeFolder)) || os.MkdirAll(catalog, 0700) != nil) {
		return
	}
	if !withCatalog(catalog, func() {
		for _, dir := range []string{filepath.Join(root, episodeFolder), catalog} {
			if !realFolder(dir) {
				continue
			}
			for _, n := range []string{episodeSlot, episodePart} {
				path := filepath.Join(dir, n)
				if st, err := os.Lstat(path); err == nil && st.Mode().IsRegular() {
					if discardVideo(videoEntry{path, st.Size(), time.Time{}}) {
						removed += st.Size()
					} else {
						kept++
					}
				}
			}
		}
	}) {
		kept++
	}
	return
}
