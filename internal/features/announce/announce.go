// Package announce posts newly added movies, and new shows once each, to the
// announcements channel. It asks Silo what was added recently every five
// minutes and remembers what it has seen.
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

// doc is the saved state: each id (a movie, or a show's series id) and when
// it was first seen. An empty, non-nil Seen means "first run done".
type doc struct {
	Seen map[string]time.Time `json:"seen"`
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

// key is the id a title is remembered by, and the id its link points to.
func key(it core.NewItem) string {
	if it.Kind == core.KindShow && it.SeriesID != "" {
		return string(it.SeriesID)
	}
	return string(it.ContentID)
}

// Check reads what Silo added lately and posts what has not been seen.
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

	sort.SliceStable(items, func(i, j int) bool { return items[i].AddedAt.After(items[j].AddedAt) })
	var fresh []core.NewItem
	for _, it := range items {
		k := key(it)
		if k == "" {
			continue
		}
		_, known := st.Seen[k]
		st.Seen[k] = now // still listed: keep it from aging out
		if known {
			continue
		}
		fresh = append(fresh, it)
	}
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
	for _, it := range fresh {
		if posted >= maxPosts || ctx.Err() != nil {
			break
		}
		m, ok := f.message(ctx, it)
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

func (f *Feature) message(ctx context.Context, it core.NewItem) (core.Message, bool) {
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
	m.Rows = [][]core.Button{{{Label: "Watch", URL: siteItemURL + key(it), Style: core.ButtonLink}}}
	return m, true
}
