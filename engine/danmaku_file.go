//go:build !windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

func pasteEpisodeLink() string { return "" }

// Android copies the selected document into a private, short-lived cache file.
// Only accept the generated basename, never a path supplied by a media server.
func selectDanmuFile(name string) (string, error) {
	if filepath.Base(name) != name || !strings.HasPrefix(name, "lp-dm-") || !strings.HasSuffix(name, ".tmp") {
		return "", errors.New("请选择本地弹幕文件")
	}
	return filepath.Join(os.TempDir(), name), nil
}
