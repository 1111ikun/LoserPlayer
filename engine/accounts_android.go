package main

/*
#include <stdint.h>
*/
import "C"
import (
	"os"
	"path/filepath"
	"time"
	_ "time/tzdata"
	"unsafe"
)

// LPAndroidInit runs once on a worker before exposing the engine to the UI.
// The random data key is unwrapped by Android Keystore for this app only.
//
//export LPAndroidInit
func LPAndroidInit(config, cache, zone *C.char, key *C.char, device, tier C.int) C.int {
	root, temp := C.GoString(config), C.GoString(cache)
	if !filepath.IsAbs(root) || !filepath.IsAbs(temp) || key == nil {
		return 0
	}
	if os.Setenv("XDG_CONFIG_HOME", root) != nil || os.Setenv("TMPDIR", temp) != nil || os.Setenv("HOME", root) != nil {
		return 0
	}
	platformCache = filepath.Join(temp, "video")
	cacheDevice = androidProfile(int(tier))
	_ = os.MkdirAll(platformCache, 0700) // Media caches are optional even on first launch.
	defaultCacheGiB = 4
	deviceLabel = "Android Mobile"
	switch device {
	case 1:
		defaultCacheGiB = 2
		deviceLabel = "Android TV"
	case 2:
		deviceLabel = "Android Pad"
	}
	agent = platformAgent(deviceLabel)
	if loc, err := time.LoadLocation(C.GoString(zone)); err == nil {
		time.Local = loc
	}
	return C.int(initStorage(C.GoBytes(unsafe.Pointer(key), 32), "LoserPlayer/android/v1"))
}

// Kotlin moves this encrypted file using the system document picker.
func backupDialog(bool) (string, error) { return filepath.Join(os.TempDir(), "transfer.lpvault"), nil }
func folderDialog() (string, error)     { return platformCache, nil }
