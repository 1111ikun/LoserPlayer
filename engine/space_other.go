//go:build !windows && !linux && !ios

package main

func freeBytes(dir string) (int64, bool) { return 0, false }
