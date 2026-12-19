package main

import (
	"encoding/binary"
	"time"
)

// Learn the location of a trailing MP4 index from the bytes mpv already asked
// for. Never search the media payload for magic strings or issue a probe GET.
// All offsets are exclusive at the upper end. Access is serialized by stream.mu.
type mp4Index struct {
	header                [16]byte
	have                  int
	pos, tail, start, end int64
	stopped               bool
	began                 time.Time
}

func (x *mp4Index) atTail(off int64) bool {
	return x.tail > 0 && off >= x.tail
}

func (x *mp4Index) observe(from, size int64, data []byte) {
	for !x.stopped {
		next := x.pos + int64(x.have)
		if from > next || next-from >= int64(len(data)) {
			return
		}
		if x.have < 8 {
			x.have += copy(x.header[x.have:8], data[next-from:])
		} else {
			x.have += copy(x.header[x.have:], data[next-from:])
		}
		if x.have < 8 {
			return
		}
		kind := string(x.header[4:8])
		n := uint64(binary.BigEndian.Uint32(x.header[:4]))
		minLen := uint64(8)
		if n == 1 {
			if x.have < 16 {
				continue
			}
			n = binary.BigEndian.Uint64(x.header[8:])
			minLen = 16
		}
		if n < minLen || n > uint64(size-x.pos) || (x.pos == 0 && kind != "ftyp") {
			x.stopped = true
			return
		}
		end := x.pos + int64(n)
		switch kind {
		case "ftyp", "wide", "free", "skip":
			// Padding is common between ftyp, mdat and moov.
		case "mdat":
			if x.tail != 0 || end < mib || size-end < 8 || size-end > 32*mib {
				x.stopped = true
				return
			}
			x.tail = end
		case "moov":
			if x.tail != 0 {
				x.start, x.end = x.pos, end
			}
			x.stopped = true
			return
		default:
			x.stopped = true
			return
		}
		x.pos, x.have = end, 0
		if x.pos-x.tail > 64*1024 {
			x.stopped = true
		}
	}
}

// Batch small TLS reads only within an actual moov box. Never wait for more
// data than the node's current (possibly shortened) 206 is going to return.
func (x *mp4Index) batch(off int64, available int) int {
	if x.start == 0 || off < x.start || off >= x.end {
		return 0
	}
	return min(64*1024, available, int(x.end-off))
}

func (x *mp4Index) completed(sent coverage) int64 {
	if x.began.IsZero() || x.end == 0 {
		return 0
	}
	for _, r := range sent {
		if r.lo <= x.start && r.hi >= x.end {
			ms := max(int64(1), time.Since(x.began).Milliseconds())
			x.began = time.Time{}
			return ms
		}
	}
	return 0
}
