package main

import (
	"archive/zip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func prepareInstall(info releaseInfo) (releaseInfo, error) {
	if runtime.GOOS != "windows" {
		return info, nil
	}
	exe, e := os.Executable()
	if e != nil || !strings.EqualFold(filepath.Base(exe), "LoserPlayer.exe") {
		return info, errors.New("请从原始 LoserPlayer.exe 启动更新")
	}
	stage, e := unpackWindows(info.Path, info.Version, filepath.Dir(exe))
	if e != nil {
		return info, e
	}
	info.Path = stage
	return info, nil
}

// Stage beside the executable for same-volume moves. Only shipped application
// files can enter the stage, never cache, configuration or arbitrary paths.
func unpackWindows(path, v, parent string) (string, error) {
	allowed := map[string]bool{
		"LoserPlayer.exe": true, "libmpv-2.dll": true, "loser_net.dll": true, "controls.lua": true,
		"fonts/wqy-zenhei.ttc": true, "THIRD-PARTY.md": true, "README.md": true,
		"licenses/FONT-LICENSE.txt": true, "licenses/GO-NOTICES.txt": true, "licenses/go-sqlite3.txt": true,
		"licenses/GPL-2": true, "licenses/GPL-3": true,
	}
	invalid := errors.New("Windows 更新包内容不完整或不受支持")
	z, e := zip.OpenReader(path)
	if e != nil {
		return "", invalid
	}
	defer z.Close()
	prefix := "LoserPlayer-" + v + "-win-x64/"
	var total uint64
	for _, entry := range z.File {
		name, ok := strings.CutPrefix(entry.Name, prefix)
		if !ok || !allowed[name] || !entry.Mode().IsRegular() || entry.UncompressedSize64 == 0 || entry.UncompressedSize64 > 384<<20 {
			return "", invalid
		}
		delete(allowed, name)
		total += entry.UncompressedSize64
	}
	if len(allowed) != 0 || total > 768<<20 {
		return "", invalid
	}
	if n, ok := freeBytes(parent); ok && n < int64(total)+16*mib {
		return "", errors.New("播放器目录磁盘空间不足")
	}
	stage, e := os.MkdirTemp(parent, ".loser-update-")
	if e != nil {
		return "", errors.New("播放器目录不可写，请解压到用户可写目录")
	}
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(stage)
		}
	}()
	for _, entry := range z.File {
		dest := filepath.Join(stage, filepath.FromSlash(strings.TrimPrefix(entry.Name, prefix)))
		if os.MkdirAll(filepath.Dir(dest), 0700) != nil {
			return "", errors.New("创建更新目录失败")
		}
		if extractApplicationFile(entry, dest) != nil {
			return "", errors.New("解压更新包失败，当前版本未修改")
		}
	}
	ok = true
	return stage, nil
}
func extractApplicationFile(entry *zip.File, dest string) error {
	src, e := entry.Open()
	if e != nil {
		return e
	}
	defer src.Close()
	out, e := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if e != nil {
		return e
	}
	n, e := io.Copy(out, io.LimitReader(src, int64(entry.UncompressedSize64)+1))
	err := out.Close()
	if e != nil || n != int64(entry.UncompressedSize64) {
		return io.ErrUnexpectedEOF
	}
	return err
}
