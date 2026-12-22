package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"
)

// One compact page file per version. The index is appended only after all
// writers stop. Never treat an interrupted write as a committed cache.
const (
	videoFolder = "video-v1"
	indexLimit  = 4 * mib
)

var videoName = regexp.MustCompile("^[0-9a-f]{32}\\.lpvideo$")
var imageName = regexp.MustCompile("^[0-9a-f]{64}\\.img$")
var videoMu sync.Mutex

type videoFile struct {
	episode               string
	dir                   string
	cap, allowed, written int64
	nextReserve           int64
	saved, unchanged      bool
	nextCheck             time.Time
}
type videoEntry struct {
	path string
	size int64
	used time.Time
}
type videoIndex struct {
	Episode       string `json:",omitempty"`
	Version       int
	Size, Count   int64
	Tag, Modified string
	// Consecutive logical bytes with consecutive physical offsets are a run.
	Runs [][3]int64
}

func videoKey(c *client, q command, src source) string {
	raw, _ := json.Marshal([]any{ownerID(c), q.ID, src.Id, src.ItemId, src.Container, src.Size, src.RunTimeTicks, src.ETag, src.DateModified})
	return digest(string(raw))
}
func realFolder(dir string) bool {
	st, e := os.Lstat(dir)
	return e == nil && st.IsDir() && st.Mode()&os.ModeSymlink == 0
}
func scanVideo(dir string) ([]videoEntry, int64) {
	if !realFolder(dir) {
		return nil, 0
	}
	files, _ := os.ReadDir(dir)
	var entries []videoEntry
	var total int64
	for _, f := range files {
		if !videoName.MatchString(f.Name()) && f.Name() != episodeSlot && f.Name() != episodePart {
			continue
		}
		if st, e := f.Info(); e == nil && st.Mode().IsRegular() {
			entries = append(entries, videoEntry{filepath.Join(dir, f.Name()), st.Size(), st.ModTime()})
			total += st.Size()
		}
	}
	return entries, total
}

func oldestFirst(entries []videoEntry) {
	sort.Slice(entries, func(i, j int) bool { return entries[i].used.Before(entries[j].used) })
}

func videoUsage(v settings) int64 {
	dir, e := v.directory()
	if e != nil {
		return 0
	}
	return videoUsedIn(dir)
}

// A lease belongs to the open media handle, even in a second player process.
// Only remove recognized regular files. Never delete a user-selected tree.
func discardVideo(e videoEntry) bool {
	f, err := os.OpenFile(e.path, os.O_RDWR, 0600)
	if err != nil {
		return false
	}
	if !lockVideo(f) {
		f.Close()
		return false
	}
	f.Close()
	return os.Remove(e.path) == nil
}
func withCatalog(dir string, fn func()) bool {
	videoMu.Lock()
	defer videoMu.Unlock()
	if !realFolder(dir) {
		return false
	}
	f, e := os.OpenFile(filepath.Join(dir, ".catalog"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return false
	}
	defer f.Close()
	for range 12 {
		if lockVideo(f) {
			fn()
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}
func trimVideo(root string, limit int64, all bool) (removed int64, kept int) {
	dir := filepath.Join(root, videoFolder)
	if !realFolder(dir) {
		return
	}
	if !withCatalog(dir, func() {
		list, total := scanVideo(dir)
		if !all && total <= limit {
			return
		}
		oldestFirst(list)
		for _, e := range list {
			if !all && total <= limit {
				break
			}
			if discardVideo(e) {
				total -= e.size
				removed += e.size
			} else {
				kept++
			}
		}
	}) {
		kept++
	}
	return
}
func clearImageMemory() {
	if c := current.Load(); c != nil {
		a := &c.art
		a.Lock()
		for a.order.Len() > 0 {
			a.remove(a.order.Back().Value.(*artEntry))
		}
		a.Unlock()
	}
}
func clearCache() (any, error) {
	if c := current.Load(); c != nil {
		c.episode.cancelJob(0, true)
	}
	v, e := readSettings()
	if e != nil {
		return nil, e
	}
	dir, e := v.directory()
	if e != nil {
		return nil, e
	}
	removed, kept := trimVideo(dir, 0, true)
	clearImageMemory()
	imageStore.Lock()
	images := filepath.Join(dir, "images-v1")
	if realFolder(images) {
		files, _ := os.ReadDir(images)
		for _, f := range files {
			if !imageName.MatchString(f.Name()) {
				continue
			}
			if info, err := f.Info(); err == nil && info.Mode().IsRegular() {
				if os.Remove(filepath.Join(images, f.Name())) == nil {
					removed += info.Size()
				} else {
					kept++
				}
			}
		}
	}
	imageStore.Unlock()
	used := videoUsage(v)
	return map[string]any{"Removed": removed, "Kept": kept, "VideoUsed": used, "Cache": v.cacheState(used)}, nil
}
func ramDisk() disk {
	return disk{memory: true, count: cacheDevice.memory * mib / page, budget: cacheDevice.ramAhead * mib, slots: map[int64]*cachedPage{}}
}
func openVideo(root, key string, limit int64) disk {
	return openVideoPolicy(root, key, limit, 0)
}
func openVideoPolicy(root, key string, requested, forward int64) disk {
	dir := filepath.Join(root, videoFolder)
	if os.MkdirAll(dir, 0700) != nil {
		return ramDisk()
	}
	path := filepath.Join(dir, key+".lpvideo")
	var d disk
	withCatalog(dir, func() {
		free, ok := freeBytes(dir)
		if !ok {
			free = -1
		}
		_, used := scanVideo(dir)
		limit := availableLimit(requested, free, used)
		st, e := os.Lstat(path)
		if e == nil && !st.Mode().IsRegular() {
			return
		}
		flags := os.O_RDWR | os.O_CREATE
		frozen := limit == 0 || (st != nil && st.Size() > limit && st.Size() <= requested)
		if frozen {
			if st == nil || st.Size() == 0 {
				return
			}
			flags = os.O_RDWR
			limit = max(requested, st.Size())
		}
		f, e := os.OpenFile(path, flags, 0600)
		if e != nil {
			return
		}
		if !lockVideo(f) {
			f.Close()
			return
		}
		d = disk{file: f, count: (limit - indexLimit) / page, budget: forwardBudget(limit, forward), slots: map[int64]*cachedPage{}, store: &videoFile{dir: dir, cap: limit, nextCheck: time.Now().Add(spaceInterval)}}
		if frozen {
			d.freeze()
			d.store.saved = true
		}
	})
	if d.file == nil {
		return ramDisk()
	}
	return d
}

// Evict lazily as the file grows; configuring a huge read-ahead never
// preallocates the file or immediately throws away the entire library.
func (d *disk) room(end int64) bool {
	v := d.store
	if end <= v.allowed {
		return true
	}
	st, e := d.file.Stat()
	if e != nil || end > v.cap-indexLimit {
		return false
	}
	target := min(v.cap-v.nextReserve-indexLimit, max(end+8*mib, v.written))
	if target < end {
		return false
	}
	var ok bool
	withCatalog(v.dir, func() {
		extra := max(0, target+indexLimit-st.Size())
		free, known := freeBytes(v.dir)
		if !known || free <= reserveSpace {
			return
		}
		list, total := scanVideo(v.dir)
		// Leave the requested headroom during normal LRU growth. Both
		// committed and in-progress episode files already count in total.
		if v.nextReserve > 0 {
			spare := v.nextReserve
			for _, ent := range list {
				if name := filepath.Base(ent.path); name == episodeSlot || name == episodePart {
					spare -= ent.size
				}
			}
			total += max(0, spare)
		}
		if total+extra > v.cap || free < reserveSpace+extra {
			oldestFirst(list)
		}
		for _, ent := range list {
			if total+extra <= v.cap && free >= reserveSpace+extra {
				break
			}
			if filepath.Base(ent.path) != episodeSlot && ent.path != d.file.Name() && discardVideo(ent) {
				total -= ent.size
				free, known = freeBytes(v.dir)
				if !known {
					return
				}
			}
		}
		ok = total+extra <= v.cap && free >= reserveSpace+extra
		// Reserve growth while the directory lease is held. Other instances
		// see both the next allocation and this stream's eventual index.
		if ok && extra > 0 {
			ok = d.file.Truncate(target+indexLimit) == nil
		}
	})
	if ok {
		v.allowed = target
		v.unchanged = false
		v.saved = false
	}
	return ok
}
func (d *disk) persist(size int64, tag, modified string) {
	if d.store == nil || d.file == nil || size == 0 || len(d.slots) == 0 {
		return
	}
	if d.store.unchanged {
		// A cached-only open never enlarges or rewrites the file just to
		// reserve space. Keep playback working on a nearly full drive.
		now := time.Now()
		_ = os.Chtimes(d.file.Name(), now, now)
		return
	}
	idx := videoIndex{Episode: d.store.episode, Version: 1, Size: size, Tag: tag, Modified: modified, Count: d.count}
	pages := make([]*cachedPage, 0, len(d.slots))
	for _, p := range d.slots {
		pages = append(pages, p)
	}
	sort.Slice(pages, func(i, j int) bool { return pages[i].index < pages[j].index })
	for _, p := range pages {
		for _, r := range p.data {
			base := p.base + r.lo%page
			if n := len(idx.Runs); n > 0 {
				last := &idx.Runs[n-1]
				if last[1] == r.lo && last[2]+last[1]-last[0] == base {
					last[1] = r.hi
					continue
				}
			}
			idx.Runs = append(idx.Runs, [3]int64{r.lo, r.hi, base})
			if len(idx.Runs) > 90000 {
				return
			}
		}
	}
	data, e := json.Marshal(idx)
	if e != nil || len(data)+40 > indexLimit {
		return
	}
	sum := sha256.Sum256(data)
	data = append(data, sum[:]...)
	data = binary.LittleEndian.AppendUint64(data, uint64(len(data)))
	at := d.store.written
	if at <= 0 || at+int64(len(data)) > d.store.cap {
		return
	}
	if _, e = d.file.WriteAt(data, at); e == nil && d.file.Truncate(at+int64(len(data))) == nil && d.file.Sync() == nil {
		d.store.saved = true
	}
}
func (d *disk) loadIndex() (videoIndex, bool) {
	var idx videoIndex
	f := d.file
	st, e := f.Stat()
	if e != nil || st.Size() < 42 || st.Size() > d.store.cap {
		return idx, false
	}
	var trailer [8]byte
	if _, e = f.ReadAt(trailer[:], st.Size()-8); e != nil {
		return idx, false
	}
	length := int64(binary.LittleEndian.Uint64(trailer[:]))
	end := st.Size() - 8 - length
	if length <= 32 || length > indexLimit-8 || end < 1 {
		return idx, false
	}
	data := make([]byte, length)
	if _, e = f.ReadAt(data, end); e != nil {
		return idx, false
	}
	payload := data[:length-32]
	sum := sha256.Sum256(payload)
	if !bytes.Equal(data[length-32:], sum[:]) || json.Unmarshal(payload, &idx) != nil || idx.Version != 1 || idx.Size <= 0 || idx.Size > 1<<55 || idx.Count <= 2*pin || idx.Count > (4096<<30)/page || len(idx.Runs) == 0 {
		return idx, false
	}
	// Validate using the saved slot mapping. When space recovers we can
	// expand the ring by remapping metadata alone, without copying the movie.
	saved := disk{count: idx.Count}
	// Never trust offsets from an old, damaged or edited file.
	var prev int64
	used := map[int64]int64{}
	for _, r := range idx.Runs {
		lo, hi, physical := r[0], r[1], r[2]
		if lo < prev || hi <= lo || hi > idx.Size || physical < 0 || physical > end || hi-lo > end-physical || lo%page != physical%page {
			return idx, false
		}
		prev = hi
		for lo < hi {
			n := lo / page
			loc := saved.slot(n, idx.Size)
			base := physical - lo%page
			if owner, ok := used[base]; ok && owner != n {
				return idx, false
			}
			used[base] = n
			p := d.slots[loc]
			if p == nil {
				p = &cachedPage{index: n, base: base}
				d.slots[loc] = p
			}
			if p.index != n || p.base != base {
				return idx, false
			}
			next := min(hi, (n+1)*page)
			p.data.add(lo, next)
			p.prior.add(lo, next)
			physical += next - lo
			lo = next
		}
	}
	if int64(len(used)) != (end+page-1)/page || int64(len(used)) > idx.Count {
		return idx, false
	}
	if d.frozen {
		d.count = idx.Count
	} else if idx.Count != d.count {
		remapped := make(map[int64]*cachedPage, len(d.slots))
		for _, p := range d.slots {
			loc := d.slot(p.index, idx.Size)
			if remapped[loc] != nil {
				// A seek can leave two distant cached pages in the same new slot.
				// Preserve both and use the saved geometry for this session.
				if idx.Count > d.count {
					d.freeze()
				}
				d.count = idx.Count
				d.budget = min(d.budget, forwardBudget(idx.Count*page+indexLimit, 0))
				remapped = nil
				break
			}
			remapped[loc] = p
		}
		if remapped != nil {
			d.slots = remapped
		}
	}
	// Reserve new bytes only when data actually changes.
	d.store.written = end
	d.store.unchanged = true
	d.store.saved = true
	return idx, true
}

type hotVersion struct {
	key, tag, modified string
	size               int64
	network            *networkPair
	validated          time.Time
}

// Keep a small per-login list so switching episodes or watching a short
// extra does not force a new remote probe on the previous item.
type hotVersions []hotVersion

const versionWindow = 10 * time.Minute

func (c *client) validatedVideo(key string, idx videoIndex) *hotVersion {
	recent := c.recent.Load()
	if recent == nil {
		return nil
	}
	route := c.network.active.Load()
	for i := range *recent {
		v := &(*recent)[i]
		if v.key == key && v.network == route && v.size == idx.Size && v.modified == idx.Modified && v.tag == idx.Tag && time.Since(v.validated) < versionWindow {
			return v
		}
	}
	return nil
}

func (s *stream) rememberVersion() {
	if s.cache.store != nil && s.cache.store.saved {
		s.rememberValidatedVideo(s.cacheKey)
	}
}

func (s *stream) rememberValidatedVideo(key string) {
	if s.c == nil || s.versionRoute == nil || s.versionRoute != s.c.network.active.Load() || s.c.loginID == 0 || key == "" || s.terminal != nil || s.validated.IsZero() || (s.tag == "" && s.modified == "") {
		return
	}
	if time.Since(s.validated) >= versionWindow {
		return
	}
	for {
		prev := s.c.recent.Load()
		fresh := hotVersions{{key, s.tag, s.modified, s.size, s.versionRoute, s.validated}}
		if prev != nil {
			for _, v := range *prev {
				if v.key != key && v.network == s.versionRoute && time.Since(v.validated) < versionWindow {
					fresh = append(fresh, v)
					if len(fresh) >= 8 {
						break
					}
				}
			}
		}
		if s.c.recent.CompareAndSwap(prev, &fresh) {
			return
		}
	}
}
func (s *stream) restoreVideo(src source) {
	d := &s.cache
	if d.memory {
		s.cacheStatus()
		return
	}
	if d.store == nil {
		return
	}
	idx, ok := d.loadIndex()
	s.restoreIndex(src, idx, ok, false)
}
func (s *stream) restoreIndex(src source, idx videoIndex, ok, background bool) {
	d := &s.cache
	if ok {
		// Versioned sources do not need a separate GET. For a local start,
		// beginCheck still requires a new grant with the identical cache key.
		verified := (src.ETag != "" || src.DateModified != "") && src.Size == idx.Size
		// Only a previous successful network validation can create this
		// lease. Local reads do not extend its lifetime.
		if !verified && s.c != nil && s.c.loginID != 0 && s.cacheKey != "" {
			if v := s.c.validatedVideo(s.cacheKey, idx); v != nil {
				verified = true
				s.versionRoute = v.network
				s.validated = v.validated
			}
		}
		if !verified && background {
			n := d.through(0, min(4096, idx.Size), idx.Size)
			if n > 0 {
				head := make([]byte, n)
				if got, e := d.get(0, idx.Size, head); e == nil && int64(got) == n {
					s.check = &resumeCheck{done: make(chan struct{}), prefix: head, index: idx}
					verified = true // provisional disk-only reads
				}
			}
			if !verified && s.original == nil {
				s.terminal = errors.New("无法读取缓存文件头，请重试")
				d.slots = map[int64]*cachedPage{}
				return
			}
		}
		if !verified {
			var err error
			verified, err = s.verifyPrefix(idx)
			if err != nil {
				// Preserve a good file on a network or authorization failure. No
				// speculative second GET and no cached playback on a denied request.
				d.persist(idx.Size, idx.Tag, idx.Modified)
				s.terminal = err
				d.slots = map[int64]*cachedPage{}
				d.run = span{}
				return
			}
		}
		if verified {
			s.size, s.tag, s.modified = idx.Size, idx.Tag, idx.Modified
			s.update(func(m *metrics) {
				m.Size = idx.Size
				m.Plan = d.fit(s.prefs.plan(idx.Size, s.session.Duration, s.bitrate))
				if m.Route == "" {
					m.Route = "本地缓存"
					m.ReadPolicy = "本地缓存命中"
				}
			})
			return
		}
	}
	s.size, s.tag, s.modified = 0, "", ""
	if d.frozen {
		d.close()
		*d = ramDisk()
		s.cacheStatus()
		return
	}
	d.slots = map[int64]*cachedPage{}
	d.store.allowed, d.store.written = 0, 0
	d.store.unchanged, d.store.saved = false, false
	d.run = span{}
	if d.file.Truncate(0) != nil {
		s.toMemory()
	}
}
func (s *stream) verifyPrefix(idx videoIndex) (bool, error) {
	n := s.cache.through(0, min(4096, idx.Size), idx.Size)
	if n == 0 {
		return false, nil
	}
	old := make([]byte, n)
	if got, e := s.cache.get(0, idx.Size, old); e != nil || int64(got) != n {
		return false, nil
	}
	return s.comparePrefix(idx, old)
}
func (s *stream) comparePrefix(idx videoIndex, old []byte) (bool, error) {
	n := int64(len(old))
	t, e := s.getRange(0, n, false)
	if e != nil {
		return false, e
	}
	defer t.close()
	buf := make([]byte, n)
	timer := time.AfterFunc(12*time.Second, t.cancel)
	defer timer.Stop()
	read, e := io.ReadFull(t.body, buf)
	if read > 0 {
		s.accountDownload(t.route, int64(read), s.bytes.add(0, int64(read)), 0)
	}
	if e != nil && s.size == idx.Size {
		return false, errors.New("缓存校验未完成，请检查网络后重试")
	}
	return e == nil && s.size == idx.Size && idx.Tag == s.tag && idx.Modified == s.modified && bytes.Equal(buf, old), nil
}

func (s *stream) toMemory() {
	s.cache.close()
	s.cache = ramDisk()
	s.cacheStatus()
	s.update(func(m *metrics) {
		m.CacheNotice = "磁盘空间不足、被占用或不可写，已切换为内存缓冲"
		m.Plan = s.cache.fit(m.Plan)
	})
	s.limit = 0
}
func (s *stream) readCache(off int64, out []byte) (int, error) {
	n, e := s.cache.get(off, s.size, out)
	if e != nil {
		s.toMemory()
		return 0, nil
	}
	if n > 0 {
		p, _ := s.cache.pageAt(off, s.size)
		var reused int64
		for _, r := range p.prior {
			lo, hi := max(off, r.lo), min(off+int64(n), r.hi)
			if hi > lo {
				reused += s.priorReads.add(lo, hi)
			}
		}
		if reused > 0 {
			s.update(func(m *metrics) { m.Reused += reused })
		}
	}
	return n, nil
}
