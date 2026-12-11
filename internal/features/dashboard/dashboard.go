// Package dashboard keeps one pinned message per tile in the dashboard
// channel and edits it in place when its content changes. The two tiles,
// Recently added (from Silo) and Coming up (from the calendar), each carry a
// 3x3 poster grid drawn here as one attached picture.
package dashboard

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
	"github.com/cavnfox-lab/notcinema-bot/internal/postergrid"
)

const (
	storeDoc     = "tiles"
	recentDays   = 30
	recentLimit  = 50 // a page of the catalog browse (Silo allows 200)
	upcomingDays = 14
	refreshEvery = 15 * time.Minute
	colorTile    = 0x5865F2
	siteItemURL  = "https://notcinema.com/item/"

	gridCells      = postergrid.Cells // titles on a tile
	posterFetchers = 3                // poster reads at once
	posterTimeout  = 20 * time.Second
	// posterRetries is how many later refreshes try again when a poster read
	// failed for a reason that may pass.
	posterRetries = 3
)

// Tile keys, in the order the messages are created.
const (
	tileRecent   = "recent"
	tileUpcoming = "upcoming"
)

type tileState struct {
	MessageID string `json:"message_id"`
	// Hash covers everything the tile shows: its text and the grid.
	Hash string `json:"hash"`
	// Retries counts the refreshes that drew this content with a poster
	// missing because its read failed.
	Retries int `json:"retries,omitempty"`
}

// gridItem is one cell of a tile. Poster is a Silo url or a calendar ref,
// by tile; empty means no poster to read.
type gridItem struct {
	Title  string `json:"title"`
	Poster string `json:"poster"`
}

type tilesDoc struct {
	Channel string               `json:"channel"`
	Tiles   map[string]tileState `json:"tiles"`
}

// Feature is the dashboard.
type Feature struct {
	d core.Deps

	mu     sync.Mutex // one refresh at a time; guards doc
	doc    tilesDoc
	loaded bool
}

// New builds the dashboard feature.
func New(d core.Deps) *Feature {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &Feature{d: d}
}

func (f *Feature) Name() string { return "dashboard" }

// Commands: the dashboard has none; it runs on its timer.
func (f *Feature) Commands() []core.Command { return nil }

func (f *Feature) enabled() bool { return f.d.Cfg.DashboardChannel != "" }

// Run refreshes now and then every 15 minutes until ctx ends.
func (f *Feature) Run(ctx context.Context) error {
	if !f.enabled() {
		<-ctx.Done()
		return nil
	}
	refresh := func() {
		if err := f.Refresh(ctx); err != nil && ctx.Err() == nil {
			f.d.Log.Warn("dashboard: refresh", "err", err)
		}
	}
	refresh()
	tick := time.NewTicker(refreshEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
			refresh()
		}
	}
}

func (f *Feature) load() {
	if f.loaded {
		return
	}
	f.loaded = true
	var doc tilesDoc
	if err := f.d.Store.Load(storeDoc, &doc); err != nil {
		f.d.Log.Warn("dashboard: load tiles", "err", err)
		doc = tilesDoc{}
	}
	ch := f.d.Cfg.DashboardChannel
	if doc.Tiles == nil || doc.Channel != ch {
		// A new channel means the old message ids are useless.
		doc = tilesDoc{Channel: ch, Tiles: map[string]tileState{}}
	}
	f.doc = doc
}

// tileSource names the staff-facing source of a tile and fetches a poster.
type tileSource struct {
	key    string
	source string // for Staff.Problem
	render func() (core.Embed, []gridItem, error)
	poster func(ctx context.Context, ref string) ([]byte, error)
}

// Refresh renders both tiles and sends, edits or skips each one. A tile whose
// source fails keeps its message as it is and is reported to staff; the other
// tile still updates. The returned error joins the failures.
func (f *Feature) Refresh(ctx context.Context) error {
	if !f.enabled() {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.load()
	now := f.d.Now()

	tiles := []tileSource{
		{tileRecent, "Silo", func() (core.Embed, []gridItem, error) {
			items, err := f.d.Silo.RecentlyAdded(ctx, f.d.Bot, recentDays, recentLimit)
			if err != nil {
				return core.Embed{}, nil, err
			}
			e, grid := renderRecent(items)
			return e, grid, nil
		}, func(ctx context.Context, ref string) ([]byte, error) {
			b, _, err := f.d.Silo.Image(ctx, f.d.Bot, ref)
			return b, err
		}},
		{tileUpcoming, "Calendar", func() (core.Embed, []gridItem, error) {
			cs, err := f.d.Cal.Upcoming(ctx, upcomingDays)
			if err != nil {
				return core.Embed{}, nil, err
			}
			e, grid := renderUpcoming(cs, now)
			return e, grid, nil
		}, func(ctx context.Context, ref string) ([]byte, error) {
			b, _, err := f.d.Cal.Image(ctx, ref)
			return b, err
		}},
	}

	var errs []error
	changed := false
	for _, t := range tiles {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		e, grid, err := t.render()
		if err != nil {
			if ctx.Err() != nil {
				errs = append(errs, ctx.Err())
				break
			}
			f.d.Log.Warn("dashboard: render tile", "tile", t.key, "err", err)
			if f.d.Staff != nil {
				f.d.Staff.Problem(ctx, t.source, err)
			}
			errs = append(errs, fmt.Errorf("tile %s: %w", t.key, err))
			continue
		}
		e.Color = colorTile
		e.Footer = "Updated"
		file := t.key + ".jpg"
		if len(grid) > 0 {
			e.Image = "attachment://" + file
		}
		msg := core.Message{Embeds: []core.Embed{clampEmbed(e)}}
		h := hashTile(msg, grid) // before Time is set: the clock must not force an edit
		st := f.doc.Tiles[t.key]
		if st.MessageID != "" && st.Hash == h && (st.Retries == 0 || st.Retries >= posterRetries) {
			continue // nothing changed: no poster reads, no upload
		}
		retries := 0
		if len(grid) > 0 {
			jpg, failed, err := f.composeGrid(ctx, t, grid)
			switch {
			case ctx.Err() != nil:
				errs = append(errs, ctx.Err())
				continue
			case err != nil:
				// The list still says everything; post it without the picture.
				f.d.Log.Warn("dashboard: draw tile", "tile", t.key, "err", err)
				msg.Embeds[0].Image = ""
			default:
				msg.Files = []core.File{{Name: file, ContentType: "image/jpeg", Data: jpg}}
			}
			if failed > 0 || err != nil {
				retries = 1
				if st.Hash == h {
					retries = st.Retries + 1
				}
			}
		}
		msg.Embeds[0].Time = now
		if err := f.sync(ctx, t.key, msg, h, retries); err != nil {
			f.d.Log.Warn("dashboard: update tile", "tile", t.key, "err", err)
			errs = append(errs, fmt.Errorf("tile %s: %w", t.key, err))
			continue
		}
		changed = true
	}
	if changed {
		if err := f.d.Store.Save(storeDoc, f.doc); err != nil {
			f.d.Log.Warn("dashboard: save tiles", "err", err)
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// composeGrid reads the posters of a tile, at most posterFetchers at once,
// and draws them as one JPEG. Each poster is scaled to its cell as soon as it
// is read, so only cell-sized pictures are held together. A title with no
// poster, or whose poster cannot be read or used, gets a cell with its name.
// failed counts the reads that failed for a reason that may pass (not "no
// such picture"), so the caller can try again later.
func (f *Feature) composeGrid(ctx context.Context, t tileSource, grid []gridItem) (jpg []byte, failed int, err error) {
	if len(grid) > gridCells {
		grid = grid[:gridCells]
	}
	type result struct {
		pic image.Image
		err error
	}
	got := map[string]*result{}
	var refs []string
	for _, g := range grid {
		if g.Poster != "" && got[g.Poster] == nil {
			got[g.Poster] = &result{}
			refs = append(refs, g.Poster)
		}
	}
	var wg sync.WaitGroup
	var decode sync.Mutex // one large picture in memory at a time
	slots := make(chan struct{}, posterFetchers)
	for _, ref := range refs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := got[ref]
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				r.err = ctx.Err()
				return
			}
			defer func() { <-slots }()
			c, cancel := context.WithTimeout(ctx, posterTimeout)
			defer cancel()
			data, err := t.poster(c, ref)
			if err != nil {
				r.err = err
				return
			}
			decode.Lock()
			defer decode.Unlock()
			r.pic, r.err = postergrid.Fit(data)
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, 0, ctx.Err()
	}
	cells := make([]postergrid.Cell, len(grid))
	missing := 0
	for i, g := range grid {
		cells[i].Title = g.Title
		r := got[g.Poster]
		if r == nil {
			continue
		}
		switch {
		case r.err == nil:
			cells[i].Picture = r.pic
		case errors.Is(r.err, core.ErrNotFound), errors.Is(r.err, core.ErrTooLarge), errors.Is(r.err, core.ErrForbidden):
			missing++ // final for this picture
		default:
			missing++
			failed++
		}
	}
	jpg, drawn, _, err := postergrid.ComposeDetail(cells)
	if err != nil {
		return nil, failed, err
	}
	f.d.Log.Info("dashboard: drew tile", "tile", t.key, "titles", len(grid), "drawn", drawn, "missing", missing, "failed", failed, "bytes", len(jpg))
	return jpg, failed, nil
}

// sync makes the channel show msg for one tile and notes its hash. An edit
// replaces the message's old attachment with the one in msg.
func (f *Feature) sync(ctx context.Context, key string, msg core.Message, hash string, retries int) error {
	ch := f.d.Cfg.DashboardChannel
	st := f.doc.Tiles[key]
	if st.MessageID != "" {
		err := f.d.DC.Edit(ctx, ch, st.MessageID, msg)
		if err == nil {
			st.Hash, st.Retries = hash, retries
			f.doc.Tiles[key] = st
			return nil
		}
		if !errors.Is(err, core.ErrNotFound) {
			return err
		}
		// The message was deleted: fall through and make a new one.
	}
	id, err := f.d.DC.Send(ctx, ch, msg)
	if err != nil {
		return err
	}
	f.doc.Tiles[key] = tileState{MessageID: id, Hash: hash, Retries: retries}
	if err := f.d.DC.Pin(ctx, ch, id); err != nil {
		f.d.Log.Warn("dashboard: pin tile", "tile", key, "err", err)
	}
	return nil
}

// hashTile is the identity of what a tile shows. The picture itself is left
// out: it follows from the grid, and drawing it is what the hash avoids.
func hashTile(m core.Message, grid []gridItem) string {
	b, _ := json.Marshal(struct {
		Msg  core.Message
		Grid []gridItem
	}{m, grid})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func body(lines []string) string {
	if len(lines) == 0 {
		return "Nothing here yet."
	}
	return joinLines(lines, maxEmbedDesc)
}

// renderRecent is the Recently added tile: the gridCells newest movies and
// shows, newest first, linked to the title on NotCinema. A show has one
// entry, placed by its latest episode and named by its newest season
// ("Severance · Season 2"); a show whose newest season is 1 is just its
// title, like a movie.
func renderRecent(items []core.NewItem) (core.Embed, []gridItem) {
	items = append([]core.NewItem(nil), items...)
	sort.SliceStable(items, func(i, j int) bool { return items[i].AddedAt.After(items[j].AddedAt) })
	type entry struct {
		it     core.NewItem
		season int
	}
	var entries []*entry
	byID := map[core.ContentID]*entry{}
	for _, it := range items {
		name := core.Clean(it.Name)
		if it.ContentID == "" || strings.TrimSpace(name) == "" {
			continue
		}
		it.Name = name
		if e := byID[it.ContentID]; e != nil {
			e.season = max(e.season, it.Season)
			if e.it.PosterURL == "" {
				e.it.PosterURL = it.PosterURL
			}
			continue
		}
		e := &entry{it: it, season: it.Season}
		byID[it.ContentID] = e
		entries = append(entries, e)
	}
	var lines []string
	var grid []gridItem
	for _, e := range entries {
		if len(grid) == gridCells {
			break
		}
		label, cell := titleLabel(e.it.Name, e.it.Year), e.it.Name
		if e.it.Kind == core.KindShow && e.season > 1 {
			label = fmt.Sprintf("**%s** · Season %d", safeName(e.it.Name), e.season)
			cell = fmt.Sprintf("%s · Season %d", e.it.Name, e.season)
		}
		lines = append(lines, fmt.Sprintf("%d\\. [%s](%s%s)", len(grid)+1, label, siteItemURL, e.it.ContentID))
		grid = append(grid, gridItem{Title: cell, Poster: e.it.PosterURL})
	}
	return core.Embed{Title: "Recently added", Description: body(lines)}, grid
}

// renderUpcoming is the Coming up tile: the next gridCells releases with when
// they come, no links. Episodes of one show on the same day (UTC) share a
// line and a cell, so a season dropped at once does not fill the grid.
func renderUpcoming(cs []core.CalendarItem, now time.Time) (core.Embed, []gridItem) {
	cs = append([]core.CalendarItem(nil), cs...)
	sort.SliceStable(cs, func(i, j int) bool { return cs[i].Date.Before(cs[j].Date) })
	type entry struct {
		c      core.CalendarItem
		labels []string
	}
	var entries []entry
	same := map[string]int{} // show and day -> index in entries
	for _, c := range cs {
		name := core.Clean(c.Name)
		if strings.TrimSpace(name) == "" || c.Date.Before(now.Add(-12*time.Hour)) {
			continue
		}
		c.Name = name
		label := core.Clean(c.Label)
		key := ""
		if c.Kind == core.KindShow {
			key = name + "\x00" + c.Date.UTC().Format(time.DateOnly)
			if i, ok := same[key]; ok {
				entries[i].labels = append(entries[i].labels, label)
				continue
			}
		}
		if len(entries) == gridCells {
			continue // full, but a later episode may still join a line
		}
		if key != "" {
			same[key] = len(entries)
		}
		entries = append(entries, entry{c: c, labels: []string{label}})
	}
	lines := make([]string, 0, len(entries))
	grid := make([]gridItem, 0, len(entries))
	for i, e := range entries {
		l := fmt.Sprintf("%d\\. **%s**", i+1, safeName(e.c.Name))
		if label := episodesLabel(e.labels); label != "" {
			l += " · " + safeName(label)
		}
		l += " · " + relTime(e.c.Date)
		lines = append(lines, l)
		grid = append(grid, gridItem{Title: e.c.Name, Poster: e.c.PosterRef})
	}
	return core.Embed{Title: "Coming up", Description: body(lines)}, grid
}

// episodesLabel is the label of one line: the release's own label, or for
// several episodes their range ("S02E01–E08") when they run on in one
// season, else how many there are.
func episodesLabel(labels []string) string {
	if len(labels) == 1 {
		return labels[0]
	}
	nums := make([]int, 0, len(labels))
	season := -1
	for _, l := range labels {
		var s, e int
		if n, _ := fmt.Sscanf(l, "S%dE%d", &s, &e); n != 2 || (season >= 0 && s != season) {
			return fmt.Sprintf("%d episodes", len(labels))
		}
		season = s
		nums = append(nums, e)
	}
	sort.Ints(nums)
	for i := 1; i < len(nums); i++ {
		if nums[i] != nums[i-1]+1 {
			return fmt.Sprintf("%d episodes", len(labels))
		}
	}
	return fmt.Sprintf("S%02dE%02d–E%02d", season, nums[0], nums[len(nums)-1])
}
