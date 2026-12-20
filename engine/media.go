package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func subtitleProfiles() []map[string]string {
	var out []map[string]string
	for _, codec := range []string{"srt", "ass", "ssa", "vtt", "pgs", "pgssub", "sup", "hdmv_pgs_subtitle"} {
		for _, method := range []string{"External", "Embed"} {
			out = append(out, map[string]string{"Format": codec, "Method": method})
		}
	}
	return out
}

// A Dolby Vision hint requires positive video stream evidence.
// In particular a Dolby audio codec, PQ, BT.2020 or HDR10 is insufficient.
func hasDolbyVision(list []track) bool {
	for _, t := range list {
		if !strings.EqualFold(t.Type, "video") {
			continue
		}
		if strings.EqualFold(t.VideoRangeType, "Dolby") {
			return true
		}
		if n, _ := strconv.Atoi(strings.Trim(string(t.DvProfile), "\" ")); n > 0 {
			return true
		}
		for _, field := range []string{t.VideoRangeType, t.VideoRange, t.CodecTag, t.Codec, t.Profile, t.VideoDoViTitle, t.DisplayTitle, t.Title} {
			s := strings.ToLower(field)
			if strings.Contains(s, "dolby vision") || strings.Contains(s, "dolbyvision") || strings.Contains(s, "杜比视界") || strings.Contains(s, "dovi") {
				return true
			}
			for _, tag := range strings.FieldsFunc(s, func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') }) {
				switch tag {
				case "dvhe", "dvh1", "dvav", "dva1", "dav1":
					return true
				}
			}
		}
	}
	return false
}

var errSubtitleSpace = errors.New("可用空间不足，无法保存外挂字幕")

func (s *stream) subtitleFile(ext string) (*os.File, error) {
	dir := s.session.dir
	if s.prefs.mode() == "memory" || !realFolder(dir) {
		dir = os.TempDir()
	}
	if free, ok := freeBytes(dir); !ok || free <= reserveSpace+diskMargin {
		return nil, errSubtitleSpace
	}
	return os.CreateTemp(dir, "loser-sub-*."+ext)
}

// A SUP response can be chunked. Recheck the volume per MiB instead of
// assuming the reported Content-Length will fit for the entire transfer.
type subtitleWriter struct {
	file      *os.File
	remaining int64
}

func (w *subtitleWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > w.remaining {
		free, ok := freeBytes(filepath.Dir(w.file.Name()))
		if !ok || free < reserveSpace+diskMargin+int64(len(p)) {
			return 0, errSubtitleSpace
		}
		w.remaining = min(mib, free-reserveSpace-diskMargin)
	}
	n, err := w.file.Write(p)
	w.remaining -= int64(n)
	return n, err
}

// SUP is binary, large and already timed. Spool directly to the session's
// private temp file without materializing the whole subtitle in memory.
func (s *stream) downloadSUP(path, canonical string) (any, error) {
	f, err := s.subtitleFile("sup")
	if err != nil {
		return nil, err
	}
	name := f.Name()
	keep := false
	defer func() {
		if !keep {
			f.Close()
			os.Remove(name)
		}
	}()
	write := func(link string) error {
		if _, e := s.c.transferAsset(s.ctx, link, 256*mib, nil, &subtitleWriter{file: f}); e != nil {
			return e
		}
		var header [13]byte
		if _, e := f.ReadAt(header[:], 0); e != nil || string(header[:2]) != "PG" {
			return errBadSUP
		}
		return nil
	}
	err = write(path)
	if path != canonical && (errors.Is(err, errNotFound) || errors.Is(err, errBadSUP)) {
		if f.Truncate(0) != nil {
			return nil, errors.New("无法重置字幕缓存")
		}
		if _, e := f.Seek(0, 0); e != nil {
			return nil, e
		}
		err = write(canonical)
	}
	if err != nil {
		return nil, err
	}
	if f.Close() != nil {
		return nil, errors.New("保存图形字幕失败")
	}
	s.session.mu.Lock()
	defer s.session.mu.Unlock()
	if s.ctx.Err() != nil {
		return nil, context.Canceled
	}
	s.session.temp = append(s.session.temp, name)
	keep = true
	return name, nil
}

var errBadSUP = errors.New("服务器未提供原始 PGS/SUP 图形字幕")
