//go:build linux || ios

package main

import "syscall"

func freeBytes(dir string) (int64, bool) {
	var info syscall.Statfs_t
	if syscall.Statfs(dir, &info) != nil {
		return 0, false
	}
	return int64(info.Bavail) * int64(info.Bsize), true
}
