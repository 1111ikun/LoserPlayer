package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestRemoteBypassesMediaTransport(t *testing.T) {
	var calls, proxied atomic.Int32
	var offline atomic.Bool
	delivered := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prefix/embywebsocket":
			if r.URL.Query().Get("deviceId") != "tv" || r.URL.Query().Get("api_key") != "test" {
				t.Error("missing socket binding")
				w.WriteHeader(401)
				return
			}
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.CloseNow()
			select {
			case <-delivered:
			case <-time.After(5 * time.Second):
				return
			}
			if e := conn.Write(r.Context(), websocket.MessageText, []byte(`{"MessageType":"GeneralCommand","Data":{"Name":"Select","ControllingUserId":"same"}}`)); e != nil {
				t.Error(e)
			}
			_, _, _ = conn.Read(r.Context())
		case "/prefix/emby/Sessions/Capabilities/Full":
			if r.Method != "POST" || r.Header.Get("X-Emby-Token") != "test" {
				t.Error("missing capabilities")
			}
			w.WriteHeader(204)
		case "/prefix/emby/Sessions":
			if r.URL.Query().Get("ControllableByUserId") != "same" {
				t.Error("wrong user")
			}
			if offline.Load() {
				fmt.Fprint(w, "[]")
				return
			}
			fmt.Fprint(w, `[{"Id":"s","UserId":"same","DeviceId":"tv","SupportedCommands":["Select"],"SupportsRemoteControl":true}]`)
		case "/prefix/emby/Sessions/s/Command/Select":
			calls.Add(1)
			delivered <- struct{}{}
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	clientFor := func(id string) *client {
		c, e := newClient(srv.URL + "/prefix")
		if e != nil {
			t.Fatal(e)
		}
		c.device = id
		c.user = "same"
		c.token = "test"
		c.loginID = 1
		c.http.Transport = edgeRoundTrip(func(*http.Request) (*http.Response, error) { proxied.Add(1); return nil, errors.New("test proxy") })
		return c
	}
	tv := clientFor("tv")
	defer tv.cancel()
	phone := clientFor("phone")
	defer phone.cancel()
	grant, e := tv.receiverCommand(command{Kind: "listen", LoginID: 1})
	if e != nil {
		t.Fatal(e)
	}
	id := grant.(map[string]any)["ID"].(string)
	for _, kind := range []string{"list", "connect", "send"} {
		if _, e := phone.embyRemote(command{Kind: kind, ID: digest("s\x00tv"), Event: "enter"}); e != nil {
			t.Fatal(e)
		}
	}
	ev, err := tv.receiverCommand(command{Kind: "receive", ID: id, LoginID: 1})
	if err != nil || ev.(tvEvent).Action != "enter" {
		t.Fatal(ev, err)
	}
	offline.Store(true)
	if _, e := phone.embyRemote(command{Kind: "connect", ID: digest("s\x00tv")}); e == nil {
		t.Error("stale target accepted")
	}
	if calls.Load() != 1 || proxied.Load() != 0 {
		t.Fatal("remote command repeated or routed via proxy")
	}
	if _, err := tvCommand(command{Kind: "approve", Text: "remote"}); err == nil {
		t.Error("remote must not use MG login approval")
	}
	if _, e := tv.receiverCommand(command{Kind: "leave", LoginID: 1, ID: id}); e != nil {
		t.Fatal(e)
	}
}
