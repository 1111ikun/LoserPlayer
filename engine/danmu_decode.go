package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
)

func dmAPIError(code json.Number) error {
	switch code.String() {
	case "1003":
		return dmServiceError("弹幕源提示资源不可用或没有权限（1003），请检查服务地址和授权")
	case "401", "403":
		return dmServiceError("弹幕源拒绝访问，请检查地址和授权")
	case "429":
		return dmServiceError("弹幕源请求过多，请稍后重试（429）")
	}
	return errDanmu
}

func parseDanmu(raw []byte) ([]danmuLine, error) {
	if len(raw) > 6*mib {
		return nil, errDanmuData
	}
	return decodeDanmu(context.Background(), bytes.NewReader(raw), 0, 6*mib)
}

// Dense movies can exceed 100,000 comments. Stream records and progressively
// thin the sample instead of truncating the second half of a movie.
func decodeDanmu(ctx context.Context, src io.Reader, ticks, limit int64) ([]danmuLine, error) {
	return decodeDanmuStream(ctx, src, ticks, limit, 0)
}

// Sample mode validates only the first few usable records, then closes the
// response immediately. Playback and file import always validate the full body.
func decodeDanmuStream(ctx context.Context, src io.Reader, ticks, limit int64, sample int) ([]danmuLine, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	limited := &io.LimitedReader{R: src, N: limit + 1}
	reader := bufio.NewReader(limited)
	if prefix, _ := reader.Peek(3); bytes.Equal(prefix, []byte{0xef, 0xbb, 0xbf}) {
		reader.Discard(3)
	}
	var xmlFormat bool
	for {
		ch, err := reader.ReadByte()
		if limited.N == 0 {
			return nil, errDanmuData
		}
		if err == io.EOF {
			return nil, nil
		}
		if err != nil {
			return nil, errDanmu
		}
		if !strings.ContainsRune(" \t\r\n", rune(ch)) {
			xmlFormat = ch == '<'
			reader.UnreadByte()
			break
		}
	}
	var out []danmuLine
	stride, total := 1, 0
	add := func(p, msg string, xmlStyle bool) {
		if len(p) > 512 || len(msg) > 1024 {
			return
		}
		parts := strings.SplitN(p, ",", 5)
		idx := 2
		if xmlStyle {
			idx = 3
		}
		if len(parts) <= idx {
			return
		}
		at, err := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
		if err != nil || math.IsNaN(at) || at < 0 || at > 86400 {
			return
		}
		mode, _ := strconv.Atoi(strings.TrimSpace(parts[1]))
		switch mode {
		case 1, 2, 3:
			mode = 1
		case 4, 5:
		default:
			return
		}
		color, err := strconv.ParseUint(strings.TrimSpace(parts[idx]), 10, 32)
		if err != nil || color > 0xffffff {
			color = 0xffffff
		}
		if s := shortDanmu(msg, 70); s != "" {
			total++
			if (total-1)%stride != 0 {
				return
			}
			if len(out) == 50000 {
				for i := range len(out) / 2 {
					out[i] = out[2*i]
				}
				clear(out[len(out)/2:])
				out = out[:len(out)/2]
				stride *= 2
			}
			out = append(out, danmuLine{At: int(math.Round(at * 1000)), Mode: mode, Color: int(color), Text: s})
		}
	}
	if xmlFormat {
		dec := xml.NewDecoder(reader)
		var valid bool
		for {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			token, err := dec.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, errDanmuData
			}
			start, ok := token.(xml.StartElement)
			if !ok {
				continue
			}
			if start.Name.Local == "i" {
				valid = true
			}
			if start.Name.Local != "d" {
				continue
			}
			var m string
			if dec.DecodeElement(&m, &start) != nil {
				return nil, errDanmuData
			}
			var params, resource string
			for _, attr := range start.Attr {
				switch attr.Name.Local {
				case "p":
					params = attr.Value
				case "resource_id", "resourceId":
					resource = attr.Value
				}
			}
			add(params, danmuResourceText(m, resource), true)
			if valid && sample > 0 && len(out) >= sample {
				return filterDanmu(out), nil
			}
		}
		if !valid {
			return nil, errDanmuData
		}
	} else if err := decodeDanmuJSON(ctx, reader, ticks, func(p, m string) bool {
		add(p, m, false)
		return sample > 0 && len(out) >= sample
	}); err != nil {
		return nil, err
	}
	if limited.N == 0 {
		return nil, errDanmuData
	}
	return filterDanmu(out), nil
}

func decodeDanmuJSON(ctx context.Context, r io.Reader, ticks int64, add func(string, string) bool) error {
	dec := json.NewDecoder(r)
	if t, e := dec.Token(); e != nil || t != json.Delim('{') {
		return errDanmuData
	}
	var code json.Number
	var duration json.RawMessage
	success, found := true, false
	for dec.More() {
		k, e := dec.Token()
		key, ok := k.(string)
		if e != nil || !ok {
			return errDanmuData
		}
		switch strings.ToLower(key) {
		case "success":
			e = dec.Decode(&success)
		case "errorcode":
			e = dec.Decode(&code)
		case "videoduration":
			e = dec.Decode(&duration)
		case "comments":
			t, err := dec.Token()
			if found || err != nil || (t != nil && t != json.Delim('[')) {
				return errDanmuData
			}
			found = true
			if t == nil {
				continue
			}
			for dec.More() {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				var row struct {
					P, M          string
					ResourceID    any `json:"resource_id"`
					ResourceCamel any `json:"resourceId"`
				}
				if dec.Decode(&row) != nil {
					return errDanmuData
				}
				id, _ := row.ResourceID.(string)
				if id == "" {
					id, _ = row.ResourceCamel.(string)
				}
				if add(row.P, danmuResourceText(row.M, id)) {
					if !success {
						return dmAPIError(code)
					}
					return nil
				}
			}
			if t, err := dec.Token(); err != nil || t != json.Delim(']') {
				return errDanmuData
			}
		default:
			var ignored json.RawMessage
			e = dec.Decode(&ignored)
		}
		if e != nil {
			return errDanmuData
		}
	}
	if t, e := dec.Token(); e != nil || t != json.Delim('}') {
		return errDanmuData
	}
	if _, e := dec.Token(); e != io.EOF {
		return errDanmuData
	}
	if !success {
		return dmAPIError(code)
	}
	if !found {
		return errDanmuData
	}
	if ticks > 0 {
		seconds, _ := strconv.ParseFloat(strings.Trim(string(duration), `"`), 64)
		if seconds > 0 && seconds <= 86400 && differentCut(ticks, int64(seconds*1000)) {
			return errors.New("弹幕对应的片长不同，请手动选择版本")
		}
	}
	return nil
}
