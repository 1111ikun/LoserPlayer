package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// A receiver is started only by an explicit action on the signed-in TV.
// The local handle distinguishes an old UI's cleanup from a new grant.
type embyReceiver struct {
	id     string
	ctx    context.Context
	cancel context.CancelFunc
	events chan timedTVEvent
}
type tvEvent struct {
	Action, Value string
	Position      int64
}

var errTVClosed = errors.New("遥控已结束，请在电视上重新开启")

func (c *client) receiverCommand(q command) (any, error) {
	if q.LoginID != c.loginID || c.loginID == 0 || c.user == "" || c.token == "" {
		return nil, errTVClosed
	}
	if q.Kind == "listen" {
		return c.startReceiver()
	}
	r := c.receiver.Load()
	if r == nil || r.id != q.ID || r.ctx.Err() != nil {
		return nil, errTVClosed
	}
	switch q.Kind {
	case "leave":
		r.cancel()
		return true, nil
	case "receive":
		return receiveTV(r.ctx, r.events)
	}
	return nil, errTVClosed
}

func (c *client) startReceiver() (any, error) {
	ctx, cancel := context.WithTimeout(c.ctx, 2*time.Hour)
	r := &embyReceiver{rand.Text(), ctx, cancel, make(chan timedTVEvent, 4)}
	if !c.receiver.CompareAndSwap(nil, r) {
		cancel()
		return nil, errors.New("电视遥控连接中，请稍后重试")
	}
	ready := false
	defer func() {
		if !ready {
			cancel()
			c.receiver.CompareAndSwap(r, nil)
		}
	}()
	// Emby 4.8 authenticates this upgrade via the standard WebSocket query.
	// Use the current server and no redirects. Never return the URL or raw errors.
	endpoint := *c.root
	endpoint.Path += "/embywebsocket"
	endpoint.RawQuery = url.Values{"api_key": {c.token}, "deviceId": {c.device}}.Encode()
	if endpoint.Scheme == "https" {
		endpoint.Scheme = "wss"
	} else {
		endpoint.Scheme = "ws"
	}
	dial, done := context.WithTimeout(ctx, 9*time.Second)
	sock, _, err := websocket.Dial(dial, endpoint.String(), &websocket.DialOptions{HTTPClient: remoteHTTP})
	done()
	if err != nil {
		return nil, errors.New("电视连接失败，请确认服务器支持 Emby WebSocket")
	}
	sock.SetReadLimit(128 << 10)
	caps := map[string]any{"PlayableMediaTypes": []string{"Video"}, "SupportsMediaControl": true, "SupportedCommands": []string{"MoveRight", "MoveLeft", "MoveUp", "MoveDown", "Select", "Back", "SendString"}}
	if c.remoteCall(ctx, "/Sessions/Capabilities/Full", caps, nil, "POST") != nil || ctx.Err() != nil {
		sock.CloseNow()
		return nil, errors.New("服务器不支持开启 Emby 遥控")
	}
	ready = true
	// Keep an explicitly enabled connection alive through idle reverse proxies.
	// A lost receiver must not stay selectable until the two-hour timer expires.
	go func() {
		tick := time.NewTicker(35 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				wait, stop := context.WithTimeout(ctx, 8*time.Second)
				err := sock.Ping(wait)
				stop()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()
	go func() {
		defer c.receiver.CompareAndSwap(r, nil)
		defer cancel()
		defer sock.CloseNow()
		for {
			_, b, err := sock.Read(ctx)
			if err != nil {
				return
			}
			ev := decodeTVEvent(b, c.user)
			if ev.Action == "" {
				continue
			}
			select {
			case r.events <- timedTVEvent{ev, time.Now()}:
			case <-ctx.Done():
				return
			default: // Bound a burst of repeated direction keys.
			}
		}
	}()
	return map[string]any{"ID": r.id}, nil
}

func decodeTVEvent(b []byte, owner string) tvEvent {
	var msg struct {
		MessageType string
		Data        struct {
			ControllingUserId, Name, Command, PlayCommand string
			Arguments                                     map[string]string
			ItemIds                                       []json.RawMessage
			StartPositionTicks                            int64
			SeekPositionTicks                             *int64
		}
	}
	if json.Unmarshal(b, &msg) != nil || owner == "" || msg.Data.ControllingUserId != owner {
		return tvEvent{}
	}
	d := msg.Data
	switch msg.MessageType {
	case "GeneralCommand":
		if d.Name == "SendString" {
			text := strings.TrimSpace(d.Arguments["String"])
			if text != "" && len(text) <= 512 {
				return tvEvent{Action: "search", Value: text}
			}
		}
		return tvEvent{Action: map[string]string{"MoveRight": "right", "MoveLeft": "left", "MoveUp": "up", "MoveDown": "down", "Select": "enter", "Back": "back"}[d.Name]}
	case "Playstate":
		if d.Command == "Seek" && d.SeekPositionTicks != nil && *d.SeekPositionTicks >= 0 {
			return tvEvent{Action: "seekTo", Position: *d.SeekPositionTicks / 10000}
		}
		return tvEvent{Action: map[string]string{"Pause": "pause", "Unpause": "resume", "PlayPause": "toggle", "Stop": "stop"}[d.Command]}
	case "Play":
		if d.PlayCommand != "PlayNow" || len(d.ItemIds) != 1 {
			return tvEvent{}
		}
		var id string
		if json.Unmarshal(d.ItemIds[0], &id) != nil {
			number, err := strconv.ParseUint(string(d.ItemIds[0]), 10, 64)
			if err != nil {
				return tvEvent{}
			}
			id = strconv.FormatUint(number, 10)
		}
		if id == "" || len(id) > 128 || strings.Trim(id, "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ-_") != "" {
			return tvEvent{}
		}
		return tvEvent{Action: "play", Value: id, Position: max(0, d.StartPositionTicks)}
	}
	return tvEvent{}
}

type timedTVEvent struct {
	ev tvEvent
	at time.Time
}

func receiveTV(ctx context.Context, events <-chan timedTVEvent) (any, error) {
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, errTVClosed
		case e := <-events:
			if ctx.Err() != nil {
				return nil, errTVClosed
			}
			if time.Since(e.at) < 600*time.Millisecond {
				return e.ev, nil
			}
		case <-timer.C:
			return tvEvent{}, nil
		}
	}
}
