package main

import (
	"errors"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// QR authorization exchanges only the TV's single-use challenge. Emby tokens
// never leave the native account store, including in error responses.
func tvCommand(q command) (any, error) {
	var c *client
	public := false
	switch q.Kind {
	case "login", "redeem", "check", "cancel":
		public = q.Server != ""
	case "approve", "remote", "accept", "receive", "send", "leave", "status":
	default:
		return nil, errors.New("无效的电视操作")
	}
	if public {
		var err error
		c, err = newClient(q.Server)
		if err != nil {
			return nil, err
		}
		c.device = deviceID()
		defer func() {
			if current.Load() != c {
				c.cancel()
				c.network.active.Load().close()
			}
		}()
	} else {
		c = current.Load()
		if c == nil || c.loginID != q.LoginID {
			return nil, errors.New("请先登录电视所用的服务器")
		}
	}
	if c.root.Scheme != "https" && !net.ParseIP(c.root.Hostname()).IsLoopback() {
		return nil, errors.New("扫码与遥控需要 HTTPS 地址")
	}
	if q.Kind == "approve" && q.Via != "" && q.Via != serverKey(c.root) {
		return nil, errors.New("二维码与当前服务器不一致")
	}
	var data struct {
		Code, Secret, Name, Mode, Action, Value string
		Approved, Active, Closed, Queued        bool
		Expires, Position                       int64
		AccessToken                             string
		User                                    viewUser
	}
	err := c.call(c.ctx, "/LoserTV/"+q.Kind, map[string]any{"Code": q.ID, "Secret": q.Password, "Action": q.Event, "Position": q.Position, "Value": q.Text}, &data)
	switch err {
	case apiStatus(404), apiStatus(405):
		return nil, errors.New("此服务器未开启电视配对，请使用账号登录")
	case apiStatus(410):
		return nil, errors.New("配对已结束，请刷新二维码")
	case apiStatus(403):
		return nil, errors.New("授权失败，请核对账号和配对类型")
	case apiStatus(429):
		return nil, errors.New("操作过于频繁，请稍后重试")
	}
	if err != nil {
		return nil, err
	}
	if q.Kind == "redeem" {
		if data.User.Id == "" || data.AccessToken == "" || !public || q.LoginID != 0 || current.Load() != nil {
			return nil, errors.New("电视登录已取消")
		}
		c.user = data.User.Id
		c.token = data.AccessToken
		c.viewOrder = data.User.orderedViews()
		use(c)
		view := accountView{LoginID: c.loginID}
		if q.Save {
			q.User = data.User.Name
			if v, e := remember(c, q); e == nil {
				view = v
				view.LoginID = c.loginID
				c.saved.Store(true)
			} else {
				view.Notice = "本次登录未保存"
			}
		}
		return view, nil
	}
	return map[string]any{"Code": data.Code, "Secret": data.Secret, "Name": data.Name, "Mode": data.Mode, "Approved": data.Approved, "Active": data.Active, "Action": data.Action, "Value": data.Value, "Position": data.Position, "Server": serverKey(c.root)}, nil
}

type embyTVSession struct {
	Id, Client, DeviceName, DeviceId, UserId string
	SupportsRemoteControl                    bool
	SupportedCommands                        []string
	PlayState                                struct {
		PositionTicks int64
		CanSeek       bool
	}
}

// Only offer clients explicitly exposed by Emby's ControllableByUserId API.
// Recheck the device and owner on each action, including after sign-out.
func (c *client) embyRemote(q command) (any, error) {
	var sessions []embyTVSession
	if err := c.call(c.ctx, "/Sessions?ControllableByUserId="+url.QueryEscape(c.user), nil, &sessions); err != nil {
		return nil, err
	}
	type device struct{ ID, Name string }
	var devices []device
	for _, s := range sessions {
		if s.UserId != c.user || !s.SupportsRemoteControl || s.DeviceId == c.device || s.Id == "" || s.DeviceId == "" {
			continue
		}
		id := digest(s.Id + "\x00" + s.DeviceId)
		devices = append(devices, device{id, s.DeviceName + " · " + s.Client})
		if q.Kind != "send" || q.ID != id {
			continue
		}
		path := "/Sessions/" + url.PathEscape(s.Id)
		var body any
		switch q.Event {
		case "toggle":
			path += "/Playing/PlayPause"
		case "stop":
			path += "/Playing/Stop"
		case "play":
			if q.Text == "" || strings.ContainsAny(q.Text, ",/\\?# ") {
				return nil, errors.New("无效的媒体 ID")
			}
			// The published REST schema requires query parameters. Legacy clients
			// and compatible servers also read the command from the JSON body.
			start := max(0, q.Position)
			path += "/Playing?" + url.Values{
				"ItemIds": {q.Text}, "PlayCommand": {"PlayNow"},
				"StartPositionTicks": {strconv.FormatInt(start, 10)},
			}.Encode()
			body = map[string]any{"ItemIds": q.Text, "PlayCommand": "PlayNow", "StartPositionTicks": start}
		case "seek":
			if !s.PlayState.CanSeek {
				return nil, errors.New("此设备当前无法跳转")
			}
			target := max(0, s.PlayState.PositionTicks+max(-3600000, min(3600000, q.Position))*10000)
			path += "/Playing/Seek?SeekPositionTicks=" + strconv.FormatInt(target, 10)
		default:
			cmd := map[string]string{"left": "MoveLeft", "right": "MoveRight", "up": "MoveUp", "down": "MoveDown", "enter": "Select", "back": "Back", "search": "SendString"}[q.Event]
			if cmd == "" || len(s.SupportedCommands) > 0 && !slices.Contains(s.SupportedCommands, cmd) {
				return nil, errors.New("该客户端未声明支持此按键")
			}
			if cmd == "SendString" {
				// Emby 4.8 drops request arguments when using /Command/{Name}.
				path += "/Command"
				body = map[string]any{"Name": cmd, "Arguments": map[string]string{"String": q.Text}}
			} else {
				path += "/Command/" + cmd
			}
		}
		return true, c.request(c.ctx, path, body, nil, "POST")
	}
	if q.Kind == "send" {
		return nil, errors.New("连接已结束，目标设备不再可用")
	}
	return map[string]any{"Items": devices}, nil
}
