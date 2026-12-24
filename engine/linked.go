package main

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Only opaque, login-local names cross the bridge. A URL, server-supplied
// item ID or account label must never select another origin by itself.
type linkedLibrary struct {
	sync.Mutex
	peers   map[string]*client
	jobs    map[int64]*exploreJob
	mirrors map[string]bool
}

func (c *client) peerFor(ctx context.Context, a accountRecord) (*client, error) {
	if a.ID == "" {
		return c, nil
	}
	c.links.Lock()
	defer c.links.Unlock()
	if c.ctx.Err() != nil || ctx.Err() != nil {
		return nil, context.Canceled
	}
	if n := c.links.peers[a.ID]; n != nil {
		if n.token == a.Token && n.device == a.Device {
			return n, nil
		}
		n.cancel()
	}
	n, err := newClient(a.Server)
	if err != nil {
		return nil, err
	}
	n.loginID, n.user, n.device, n.token = c.loginID, a.UID, a.Device, a.Token
	n.parent = c
	n.scope = c.peerScope(a.ID)
	n.setupImages()
	if c.links.peers == nil {
		c.links.peers = map[string]*client{}
	}
	c.links.peers[a.ID] = n
	detach := context.AfterFunc(c.ctx, n.cancel)
	context.AfterFunc(n.ctx, func() {
		detach()
		n.http.CloseIdleConnections()
		n.network.active.Load().close()
	})
	return n, nil
}
func (c *client) peerScope(id string) string {
	return "lp~" + digest(id + ":" + strconv.FormatInt(c.loginID, 10))[:22] + "~"
}
func (c *client) scopedID(id string) string {
	if id == "" {
		return ""
	}
	return c.scope + id
}

var errScope = errors.New("该来源已失效，请重新搜索或选择版本")

func (c *client) route(q *command) (*client, error) {
	var p *client
	for _, v := range []*string{&q.ID, &q.Series, &q.NextID} {
		if *v == "" {
			continue
		}
		own := c
		if strings.HasPrefix(*v, "lp~") {
			own = nil
			c.links.Lock()
			for _, peer := range c.links.peers {
				if strings.HasPrefix(*v, peer.scope) && peer.ctx.Err() == nil {
					*v = strings.TrimPrefix(*v, peer.scope)
					own = peer
					break
				}
			}
			c.links.Unlock()
			if own == nil || *v == "" {
				return nil, errScope
			}
		}
		if p != nil && p != own {
			return nil, errScope
		}
		p = own
	}
	if p == nil {
		p = c
	}
	return p, nil
}
func (c *client) present(i item) item {
	if c.scope == "" {
		return i
	}
	for _, v := range []*string{&i.Id, &i.SeriesId, &i.SeasonId, &i.PrimaryImageItemId, &i.ParentBackdropItemId, &i.ParentLogoItemId, &i.ParentThumbItemId} {
		*v = c.scopedID(*v)
	}
	i.MediaSources = slices.Clone(i.MediaSources)
	for j := range i.MediaSources {
		i.MediaSources[j].ItemId = c.scopedID(i.MediaSources[j].ItemId)
	}
	i.People = slices.Clone(i.People)
	for j := range i.People {
		i.People[j].Id = c.scopedID(i.People[j].Id)
	}
	return i
}
func (c *client) presentResult(raw any, err error) (any, error) {
	if err != nil || c.scope == "" {
		return raw, err
	}
	switch v := raw.(type) {
	case item:
		return c.present(v), nil
	case *itemPage:
		p := *v
		p.Items = slices.Clone(v.Items)
		for j := range p.Items {
			p.Items[j] = c.present(p.Items[j])
		}
		return &p, nil
	case []episodeRef:
		rows := slices.Clone(v)
		for j := range rows {
			r := &rows[j]
			r.Id = c.scopedID(r.Id)
			r.SeriesId = c.scopedID(r.SeriesId)
			r.SeasonId = c.scopedID(r.SeasonId)
		}
		return rows, nil
	case source:
		v.ItemId = c.scopedID(v.ItemId)
		return v, nil
	}
	return raw, nil
}
func (c *client) allowMirror(id, home string, grant bool) bool {
	if c.parent == nil || id == "" || home == "" {
		return false
	}
	c.links.Lock()
	defer c.links.Unlock()
	k := digest(id + "\x00" + home)
	if grant {
		if c.links.mirrors == nil || len(c.links.mirrors) > 1000 {
			c.links.mirrors = make(map[string]bool)
		}
		c.links.mirrors[k] = true
	}
	return c.links.mirrors[k]
}
func (c *client) invalidatePeer(key string) {
	c.links.Lock()
	defer c.links.Unlock()
	// A queued search must not re-create a peer from a forgotten account.
	for id, j := range c.links.jobs {
		j.cancel()
		delete(c.links.jobs, id)
	}
	for id, p := range c.links.peers {
		if id == key || key == "" {
			p.cancel()
			delete(c.links.peers, id)
		}
	}
}
