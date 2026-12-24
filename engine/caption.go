package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// Independent from the playback/cache snapshot. A live subtitle change must
// neither reconfigure the stream nor overwrite other settings open in the UI.
type captionStyle struct{ Scale, Ink, Background int }

var captionMu sync.Mutex

func (v captionStyle) valid() bool {
	return v.Scale >= 60 && v.Scale <= 200 && v.Scale%10 == 0 && v.Ink >= 0 && v.Ink <= 4 && v.Background >= 0 && v.Background <= 4
}
func captions(change *captionStyle) (captionStyle, error) {
	captionMu.Lock()
	defer captionMu.Unlock()
	d := captionStyle{Scale: 100}
	p, err := settingsPath()
	if err != nil {
		return d, err
	}
	p = filepath.Join(filepath.Dir(p), "subtitle-style.json")
	if change == nil {
		raw, e := os.ReadFile(p)
		if os.IsNotExist(e) {
			return d, nil
		}
		var v captionStyle
		if e != nil || json.Unmarshal(raw, &v) != nil || !v.valid() {
			return d, errors.New("无法读取字幕样式")
		}
		return v, nil
	}
	if !change.valid() {
		return d, errors.New("字幕样式无效")
	}
	b, _ := json.Marshal(change)
	if os.MkdirAll(filepath.Dir(p), 0700) != nil || atomicSave(p, b) != nil {
		return d, errors.New("字幕样式保存失败")
	}
	return *change, nil
}
