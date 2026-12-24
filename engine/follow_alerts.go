package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

type followAlert struct {
	Text, Token string
}

func (f followFile) markNotified(id string) {
	for k, t := range f.Shows {
		if id != "" && id != k {
			continue
		}
		for i := range t.Episodes {
			if t.Episodes[i].New {
				t.Episodes[i].Notified = true
			}
		}
	}
}

func (f followFile) enabled() bool {
	if !f.System || f.Quiet {
		return false
	}
	for _, s := range f.Shows {
		if !s.Muted {
			return true
		}
	}
	return false
}

// One notification per batch. The OS accepting it is independent of marking
// the inbox read. Replaced episode IDs keep their season/number receipt.
func (f followFile) alert() followAlert {
	if !f.enabled() {
		return followAlert{}
	}
	var keys []string
	names := map[string]string{}
	for id, t := range f.Shows {
		if t.Read || t.Muted {
			continue
		}
		for _, e := range t.Episodes {
			if e.New && !e.Notified && !e.Played && !e.Hidden {
				keys = append(keys, fmt.Sprintf("%q/%d/%d", id, e.Season, e.Number))
				names[id] = t.Show.Name
			}
		}
	}
	if len(keys) == 0 {
		return followAlert{}
	}
	slices.Sort(keys)
	label := fmt.Sprintf("%d 部追剧", len(names))
	if len(names) == 1 {
		for _, name := range names {
			r := []rune(strings.Join(strings.Fields(name), " "))
			if len(r) > 42 {
				r = append(r[:41], '…')
			}
			if len(r) > 0 {
				label = "《" + string(r) + "》"
			}
		}
	}
	return followAlert{fmt.Sprintf("%s更新了 %d 集", label, len(keys)), digest(strings.Join(keys, "\n"))}
}

func savedFollowAccount(id string) (accountRecord, bool) {
	vaultMu.Lock()
	defer vaultMu.Unlock()
	v, err := loadVault()
	i := v.index(id)
	if id == "" || err != nil || v.Active != id || i < 0 {
		return accountRecord{}, false
	}
	return v.Accounts[i], true
}

// Android may wake an otherwise cold process. Never change the foreground
// session, store credentials in a job or scan other saved servers.
func checkFollowing(q command) (any, error) {
	none := followAlert{}
	a, ok := savedFollowAccount(q.Profile)
	if !ok {
		return none, nil
	}
	currentMatches := func() bool {
		live := current.Load()
		return live == nil || live.saved.Load() && profileKey(live.root.String(), live.user) == a.ID
	}
	if !currentMatches() {
		return none, nil
	}
	u, err := serverURL(a.Server)
	if err != nil {
		return nil, err
	}
	stub := &client{root: u, user: a.UID}
	followMu.Lock()
	f, err := readFollowing(stub)
	followMu.Unlock()
	if err != nil || !f.enabled() {
		return none, err
	}
	if q.Text != "" {
		return stub.follow(command{Kind: "ack", Text: q.Text})
	}
	if time.Since(time.UnixMilli(f.Checked)) < alertInterval {
		return f.alert(), nil
	}
	c, err := newClient(a.Server)
	if err != nil {
		return nil, err
	}
	c.device, c.user, c.token = a.Device, a.UID, a.Token
	defer c.network.active.Load().close()
	defer c.http.CloseIdleConnections()
	defer c.cancel()
	ctx, stop := context.WithTimeout(c.ctx, 50*time.Second)
	defer stop()
	cancel := context.AfterFunc(ctx, c.cancel)
	defer cancel()
	if _, err := c.follow(command{Kind: "scheduled"}); err != nil {
		return none, err
	}
	if now, ok := savedFollowAccount(a.ID); !ok || now.Token != a.Token || !currentMatches() {
		return none, nil
	}
	followMu.Lock()
	defer followMu.Unlock()
	f, err = readFollowing(c)
	return f.alert(), err
}
