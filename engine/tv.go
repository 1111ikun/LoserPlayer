package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Remote control has its own transport and never inherits the media route
// or HTTP_PROXY. It still uses normal certificate validation and auth headers.
var remoteHTTP = &http.Client{
	Transport: &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout: 6 * time.Second, IdleConnTimeout: 75 * time.Second, MaxIdleConnsPerHost: 4,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (c *client) remoteCall(ctx context.Context, path string, body, out any, method string) error {
	return c.requestUsing(ctx, remoteHTTP, path, body, out, method)
}

// QR authorization exchanges only the TV's single-use challenge. Emby tokens
// never leave the native account store, including in error responses.
func tvCommand(q command) (any, error) {
	var c *client
	public := false
	switch q.Kind {
	case "login", "redeem", "check", "cancel":
		public = q.Server != ""
	case "approve":
		if q.Text != "login" {
			return nil, errors.New("遥控请使用 Emby 设备列表或局域网直连")
		}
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
		return nil, errors.New("扫码登录需要 HTTPS 地址")
	}
	if q.Kind == "approve" && q.Via != "" && q.Via != serverKey(c.root) {
		return nil, errors.New("二维码与当前服务器不一致")
	}
	var data struct {
		Code, Secret, Name, AccessToken string
		Approved                        bool
		User                            viewUser
	}
	err := c.remoteCall(c.ctx, "/LoserTV/"+q.Kind, map[string]string{"Code": q.ID, "Secret": q.Password, "Value": q.Text}, &data, "POST")
	switch err {
	case apiStatus(404), apiStatus(405):
		return nil, errors.New("此服务器不支持 MG 扫码登录，请用账号登录电视")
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
		c.userName = data.User.Name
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
	return map[string]any{"Code": data.Code, "Secret": data.Secret, "Name": data.Name, "Approved": data.Approved, "Server": serverKey(c.root)}, nil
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
	ctx, cancel := context.WithTimeout(c.ctx, 6*time.Second)
	defer cancel()
	if err := c.remoteCall(ctx, "/Sessions?ControllableByUserId="+url.QueryEscape(c.user), nil, &sessions, "GET"); err != nil {
		if err == apiStatus(404) {
			return nil, errors.New("服务器未提供 Emby 设备列表，请改用局域网直连")
		}
		return nil, err
	}
	type device struct{ ID, Name string }
	var devices []device
	for _, s := range sessions {
		if s.UserId != c.user || !s.SupportsRemoteControl || s.DeviceId == c.device || s.Id == "" || s.Id == "." || s.Id == ".." || s.DeviceId == "" {
			continue
		}
		id := digest(s.Id + "\x00" + s.DeviceId)
		devices = append(devices, device{id, s.DeviceName + " · " + s.Client})
		if q.Kind == "connect" && q.ID == id {
			return devices[len(devices)-1], nil
		}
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
		err := c.remoteCall(ctx, path, body, nil, "POST")
		// Only retry a missing route, never replay a timed out action.
		if (err == apiStatus(404) || err == apiStatus(405)) && strings.Contains(path, "/Command/") {
			base, cmd, _ := strings.Cut(path, "/Command/")
			err = c.remoteCall(ctx, base+"/Command", map[string]any{"Name": cmd}, nil, "POST")
		}
		if err == apiStatus(404) {
			return nil, errors.New("该设备离线或不支持这个指令，请重新查找设备")
		}
		return err == nil, err
	}
	if q.Kind == "send" || q.Kind == "connect" {
		return nil, errors.New("连接已结束，目标设备不再可用")
	}
	return map[string]any{"Items": devices}, nil
}
