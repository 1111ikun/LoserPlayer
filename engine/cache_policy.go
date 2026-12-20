package main

import (
	"errors"
	"os"
	"path/filepath"
	"time"
)

const (
	reserveSpace = 512 * mib
	// Headroom for the next growth check, artwork and filesystem metadata.
	diskMargin    = 16 * mib
	minVideoStore = 64 * mib
	spaceInterval = 5 * time.Second
)

// Assigned once on the Android worker before the first API request. Units
// are MiB. A zero video or forward limit leaves the user's target in force.
type cacheProfile struct {
	video, forward, images, encoded, memory, ramAhead int64
}

func androidProfile(tier int) cacheProfile {
	switch tier {
	case 1: // 8 GB sticks and low-memory devices
		return cacheProfile{512, 128, 64, 8, 16, 4}
	case 2: // 16 GB sticks
		return cacheProfile{1024, 256, 128, 12, 20, 6}
	case 3: // regular TV
		return cacheProfile{2048, 512, 128, 16, 24, 8}
	default: // roomy TV, phones and tablets
		return cacheProfile{4096, 0, 256, 24, 24, 8}
	}
}

var cacheDevice = cacheProfile{images: 512, encoded: 48, memory: 24, ramAhead: 8}

// The preference survives transient changes in available storage.
func (v settings) mode() string {
	if v.CacheMode == "" {
		return "smart"
	}
	return v.CacheMode
}
func (v settings) videoLimit() int64 {
	switch v.mode() {
	case "memory":
		return 0
	case "manual":
		if v.CacheMiB > 0 {
			return v.CacheMiB * mib
		}
	default:
		if cacheDevice.video > 0 {
			return cacheDevice.video * mib
		}
	}
	return int64(v.CacheGiB) << 30
}
func (v settings) aheadLimit() int64 {
	if v.mode() == "smart" {
		return cacheDevice.forward * mib
	}
	return 0
}

type cacheState struct {
	Mode                                                                     string
	FreeBytes, VideoBytes, AheadBytes, ImageBytes, ReserveBytes, MemoryBytes int64
}

func availableLimit(requested, free, used int64) int64 {
	if free <= reserveSpace+diskMargin {
		return 0
	}
	room := free + used - reserveSpace - diskMargin
	limit := min(requested, room/(8*mib)*(8*mib))
	if limit < minVideoStore {
		return 0
	}
	return limit
}

func storageBudget(v settings, free, used int64) cacheState {
	out := cacheState{Mode: v.mode(), FreeBytes: free, ReserveBytes: reserveSpace, MemoryBytes: cacheDevice.memory * mib, AheadBytes: cacheDevice.ramAhead * mib}
	if v.mode() == "memory" || free < 0 {
		return out
	}
	// Existing player files can be reused or evicted. Keep the storage
	// guard separate from the user's long-lived configured upper bound.
	limit := availableLimit(v.videoLimit(), free, used)
	if free > reserveSpace+diskMargin {
		out.ImageBytes = cacheDevice.images * mib
	}
	if limit == 0 {
		return out
	}
	out.VideoBytes = limit
	out.AheadBytes = forwardBudget(limit, v.aheadLimit())
	return out
}

func forwardBudget(limit, target int64) int64 {
	ahead := max(8*mib, limit-indexLimit-16*mib)
	if target > 0 {
		ahead = min(ahead, target)
	}
	// With a small rolling file retain recently played bytes for short seeks.
	if limit <= 512*mib {
		ahead = min(ahead, limit/2)
	}
	return ahead
}

func (v settings) cacheState(used int64) cacheState {
	dir, err := v.directory()
	if err == nil {
		// The selected directory may not exist before first playback.
		for {
			if free, ok := freeBytes(dir); ok {
				return storageBudget(v, free, used)
			}
			parent := filepath.Dir(dir)
			if _, e := os.Stat(dir); !os.IsNotExist(e) || parent == dir {
				break
			}
			dir = parent
		}
	}
	return storageBudget(v, -1, used)
}

func (s *stream) cacheStatus() {
	d := &s.cache
	s.update(func(m *metrics) {
		m.CacheMode = s.prefs.mode()
		m.CacheLimit = 0
		if d.memory || d.frozen {
			m.CacheMode = "memory"
			if s.prefs.mode() != "memory" {
				m.CacheNotice = "空间不足或缓存不可写，已改用内存缓冲"
				if d.frozen && len(d.slots) > 0 {
					m.CacheNotice = "已保留磁盘缓存，新数据使用内存缓冲"
				}
			}
		} else if d.store != nil {
			m.CacheLimit = min(d.store.cap, d.count*page+indexLimit)
		}
		m.Plan = d.fit(m.Plan)
	})
}

// Retain the disk lease and all valid extents. New data goes into a small
// separate ring. Closing the stream can still commit its previous disk bytes.
func (s *stream) freezeWrites() {
	d := &s.cache
	if d.frozen || d.memory {
		return
	}
	if d.file == nil || d.store == nil {
		s.toMemory()
		return
	}
	d.freeze()
	s.limit = 0
	s.cacheStatus()
}

func (d *disk) freeze() {
	if d.stage == nil {
		ram := ramDisk()
		d.stage = &ram
	}
	d.frozen = true
	d.run = span{}
	d.budget = d.stage.budget
}

// Called by the existing playback statistics tick, never by the decoder's
// per-packet path. File growth has its own stricter, synchronous guard.
func (s *stream) checkStorage(now time.Time) {
	d := &s.cache
	if d.store == nil || d.frozen || now.Before(d.store.nextCheck) {
		return
	}
	d.store.nextCheck = now.Add(spaceInterval)
	free, ok := freeBytes(d.store.dir)
	if !ok || free <= reserveSpace+8*mib {
		s.freezeWrites()
	}
}

// Only an actual change of the configured disk limit warrants trimming.
// Switching to memory mode retains all saved videos for future playback.
func (v settings) trim(dir string) {
	if cap := v.videoLimit(); cap > 0 {
		trimVideo(dir, cap, false)
	}
}

var errNoCacheRoom = errors.New("视频缓存剩余空间不足")

// Avoid touching an unavailable video directory in memory-only mode.
func (v settings) openCache(root, key string) disk {
	if v.mode() == "memory" {
		return ramDisk()
	}
	return openVideoPolicy(root, key, v.videoLimit(), v.aheadLimit())
}

func videoUsedIn(dir string) int64 {
	_, used := scanVideo(filepath.Join(dir, videoFolder))
	return used
}
