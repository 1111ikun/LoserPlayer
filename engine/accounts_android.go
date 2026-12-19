package main

/*
#include <stdint.h>
*/
import "C"
import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"time"
	_ "time/tzdata"
	"unsafe"
)

var storageKey cipher.AEAD

// LPAndroidInit runs once on a worker before exposing the engine to the UI.
// The random data key is unwrapped by Android Keystore for this app only.
//
//export LPAndroidInit
func LPAndroidInit(config, cache, zone *C.char, key *C.char, tv C.int) C.int {
	root, temp := C.GoString(config), C.GoString(cache)
	if !filepath.IsAbs(root) || !filepath.IsAbs(temp) || key == nil {
		return 0
	}
	if os.Setenv("XDG_CONFIG_HOME", root) != nil || os.Setenv("TMPDIR", temp) != nil || os.Setenv("HOME", root) != nil {
		return 0
	}
	platformCache = filepath.Join(temp, "video")
	if os.MkdirAll(platformCache, 0700) != nil {
		return 0
	}
	defaultCacheGiB = 4
	deviceLabel = "Android Mobile"
	if tv != 0 {
		defaultCacheGiB = 2
		deviceLabel = "Android TV"
	}
	agent = platformAgent(deviceLabel)
	if loc, err := time.LoadLocation(C.GoString(zone)); err == nil {
		time.Local = loc
	}
	b := C.GoBytes(unsafe.Pointer(key), 32)
	block, err := aes.NewCipher(b)
	clear(b)
	if err != nil {
		return 0
	}
	storageKey, err = cipher.NewGCM(block)
	if err != nil {
		return 0
	}
	return 1
}

func localCrypt(data []byte, encrypt bool) ([]byte, error) {
	if storageKey == nil {
		return nil, errors.New("本机密钥不可用")
	}
	n := storageKey.NonceSize()
	context := []byte("LoserPlayer/android/v1")
	if encrypt {
		nonce := make([]byte, n)
		if _, err := rand.Read(nonce); err != nil {
			return nil, err
		}
		return storageKey.Seal(nonce, nonce, data, context), nil
	}
	if len(data) < n+storageKey.Overhead() {
		return nil, errors.New("本机数据已损坏")
	}
	return storageKey.Open(nil, data[:n], data[n:], context)
}

// Kotlin moves this encrypted file using the system document picker.
func backupDialog(bool) (string, error) { return filepath.Join(os.TempDir(), "transfer.lpvault"), nil }
func folderDialog() (string, error)     { return platformCache, nil }
