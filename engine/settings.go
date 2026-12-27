package main

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
)

// Settings are per Windows user, independent of the active server and vault.
type settings struct {
	MiB, Seconds                          int64
	Percent                               float64
	Directory                             string
	Speed                                 float64
	Jump                                  int
	Software, Fullscreen                  bool
	CacheGiB, HistoryDays, Intro, Credits int
	CacheMode                             string `json:",omitempty"`
	CacheMiB                              int64  `json:",omitempty"`
	AutoNext, AutoIntro, AutoCredits      bool
	PreloadNext, InstantResume            bool
	DanmuDefault, DanmuDisabled           bool
	DanmuStyle                            danmuStyle
	SleepMinutes, EpisodeLimit, QuotaGiB  int
	Keys                                  string
	Revision                              int
	SDR, DisableDolbySW                   bool
	ExitOnClose                           bool `json:",omitempty"`
}

// Set once by the Android initializer before the first engine request.
var platformCache string
var defaultCacheGiB = 20

func defaults() settings {
	return settings{Revision: 7, PreloadNext: true, DanmuStyle: defaultDanmuStyle(), InstantResume: true, DanmuDefault: true, Percent: 20, Speed: 1, Jump: 10, CacheGiB: defaultCacheGiB, HistoryDays: 30, Intro: 30}
}

type danmuStyle struct {
	Area, Scale, Opacity, Density int
	Size                          int `json:",omitempty"` // legacy desktop presets
	Monochrome, ConvertFaces      bool
	Words                         string
}

func defaultDanmuStyle() danmuStyle {
	return danmuStyle{Area: 50, Scale: 100, Opacity: 85, Density: 6, ConvertFaces: true}
}
func (v *settings) validate() error {
	if v.DanmuStyle == (danmuStyle{}) {
		v.DanmuStyle = defaultDanmuStyle()
	}
	style := v.DanmuStyle
	if style.Scale < 50 || style.Scale > 170 || style.Size != 0 {
		return errors.New("弹幕文字大小请填写 50–170 之间的整数百分比")
	}
	if !(style.Area == 25 || style.Area == 50 || style.Area == 75) || !(style.Opacity == 55 || style.Opacity == 70 || style.Opacity == 85 || style.Opacity == 100) || !(style.Density == 3 || style.Density == 6 || style.Density == 10) || len([]rune(style.Words)) > 180 {
		return errors.New("请检查弹幕样式，屏蔽词最多 180 字")
	}

	if v.MiB < 0 || v.MiB > 1048576 || v.Seconds < 0 || v.Seconds > 86400 || v.Percent < 0 || v.Percent > 100 || math.IsNaN(v.Percent) {
		return errors.New("请输入 0–1048576 MiB、0–86400 秒及 0–100% 范围内的值")
	}
	if v.MiB == 0 && v.Seconds == 0 && v.Percent == 0 {
		v.Percent = defaults().Percent
	}
	if v.Speed < 0.25 || v.Speed > 4 || math.IsNaN(v.Speed) || v.Jump < 1 || v.Jump > 120 {
		return errors.New("倍速范围为 0.25–4，跳转范围为 1–120 秒")
	}
	if v.CacheMode != "" && v.CacheMode != "smart" && v.CacheMode != "manual" && v.CacheMode != "memory" {
		return errors.New("请选择有效的缓存模式")
	}
	if v.CacheMiB != 0 && (v.CacheMiB < minVideoStore/mib || v.CacheMiB > 4096*1024) {
		return errors.New("视频缓存上限应为 64–4194304 MiB")
	}
	if v.CacheGiB < 1 || v.CacheGiB > 4096 {
		return errors.New("视频缓存上限应为 1–4096 GiB")
	}
	if v.HistoryDays < 7 || v.HistoryDays > 180 {
		return errors.New("统计保留时间应为 7–180 天")
	}
	if v.Intro < 0 || v.Intro > 3600 {
		return errors.New("跳过片头允许 0–3600 秒，0 为关闭")
	}
	if v.Credits < 0 || v.Credits > 3600 {
		return errors.New("片尾提前时间允许 0–3600 秒，0 使用最后 5%")
	}
	if v.SleepMinutes < 0 || v.SleepMinutes > 1440 || v.EpisodeLimit < 0 || v.EpisodeLimit > 999 || v.QuotaGiB < 0 || v.QuotaGiB > 1000000 {
		return errors.New("定时 0–1440 分钟，集数 0–999，月提醒 0–1000000 GiB")
	}
	if err := checkKeys(v.Keys); err != nil {
		return err
	}
	v.Directory = strings.TrimSpace(v.Directory)
	if strings.ContainsAny(v.Directory, "\x00\r\n") {
		return errors.New("缓存目录无效")
	}
	return nil
}

func (v settings) directory() (string, error) {
	path := v.Directory
	if platformCache != "" {
		if path == "" {
			return platformCache, nil
		}
		if filepath.Clean(path) != platformCache {
			return "", errors.New("仅可使用应用专属缓存目录")
		}
		return platformCache, nil
	}
	if !filepath.IsAbs(path) {
		exe, err := os.Executable()
		if err != nil {
			return "", errors.New("无法获取播放器位置")
		}
		if path == "" {
			path = "cache"
		}
		if filepath.VolumeName(path) != "" || os.IsPathSeparator(path[0]) {
			return "", errors.New("请填写完整目录或相对播放器的目录")
		}
		path = filepath.Join(filepath.Dir(exe), path)
	}
	return filepath.Clean(path), nil
}

func settingsPath() (string, error) {
	root, err := os.UserConfigDir()
	if err != nil {
		return "", errors.New("无法获取当前用户的配置目录")
	}
	return filepath.Join(root, "LoserPlayer", "playback.json"), nil
}

func readSettings() (settings, error) {
	v := defaults()
	path, err := settingsPath()
	if err != nil {
		return v, err
	}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return v, nil
	}
	if err != nil {
		return v, errors.New("无法读取播放设置")
	}
	defer f.Close()
	raw, err := readLimited(f, 128<<10)
	// A saved time/size from an older version must not inherit a new percentage.
	v.Percent = 0
	v.Revision = 0
	if err != nil || json.Unmarshal(raw, &v) != nil {
		return defaults(), errors.New("播放设置无效，请重新保存")
	}
	// The previous desktop renderer drew the four presets at 20/26/32/38.
	s := &v.DanmuStyle
	switch s.Size {
	case 14, 18, 22, 26:
		s.Scale, s.Size = ((s.Size*3/2-1)*100+13)/26, 0
	}
	if v.validate() != nil {
		return defaults(), errors.New("播放设置无效，请重新保存")
	}
	// Upgrade the old percentage-only default. A custom combination remains intact.
	if v.Revision < 7 && v.MiB == 0 && v.Seconds == 0 && v.Percent == 30 {
		v.Percent = 20
	}
	// Before smart caching, Android saved the TV/phone default even
	// when the cache settings were never touched. Keep explicit overrides.
	if v.CacheMode == "" && cacheDevice.video > 0 && v.CacheGiB != defaultCacheGiB {
		v.CacheMode = "manual"
	}
	v.Revision = 7
	return v, nil
}

func saveSettings(v settings) (settings, error) {
	v.Revision = 7
	if err := v.validate(); err != nil {
		return v, err
	}
	dir, err := v.directory()
	if err != nil {
		return v, err
	}
	// Mobile settings live outside the reclaimable cache. Users must be
	// able to reduce or turn off the disk cache even when it is unavailable.
	if platformCache == "" && v.mode() != "memory" {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return v, errors.New("无法创建缓存目录，请检查播放设置")
		}
		f, err := os.CreateTemp(dir, ".write-check-*")
		if err != nil {
			return v, errors.New("缓存目录不可写，请更换目录")
		}
		f.Close()
		os.Remove(f.Name())
	}
	path, err := settingsPath()
	if err != nil {
		return v, err
	}
	prior, _ := readSettings()
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil || os.MkdirAll(filepath.Dir(path), 0700) != nil || atomicSave(path, raw) != nil {
		return v, errors.New("无法保存播放设置，请检查当前用户的配置目录")
	}
	old, oldErr := prior.directory()
	reset := !v.PreloadNext || old != dir || v.mode() == "memory"
	if c := current.Load(); c != nil {
		c.setImageDirectory(v)
		if v.DanmuDisabled {
			c.danmu.reset()
		}
		if reset {
			c.episode.stopAndWait()
		}
	}
	if prior.PreloadNext && oldErr == nil && reset {
		clearEpisode(old)
	}
	pruneHistory(v.HistoryDays)
	v.trim(dir)
	return v, nil
}

type cachePlan struct {
	Limited bool `json:",omitempty"`
	Basis   string
	Bytes   int64
	Seconds float64
}

// A percentage always refers to the complete, selected file. The verified
// Content-Range length wins over metadata, including for resumed playback.
func (v settings) plan(size, ticks, bitrate int64) cachePlan {
	duration := float64(ticks) / 1e7
	if duration <= 0 && bitrate > 0 {
		duration = float64(size) * 8 / float64(bitrate)
	}
	p := cachePlan{Basis: "大小", Bytes: min(size, v.MiB*mib)}
	if n := min(size, int64(math.Ceil(float64(size)*v.Percent/100))); n > p.Bytes {
		p.Basis, p.Bytes = "百分比", n
	}
	if duration > 0 {
		sec := min(duration, float64(v.Seconds))
		if n := min(size, int64(math.Ceil(float64(size)*(sec/duration)))); n > 0 && n >= p.Bytes {
			return cachePlan{Basis: "时间", Bytes: n, Seconds: sec}
		}
		p.Seconds = duration * (float64(p.Bytes) / float64(size))
	}
	if p.Bytes == 0 {
		// No rate or duration yet. mpv can still buffer by time. Retry with
		// the decoder's duration once the first frame becomes available.
		p.Basis, p.Seconds = "时间", float64(v.Seconds)
	}
	return p
}
