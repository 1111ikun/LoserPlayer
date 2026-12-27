package main

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Only the two pinned peers can negotiate these extensions. Tool state belongs
// to one connection, never to the saved device record or the discovery QR.
type lanTools struct {
	sync.Mutex
	state    toolState
	changed  chan struct{}
	owner    int64
	expires  time.Time
	response chan lanLogin
}

// This is the complete, credential-free state available to the UI.
type toolState struct {
	Revision                    int64
	Supported                   bool
	Editor                      tvEvent
	Offer, Server, Name, Result string
}

// A proposal contains only server and display name. Only the reply to a
// single local approval can contain a session. Never return this over JNI.
type lanLogin struct {
	Server, Name, UID, Token string
}

func (t *lanTools) notify() {
	t.state.Revision++
	if t.changed != nil {
		close(t.changed)
	}
	t.changed = make(chan struct{})
}
func (t *lanTools) enable() {
	t.Lock()
	defer t.Unlock()
	if !t.state.Supported {
		t.state.Supported = true
		t.notify()
	}
}
func (t *lanTools) finish(result string) {
	t.state.Offer, t.state.Server, t.state.Name, t.state.Result = "", "", "", result
	t.response = nil
	t.owner = 0
	t.notify()
}
func (t *lanTools) expire() {
	if t.state.Offer != "" && t.response == nil && time.Now().After(t.expires) {
		t.finish("expired")
	}
}
func (t *lanTools) confirming() bool {
	t.Lock()
	defer t.Unlock()
	t.expire()
	return t.state.Offer != ""
}
func (s *lanSession) watchTools(rev int64) (any, error) {
	t := &s.tools
	t.Lock()
	defer t.Unlock()
	t.expire()
	if rev == t.state.Revision {
		if t.changed == nil {
			t.changed = make(chan struct{})
		}
		ch := t.changed
		wait := 15 * time.Second
		if t.state.Offer != "" && t.response == nil {
			wait = min(wait, time.Until(t.expires))
		}
		t.Unlock()
		select {
		case <-s.ctx.Done():
		case <-ch:
		case <-time.After(wait):
		}
		t.Lock()
		t.expire()
	}
	if s.ctx.Err() != nil {
		return nil, errLAN
	}
	return t.state, nil
}

var errOffer = errors.New("登录请求已失效，请在手机上重新发起")
var errEditor = errors.New("电视输入框已关闭，请重新选择")

func editorType(action string) bool {
	return action == "edit" || action == "edit-secret" || action == "edit-number"
}
func validInput(text string) bool {
	return utf8.RuneCountInString(text) <= 4096 && !strings.ContainsAny(text, "\r\n\x00")
}
func (s *lanSession) toolCommand(q command) (any, error) {
	select {
	case <-s.active:
	default:
		return nil, errLAN
	}
	if q.Kind == "tools" {
		return s.watchTools(q.Position)
	}
	t := &s.tools
	t.Lock()
	defer t.Unlock()
	t.expire()
	st := &t.state
	if !st.Supported || len(s.peer.Cert) == 0 {
		return nil, errLAN
	}
	switch q.Kind {
	case "input-open":
		if !s.tv || q.Position <= 0 || !editorType(q.Event) || st.Offer != "" {
			return nil, errEditor
		}
		st.Editor = tvEvent{q.Event, shortTitle(q.Text), q.Position}
		if s.send(st.Editor) {
			return true, nil
		}
	case "input-close":
		if !s.tv || st.Editor.Position != q.Position {
			return nil, errEditor
		}
		st.Editor = tvEvent{}
		if s.send(tvEvent{Action: "edit-end", Position: q.Position}) {
			return true, nil
		}
	case "input-send", "input-cancel":
		if s.tv || q.Position <= 0 || st.Editor.Position != q.Position || st.Offer != "" {
			return nil, errEditor
		}
		if !validInput(q.Text) {
			return nil, errors.New("请输入不超过 4096 字的单行内容")
		}
		action := "input"
		if q.Kind == "input-cancel" {
			action = "input-cancel"
			q.Text = ""
		}
		if s.send(tvEvent{action, q.Text, q.Position}) {
			return true, nil
		}
	case "login-info", "login-offer":
		c := s.account()
		if s.tv || c == nil || c.loginID != q.LoginID || c.token == "" || c.user == "" || c.shared {
			return nil, errors.New("请先在手机登录要使用的账号")
		}
		name := shortTitle(c.userName)
		if name == "" {
			name = shortTitle(c.user)
		}
		server := c.root.String()
		if !validProposal(server, name) {
			return nil, errors.New("请用手机键盘填写电视登录信息")
		}
		if q.Kind == "login-info" {
			return map[string]string{"Server": server, "Name": name}, nil
		}
		if st.Offer != "" || st.Editor.Position != 0 {
			return nil, errors.New("请先完成电视上的操作")
		}
		st.Offer, st.Result = rand.Text(), ""
		t.owner = q.LoginID
		t.expires = time.Now().Add(90 * time.Second)
		t.notify()
		if s.writeFrame(lanMessage{tvEvent: tvEvent{Action: "offer", Value: st.Offer}, Login: &lanLogin{Server: server, Name: name}}) {
			return true, nil
		}
	case "login-decline", "login-accept":
		if !s.tv || st.Offer == "" || q.Text != st.Offer || t.response != nil {
			return nil, errOffer
		}
		if q.Kind == "login-decline" {
			t.finish("")
			return s.send(tvEvent{Action: "denied", Value: q.Text}), nil
		}
		if s.account() != nil || q.LoginID != 0 {
			return nil, errOffer
		}
		reply := make(chan lanLogin, 1)
		t.response = reply
		server, name := st.Server, st.Name
		if !s.send(tvEvent{Action: "approved", Value: q.Text}) {
			return nil, errLAN
		}
		t.Unlock()
		view, err := s.redeemLAN(reply, server, name, q.Save)
		t.Lock()
		result := "success"
		if err != nil {
			result = "failed"
		}
		t.finish("")
		s.send(tvEvent{Action: result, Value: q.Text})
		return view, err
	}
	return nil, errLAN
}

func validProposal(server, name string) bool {
	u, err := serverURL(server)
	return err == nil && u.String() == server && len(server) <= 1024 && name != "" && shortTitle(name) == name &&
		strings.IndexFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) < 0
}

func (s *lanSession) handleTool(m lanMessage) bool {
	t := &s.tools
	t.Lock()
	defer t.Unlock()
	if !t.state.Supported || len(s.peer.Cert) == 0 {
		return false
	}
	t.expire()
	st := &t.state
	if s.tv {
		switch m.Action {
		case "input", "input-cancel":
			if st.Offer == "" && m.Position > 0 && m.Position == st.Editor.Position && validInput(m.Value) {
				select {
				case s.events <- timedTVEvent{m.tvEvent, time.Now()}:
				default:
				}
			}
		case "offer":
			if m.Value == "" || len(m.Value) > 64 || m.Login == nil || !validProposal(m.Login.Server, m.Login.Name) {
				return false
			}
			if s.account() != nil || st.Editor.Position != 0 || st.Offer != "" {
				return s.send(tvEvent{Action: "busy", Value: m.Value})
			}
			st.Offer, st.Server, st.Name = m.Value, m.Login.Server, m.Login.Name
			t.expires = time.Now().Add(90 * time.Second)
			t.notify()
		case "session":
			if t.response != nil && st.Offer == m.Value && m.Login != nil {
				select {
				case t.response <- *m.Login:
				default:
				}
			}
		default:
			return false
		}
		return true
	}
	switch m.Action {
	case "edit", "edit-number", "edit-secret":
		if m.Position <= 0 {
			return false
		}
		st.Editor = tvEvent{m.Action, shortTitle(m.Value), m.Position}
		t.notify()
	case "edit-end":
		if st.Editor.Position == m.Position {
			st.Editor = tvEvent{}
			t.notify()
		}
	case "approved":
		data := &lanLogin{}
		if c := s.account(); c != nil && t.owner != 0 && t.owner == c.loginID && st.Offer == m.Value {
			t.owner = 0 // approval can release the session only once
			data.UID, data.Token = c.user, c.token
		}
		return s.writeFrame(lanMessage{tvEvent: tvEvent{Action: "session", Value: m.Value}, Login: data})
	case "denied", "busy", "success", "failed":
		if m.Value != "" && m.Value == st.Offer {
			t.finish(m.Action)
		}
	default:
		return false
	}
	return true
}

func (s *lanSession) redeemLAN(reply <-chan lanLogin, server, name string, save bool) (any, error) {
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	var data lanLogin
	select {
	case data = <-reply:
	case <-ctx.Done():
		return nil, errOffer
	}
	if data.UID == "" || len(data.UID) > 256 || data.Token == "" || len(data.Token) > 32768 || strings.ContainsAny(data.UID+data.Token, "\r\n\x00") {
		return nil, errOffer
	}
	c, err := newClient(server)
	if err != nil {
		return nil, err
	}
	c.user, c.userName, c.token, c.device, c.shared = data.UID, name, data.Token, deviceID(), true
	installed := false
	defer func() {
		if !installed {
			c.cancel()
			c.network.active.Load().close()
		}
	}()
	if c.resumeIdentity(ctx) != nil {
		return nil, errors.New("电视无法验证登录，请检查服务器连接，或使用手机键盘填写账号密码")
	}
	prepareLogin(c)
	if ctx.Err() != nil || !current.CompareAndSwap(nil, c) {
		return nil, errOffer
	}
	installed = true
	view := accountView{LoginID: c.loginID}
	if save {
		if v, e := remember(c, command{User: name}); e == nil {
			view = v
			view.LoginID = c.loginID
			c.saved.Store(true)
		} else {
			view.Notice = "本次登录未保存"
		}
	}
	return view, nil
}
