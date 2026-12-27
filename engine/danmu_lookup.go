package main

import (
	"context"
	"errors"
	"net/url"
)

// A lookup belongs to one provider and one playback request. IDs returned by
// different installations may coincide, and can change after a fresh search.
type dmLookup struct {
	client    *client
	provider  dmProvider
	target    item
	view      *danmuView
	downloads map[string]bool
	details   map[string]bool
	lastErr   error
	probe     bool
}

const maxDanmuDownloads = 3
const maxDanmuDetails = 2

func newDMLookup(c *client, s dmProvider, it item, v *danmuView) *dmLookup {
	return &dmLookup{client: c, provider: s, target: it, view: v, downloads: make(map[string]bool), details: make(map[string]bool)}
}

func (l *dmLookup) done() bool {
	return len(l.view.Lines) > 0 || len(l.downloads) >= maxDanmuDownloads || l.probe && len(l.downloads) > 0
}

func (l *dmLookup) choices(list []danmuChoice) {
	if len(l.view.Choices) == 0 {
		l.view.Choices = list
	}
}

func (l *dmLookup) try(ctx context.Context, h dmHit, name string, strict bool) error {
	id := h.EpisodeID.String()
	if l.done() || !validDanmuID(id) || l.downloads[id] || !h.fits(l.target, name, strict) {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	l.downloads[id] = true
	lines, err := l.client.dmReadComments(ctx, l.provider, id, l.target.RunTimeTicks, l.probe)
	if dmStop(err) {
		return err
	}
	if err != nil {
		l.lastErr = err
	}
	if len(lines) > 0 {
		l.view.Lines = lines
		l.view.Choices = nil
	}
	return ctx.Err()
}

func (l *dmLookup) match(ctx context.Context, file, name string) error {
	hits, exact, err := l.client.dmFileMatch(ctx, l.provider, file)
	if err != nil {
		return err
	}
	if exact {
		return l.try(ctx, hits[0], name, false)
	}
	l.choices(dmChoices(hits))
	return nil
}

// When the library has no premiere year, a title alone cannot resolve
// multiple editions. Keep those choices available for the user.
func (l *dmLookup) ambiguous(works []dmWork, name string) bool {
	if l.target.ProductionYear > 0 || len(works) < 2 {
		return false
	}
	found := false
	for _, w := range works {
		if !w.canContain(l.target, name) {
			continue
		}
		if found {
			return true
		}
		found = true
	}
	return false
}

func (l *dmLookup) searchEpisodes(ctx context.Context, name string, manual, typed bool) error {
	args := dmEpisodeArgs(l.provider, l.target, name, typed)
	works, err := l.client.dmSearch(ctx, l.provider, "episodes", args)
	if err != nil {
		return err
	}
	auto := !manual && !l.ambiguous(works, name)
	var hits []dmHit
	for _, work := range works {
		group := work.hits()
		hits = append(hits, group...)
		if auto {
			for _, h := range group {
				h.byTMDB = args.Has("tmdbId")
				if err := l.try(ctx, h, name, true); err != nil {
					return err
				}
				if l.done() {
					if len(l.view.Lines) == 0 {
						l.choices(dmChoices(hits))
					}
					return nil
				}
			}
		}
	}
	l.choices(dmChoices(hits))
	return nil
}

func (l *dmLookup) searchWorks(ctx context.Context, name string, manual bool) error {
	works, err := l.client.dmSearch(ctx, l.provider, "anime", url.Values{"keyword": {name}})
	if err != nil {
		return err
	}
	l.choices(dmWorkChoices(works))
	if manual || l.ambiguous(works, name) {
		return nil
	}
	for _, w := range works {
		id := w.AnimeID.String()
		if len(l.details) >= maxDanmuDetails || l.done() {
			break
		}
		if !validDanmuID(id) || l.details[id] || !w.canContain(l.target, name) {
			continue
		}
		l.details[id] = true
		hits, err := l.client.dmDetails(ctx, l.provider, w)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if dmStop(err) {
			return err
		}
		if err != nil {
			l.lastErr = err
			continue
		}
		for _, h := range hits {
			if err := l.try(ctx, h, name, true); err != nil || l.done() {
				return err
			}
		}
	}
	return nil
}

func (l *dmLookup) resolve(ctx context.Context, q command) error {
	it := l.target
	name := it.Name
	if it.Type == "Episode" {
		name = it.SeriesName
	}
	manual, typed := q.Kind == "search", q.Text != ""
	original := shortDanmu(commentTitle(it.OriginalTitle), 120)
	if name == "" {
		name = original
	}
	if typed {
		name = commentTitle(q.Text)
	}
	name = shortDanmu(name, 120)
	if name == "" {
		return errors.New("缺少片名，无法搜索弹幕")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Stop on a terminal service error, cancellation, a successful download
	// or a user-visible result for an explicit search.
	stop := func(err error) bool {
		if err != nil {
			l.lastErr = err
		}
		return dmStop(err) || ctx.Err() != nil || l.done() || manual && len(l.view.Choices) > 0
	}

	// Try a short name first. On an expired ID, request a fresh episode
	// listing before trying the same provider's filename matcher again.
	files := dmFilenames(it, name)
	if !manual && len(files) > 0 {
		err := l.match(ctx, files[0], name)
		if stop(err) {
			return l.result(ctx)
		}
		if len(l.view.Choices) > 1 && it.ProductionYear == 0 {
			return nil
		}
		if err != nil {
			files = nil
		}
	}
	if stop(l.searchEpisodes(ctx, name, manual, typed)) {
		return l.result(ctx)
	}
	if !manual && len(files) > 1 && stop(l.match(ctx, files[1], name)) {
		return l.result(ctx)
	}
	if stop(l.searchWorks(ctx, name, manual)) {
		return l.result(ctx)
	}
	if !typed && original != "" && titleKey(original) != titleKey(name) {
		if !stop(l.searchEpisodes(ctx, original, manual, false)) && len(l.view.Choices) == 0 {
			stop(l.searchWorks(ctx, original, manual))
		}
	}
	return l.result(ctx)
}

func (l *dmLookup) result(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if dmStop(l.lastErr) {
		return l.lastErr
	}
	if len(l.view.Lines) > 0 || len(l.view.Choices) > 0 {
		return nil
	}
	return l.lastErr
}
