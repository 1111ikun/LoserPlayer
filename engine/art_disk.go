package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const imageDiskLimit = 512 * mib
const imageMemoryLimit = 48 * mib

var imageStore struct {
	sync.Mutex
	next  map[string]time.Time
	added map[string]int
}

func (c *client) setupImages() {
	prefs, _ := readSettings()
	c.setImageDirectory(prefs)
}
func (c *client) setImageDirectory(prefs settings) {
	dir, err := prefs.directory()
	if err != nil {
		return
	}
	c.art.Lock()
	c.art.dir = filepath.Join(dir, "images-v1")
	c.art.Unlock()
}

func (c *client) imageFile(dir, path string) string {
	if dir == "" || c.user == "" {
		return ""
	}
	id := sha256.Sum256([]byte(c.root.String() + "\x00" + c.user + "\x00" + path))
	return filepath.Join(dir, hex.EncodeToString(id[:])+".img")
}

// Only cache recognized, non-placeholder image bodies. A bad local entry
// falls through to the regular authenticated request.
func cacheableImage(b []byte) bool {
	return len(b) > 128 && (string(b[:2]) == "\xff\xd8" || string(b[:8]) == "\x89PNG\r\n\x1a\n" || string(b[0:4]) == "RIFF" && string(b[8:12]) == "WEBP")
}

// MG marks authenticated derivatives private, no-cache. Revalidate
// with its ETag before reusing bytes across logins. Never cache no-store.
type imageRecord struct {
	data      []byte
	validator string
	save      bool
}

func diskImage(file string, tagged bool, limit int64) imageRecord {
	if file == "" {
		return imageRecord{}
	}
	ttl := 30 * 24 * time.Hour
	if !tagged {
		ttl = 6 * time.Hour
	}
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit+1025 || time.Since(info.ModTime()) > ttl {
		return imageRecord{}
	}
	f, err := os.Open(file)
	if err != nil {
		return imageRecord{}
	}
	defer f.Close()
	b, err := readLimited(f, limit+1025)
	tag, data, ok := bytes.Cut(b, []byte{'\n'})
	if err != nil || !ok || len(tag) > 1024 || bytes.ContainsAny(tag, "\r\x00") || int64(len(data)) > limit || !cacheableImage(data) {
		return imageRecord{}
	}
	return imageRecord{data: data, validator: string(tag)}
}

func saveImage(file string, b []byte, validator string) {
	if file == "" || !cacheableImage(b) || len(validator) > 1024 || strings.ContainsAny(validator, "\r\n\x00") {
		return
	}
	dir := filepath.Dir(file)
	if os.MkdirAll(dir, 0700) != nil {
		return
	}
	f, err := os.CreateTemp(dir, ".image-*")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	if _, err = f.WriteString(validator + "\n"); err == nil {
		_, err = f.Write(b)
	}
	if f.Close() != nil || err != nil || os.Rename(f.Name(), file) != nil {
		return
	}

	imageStore.Lock()
	defer imageStore.Unlock()
	if imageStore.next == nil {
		imageStore.next = make(map[string]time.Time)
		imageStore.added = make(map[string]int)
	}
	imageStore.added[dir] += len(b)
	if time.Now().Before(imageStore.next[dir]) && imageStore.added[dir] < 16*mib {
		return
	}
	imageStore.next[dir] = time.Now().Add(time.Hour)
	imageStore.added[dir] = 0
	go pruneImages(dir, imageDiskLimit)
}

func pruneImages(dir string, limit int64) {
	list, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var files []os.FileInfo
	var total int64
	for _, entry := range list {
		name := entry.Name()
		if len(name) != 68 || !strings.HasSuffix(name, ".img") {
			continue
		}
		if _, err := hex.DecodeString(name[:64]); err != nil {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		files = append(files, info)
		total += info.Size()
	}
	sort.Slice(files, func(i, j int) bool { return files[i].ModTime().Before(files[j].ModTime()) })
	for _, f := range files {
		if total <= limit && time.Since(f.ModTime()) <= 30*24*time.Hour {
			break
		}
		if os.Remove(filepath.Join(dir, f.Name())) == nil {
			total -= f.Size()
		}
	}
}
