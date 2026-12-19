package main

import "C"
import (
	"os"
	"path/filepath"
	"time"
	_ "time/tzdata"
	"unsafe"
)

// The Keychain entry and the app sandbox belong to this installation.
//
//export LPiOSInit
func LPiOSInit(home, cache, zone, key *C.char) C.int {
	root, temp := C.GoString(home), C.GoString(cache)
	if key == nil || !filepath.IsAbs(root) || !filepath.IsAbs(temp) || os.Setenv("HOME", root) != nil {
		return 0
	}
	deviceLabel = "iPhone"
	agent = platformAgent(deviceLabel)
	defaultCacheGiB = 4
	platformCache = filepath.Join(temp, "video")
	if os.MkdirAll(platformCache, 0700) != nil {
		return 0
	}
	if zone, err := time.LoadLocation(C.GoString(zone)); err == nil {
		time.Local = zone
	}
	return C.int(initStorage(C.GoBytes(unsafe.Pointer(key), 32), "LoserPlayer/ios/v1"))
}

func backupDialog(bool) (string, error) { return filepath.Join(os.TempDir(), "transfer.lpvault"), nil }
func folderDialog() (string, error)     { return platformCache, nil }
