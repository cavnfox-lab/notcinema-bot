// Package announce posts newly added movies, and each season of a show once,
// to the announcements channel. It asks Silo what was added recently every
// five minutes and remembers what it has seen.
package announce

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
)

const (
	storeDoc    = "announced"
	checkEvery  = 5 * time.Minute
	recentDays  = 2
	recentLimit = 50 // a page of the catalog browse (Silo allows 200)
	maxPosts    = 10 // per check, so a bulk import cannot flood the channel
	keepFor     = 30 * 24 * time.Hour
	maxTitle    = 100
	posterWait  = 10 * time.Second
	maxPoster   = 5 << 20
	colorNew    = 0x57F287
	siteItemURL = "https://notcinema.com/item/"
)

var mdEscaper = strings.NewReplacer(
	`\`, `\\`, `*`, `\*`, `_`, `\_`, `~`, `\~`, "`", "\\`", `|`, `\|`,
	`>`, `\>`, `<`, `\<`, `[`, `\[`, `]`, `\]`, `(`, `\(`, `)`, `\)`,
	`#`, `\#`, `@`, "@​",
)

// doc is the saved state: each key and when it was last listed. Keys are a
// movie's id, a show's id (the show is known) and "<show id>#<season>" (that
// season was announced or learned). An empty, non-nil Seen means "first run
// done".
type doc struct {
	Seen map[string]time.Time `json:"seen"`
	// Version 2 added the season keys. A store from before learns the seasons
	// it lists silently once, so the upgrade does not announce every show
	// that is airing.
	Version int `json:"version,omitempty"`
}

const docVersion = 2

// post is one announcement to make: a movie or a show's new-title post, or
// a later season of a show (Season > 0).
type post struct {
	it     core.NewItem
	season int
}

// Feature is the announcer.
type Feature struct {
	d  core.Deps
	mu sync.Mutex // one check at a time
}

// New builds the announce feature.
func New(d core.Deps) *Feature {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &Feature{d: d}
}

func (f *Feature) Name() string { return "announce" }

// Commands: none; the feature runs on its timer.
func (f *Feature) Commands() []core.Command { return nil }

// Run checks now and then every five minutes until ctx ends.
func (f *Feature) Run(ctx context.Context) error {
	if f.d.Cfg.AnnounceChannel == "" {
		<-ctx.Done()
		return nil
	}
	f.Check(ctx)
	tick := time.NewTicker(checkEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
			f.Check(ctx)
		}
	}
}

func (f *Feature) problem(ctx context.Context, err error) {
	f.d.Log.Warn("announce: silo", "err", err)
	if f.d.Staff != nil && ctx.Err() == nil {
		f.d.Staff.Problem(ctx, "Silo", err)
	}
}

func seasonKey(show core.ContentID, n int) string { return fmt.Sprintf("%s#%d", show, n) }

// Check reads what Silo added lately and posts what has not been seen. A
// show posts once per season, when that season first shows up: the
// new-title post when season 1 arrives for a show the bot does not know,
// else "Season N" for the newest new season. Several seasons of one show in
// one check make one post. Specials are never items.
func (f *Feature) Check(ctx context.Context) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.d.Now()

	items, err := f.d.Silo.RecentlyAdded(ctx, f.d.Bot, recentDays, recentLimit)
	if err != nil {
		if ctx.Err() == nil {
			f.problem(ctx, err)
		}
		return
	}

	var st doc
	if err := f.d.Store.Load(storeDoc, &st); err != nil {
		f.d.Log.Warn("announce: load store", "err", err)
		return // posting without memory could repeat everything
	}
	first := st.Seen == nil
	if first && len(items) == 0 {
		return // nothing to learn yet; the first real answer is the silent one
	}
	if !first && len(items) == 0 && len(st.Seen) > 0 {
		return // an empty answer over a known library is a hiccup
	}
	if first {
		st.Seen = map[string]time.Time{}
	}
	upgrade := !first && st.Version < docVersion
	st.Version = docVersion

	sort.SliceStable(items, func(i, j int) bool { return items[i].AddedAt.After(items[j].AddedAt) })
	type show struct {
		known       bool
		item        core.NewItem // its newest new season
		hasSeason1  bool
		latest      time.Time
		freshSeason bool
	}
	shows := map[core.ContentID]*show{}
	var order []core.ContentID
	var fresh []post
	for _, it := range items {
		if it.ContentID == "" {
			continue
		}
		if it.Kind != core.KindShow {
			k := string(it.ContentID)
			_, known := st.Seen[k]
			st.Seen[k] = now // still listed: keep it from aging out
			if !known {
				fresh = append(fresh, post{it: it})
			}
			continue
		}
		if it.Season < 1 {
			continue
		}
		sh := shows[it.ContentID]
		if sh == nil {
			_, known := st.Seen[string(it.ContentID)]
			sh = &show{known: known}
			shows[it.ContentID] = sh
			order = append(order, it.ContentID)
		}
		k := seasonKey(it.ContentID, it.Season)
		_, known := st.Seen[k]
		st.Seen[k] = now
		if known {
			continue
		}
		if !sh.freshSeason || it.Season > sh.item.Season {
			sh.item = it
		}
		if !sh.freshSeason || it.AddedAt.After(sh.latest) {
			sh.latest = it.AddedAt
		}
		sh.freshSeason = true
		sh.hasSeason1 = sh.hasSeason1 || it.Season == 1
	}
	for _, id := range order {
		sh := shows[id]
		st.Seen[string(id)] = now
		switch {
		case !sh.freshSeason || upgrade:
			// nothing new, or learned silently once after an upgrade
		case !sh.known && sh.hasSeason1:
			it := sh.item
			it.AddedAt = sh.latest
			fresh = append(fresh, post{it: it})
		case sh.item.Season > 1:
			it := sh.item
			it.AddedAt = sh.latest
			fresh = append(fresh, post{it: it, season: it.Season})
		}
		// Season 1 again for a show the bot knows: nothing to say.
	}
	sort.SliceStable(fresh, func(i, j int) bool { return fresh[i].it.AddedAt.After(fresh[j].it.AddedAt) })
	for k, t := range st.Seen {
		if now.Sub(t) > keepFor {
			delete(st.Seen, k)
		}
	}

	// Save first: a crash before the posts loses them rather than repeating.
	if err := f.d.Store.Save(storeDoc, st); err != nil {
		f.d.Log.Warn("announce: save store", "err", err)
		return
	}
	if first {
		return
	}
	posted := 0
	for _, p := range fresh {
		if posted >= maxPosts || ctx.Err() != nil {
			break
		}
		m, ok := f.message(ctx, p)
		if !ok {
			continue
		}
		posted++
		_, err := f.d.DC.Send(ctx, f.d.Cfg.AnnounceChannel, m)
		if err != nil && len(m.Files) > 0 && ctx.Err() == nil {
			// The poster may be what Discord refused: once more without it.
			f.d.Log.Debug("announce: post with poster failed", "err", err)
			m.Files = nil
			m.Embeds[0].Image = ""
			_, err = f.d.DC.Send(ctx, f.d.Cfg.AnnounceChannel, m)
		}
		if err != nil {
			f.d.Log.Warn("announce: post", "err", err)
			if f.d.Staff != nil && ctx.Err() == nil {
				f.d.Staff.Problem(ctx, "Discord", err)
			}
		}
	}
}

// message is the new-title post (title and year), or for a later season of
// a show "**{Show}** — Season {N} is on NotCinema"; both carry the poster
// and a Watch button to the title.
func (f *Feature) message(ctx context.Context, p post) (core.Message, bool) {
	it := p.it
	name := core.Clean(strings.Join(strings.Fields(it.Name), " "))
	if name == "" {
		return core.Message{}, false
	}
	if utf8.RuneCountInString(name) > maxTitle {
		name = strings.TrimRight(string([]rune(name)[:maxTitle-1]), `\`) + "…"
	}
	title := mdEscaper.Replace(name)
	if it.Year > 0 {
		title += fmt.Sprintf(" (%d)", it.Year)
	}
	e := core.Embed{Title: title, Color: colorNew, Time: f.d.Now()}
	if p.season > 0 {
		e.Title = ""
		e.Description = fmt.Sprintf("**%s** — Season %d is on NotCinema", mdEscaper.Replace(name), p.season)
	}
	m := core.Message{}
	if it.PosterURL != "" {
		pc, cancel := context.WithTimeout(ctx, posterWait)
		data, ct, err := f.d.Silo.Image(pc, f.d.Bot, it.PosterURL)
		cancel()
		if err != nil {
			f.d.Log.Debug("announce: poster", "err", err)
		} else if len(data) > 0 && len(data) <= maxPoster && strings.HasPrefix(ct, "image/") {
			fname := "poster.jpg"
			switch {
			case strings.HasPrefix(ct, "image/png"):
				fname = "poster.png"
			case strings.HasPrefix(ct, "image/webp"):
				fname = "poster.webp"
			}
			m.Files = []core.File{{Name: fname, ContentType: ct, Data: data}}
			e.Image = "attachment://" + fname
		}
	}
	m.Embeds = []core.Embed{e}
	m.Rows = [][]core.Button{{{Label: "Watch", URL: siteItemURL + string(it.ContentID), Style: core.ButtonLink}}}
	return m, true
}
