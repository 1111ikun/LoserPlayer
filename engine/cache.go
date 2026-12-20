package main

import (
	"errors"
	"io"
	"os"
	"sort"
)

const (
	mib  = 1 << 20
	page = 256 << 10
	pin  = 4 * mib / page
)

type span struct{ lo, hi int64 } // [lo, hi)
type coverage []span

// Count unique bytes independently of disk eviction. Adjacent ranges are
// compressed, so continuous playback costs just one entry.
func (c *coverage) add(start, end int64) int64 {
	r := *c
	i := sort.Search(len(r), func(i int) bool { return r[i].hi >= start })
	j := i
	fresh := end - start
	for j < len(r) && r[j].lo <= end {
		fresh -= max(int64(0), min(end, r[j].hi)-max(start, r[j].lo))
		start, end = min(start, r[j].lo), max(end, r[j].hi)
		j++
	}
	if i == j {
		r = append(r, span{})
		copy(r[i+1:], r[i:])
	} else {
		r = append(r[:i+1], r[j:]...)
	}
	r[i] = span{start, end}
	*c = r
	return fresh
}

type disk struct {
	store  *videoFile
	stage  *disk // short rolling buffer protects later cached bytes during replay
	memory bool
	frozen bool
	run    span
	budget int64
	file   *os.File
	count  int64
	slots  map[int64]*cachedPage
	free   []int64
}
type cachedPage struct {
	index int64
	// Logical slots at the tail must not extend a fresh file to the cache limit.
	// Allocate physical offsets on first use, then reuse them on eviction.
	base  int64
	mem   []byte
	prior coverage
	data  coverage
}

func newDisk(dir string) (disk, error) {
	if os.MkdirAll(dir, 0700) != nil {
		return disk{}, errors.New("无法创建缓存目录，请检查播放设置")
	}
	f, err := os.CreateTemp(dir, "loser-stream-*.part")
	if err != nil {
		return disk{}, errors.New("缓存目录不可写，请在播放设置中更换目录")
	}
	d := disk{file: f, count: 512 * mib / page, slots: make(map[int64]*cachedPage)}
	// Large UHD percentage targets can exceed the whole drive. Preserve
	// room for the index, rewind buffer and ordinary filesystem activity.
	if free, ok := freeBytes(dir); ok {
		if free < 32*mib {
			d.close()
			return disk{}, errors.New("缓存目录剩余空间不足 32 MiB，请更换目录")
		}
		d.budget = max(8*mib, free-reserveSpace-diskMargin)
	}
	return d, nil
}

// Reserve the index pages plus a small rewind margin outside the forward
// window. No space is preallocated, even when the target is the whole movie.
func (d *disk) configure(target, size int64) {
	count := (target+page-1)/page + 2*pin + 8*mib/page
	if d.store != nil || d.memory {
		return
	} // retention is independent of read-ahead
	if count == d.count {
		return
	}
	d.run = span{}
	d.count = count
	// Duration may become available only after mpv has already read the
	// header and index. Preserve those pages when remapping the ring.
	if len(d.slots) == 0 {
		return
	}
	old := d.slots
	d.slots = make(map[int64]*cachedPage, len(old))
	for _, p := range old {
		slot := d.slot(p.index, size)
		if d.slots[slot] != nil {
			d.free = append(d.free, p.base)
			continue
		}
		d.slots[slot] = p
	}
}
func (d *disk) close() {
	if d.file != nil {
		d.file.Close()
		if d.store == nil || !d.store.saved {
			os.Remove(d.file.Name())
		}
		d.file = nil
	}
}
func (d *disk) slot(n, size int64) int64 {
	last := (size - 1) / page
	switch {
	case last < d.count:
		return n
	case n < pin:
		return n
	case n > last-pin:
		return d.count - 1 - (last - n)
	default:
		return pin + (n-pin)%(d.count-pin*2)
	}
}
func (d *disk) lookup(idx, size int64) *cachedPage {
	if p := d.slots[d.slot(idx, size)]; p != nil && p.index == idx {
		return p
	}
	if d.stage != nil {
		return d.stage.lookup(idx, size)
	}
	return nil
}
func (d *disk) put(off, size int64, b []byte) error {
	if d.frozen {
		d.run = span{}
		return d.stage.put(off, size, b)
	}
	for len(b) > 0 {
		idx := off / page
		loc := d.slot(idx, size)
		n := min(len(b), page-int(off%page))
		p := d.slots[loc]
		if d.store != nil && p != nil && p.index > idx && len(p.prior) != 0 {
			// Never evict a retained future range to fill the preceding hole.
			if d.stage == nil {
				r := ramDisk()
				d.stage = &r
			}
			if err := d.stage.put(off, size, b[:n]); err != nil {
				return err
			}
			d.run = span{}
			off += int64(n)
			b = b[n:]
			continue
		}
		// Reserve before replacing a page or appending a slot. A failed
		// reservation must leave the previous on-disk index intact.
		base := int64(len(d.slots)) * page
		if p != nil {
			base = p.base
		} else if len(d.free) > 0 {
			base = d.free[len(d.free)-1]
		}
		var writeErr error
		if !d.memory {
			at := base + off%page
			if d.store != nil && !d.room(at+int64(n)) {
				return errNoCacheRoom
			}
			written, err := d.file.WriteAt(b[:n], at)
			if err != nil {
				if d.store == nil {
					return err
				}
				if written == 0 {
					return errNoCacheRoom
				}
				// Only publish successfully written bytes after a partial overwrite.
				writeErr = errNoCacheRoom
				n = written
			}
			if d.store != nil {
				d.store.written = max(d.store.written, at+int64(n))
			}
		}
		if p == nil {
			if len(d.free) > 0 {
				d.free = d.free[:len(d.free)-1]
			}
			p = &cachedPage{index: idx, base: base}
			d.slots[loc] = p
		} else if p.index != idx {
			if p.index*page < d.run.hi && (p.index+1)*page > d.run.lo {
				d.run = span{}
			}
			p.index, p.data, p.prior = idx, nil, nil
		}
		if d.memory {
			if p.mem == nil {
				p.mem = make([]byte, page)
			}
			copy(p.mem[off%page:], b[:n])
		}
		p.data.add(off, off+int64(n))
		if writeErr != nil {
			return writeErr
		}
		b = b[n:]
		off += int64(n)
	}
	return nil
}

// A transition to RAM may split a single page between two stores.
func (d *disk) pageAt(off, size int64) (*cachedPage, int64) {
	if p := d.slots[d.slot(off/page, size)]; p != nil && p.index == off/page {
		for _, r := range p.data {
			if r.lo <= off && off < r.hi {
				return p, r.hi
			}
		}
	}
	if d.stage != nil {
		return d.stage.pageAt(off, size)
	}
	return nil, off
}
func (d *disk) get(off, size int64, b []byte) (int, error) {
	p, hi := d.pageAt(off, size)
	if p == nil {
		return 0, nil
	}
	target := b[:min(int64(len(b)), hi-off)]
	if p.mem != nil {
		return copy(target, p.mem[off%page:]), nil
	}
	return d.file.ReadAt(target, p.base+off%page)
}

// Return the first missing byte after a contiguous run, skipping partial pages.
func (d *disk) through(off, end, size int64) int64 {
	// Reuse the last contiguous run when sampling a multi-GiB read-ahead.
	// A ring overwrite invalidates it. Short fill probes must not replace it.
	start := off
	if off >= d.run.lo && off <= d.run.hi {
		off = d.run.hi
	}
	for off < end {
		_, next := d.pageAt(off, size)
		if next == off {
			break
		}
		off = next
	}
	if end == size && off > start {
		d.run = span{start, off}
	}
	return min(off, end)
}

func (d *disk) fit(p cachePlan) cachePlan {
	if d.budget > 0 && p.Bytes > d.budget {
		p.Seconds *= float64(d.budget) / float64(p.Bytes)
		p.Bytes = d.budget
		p.Limited = true
	}
	return p
}

// Stop at the first byte already resident, even in a partial page.
func (d *disk) gap(off, end, size int64) int64 {
	if d.stage != nil {
		end = d.stage.gap(off, end, size)
	}
	if (end-off)/page > int64(len(d.slots))*2 {
		for _, p := range d.slots {
			if (p.index+1)*page <= off || p.index*page >= end {
				continue
			}
			for _, r := range p.data {
				if r.lo >= off {
					end = min(end, r.lo)
				}
			}
		}
		return end
	}
	for i := off / page; i*page < end; i++ {
		if p := d.slots[d.slot(i, size)]; p != nil && p.index == i {
			for _, s := range p.data {
				if s.lo >= off {
					return min(end, s.lo)
				}
			}
		}
	}
	return end
}

func readLimited(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, io.ErrUnexpectedEOF
	}
	return data, nil
}
