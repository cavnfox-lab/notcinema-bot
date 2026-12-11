// Package notify DMs people when their request is approved, declined or ready.
package notify

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
)

const (
	siteURL    = "https://notcinema.com"
	closedOnce = 24 * time.Hour
)

// Feature is the notify feature. It has no commands.
type Feature struct {
	d      core.Deps
	closed map[string]time.Time // Discord id -> when "DMs closed" was last logged
	events <-chan core.Event
}

var _ core.Feature = (*Feature)(nil)

// New subscribes at once, so events published before Run starts are kept.
func New(d core.Deps) *Feature {
	return &Feature{d: d, closed: map[string]time.Time{}, events: d.Events.Subscribe("notify")}
}

func (*Feature) Name() string { return "notify" }

func (*Feature) Commands() []core.Command { return nil }

// Run handles events one at a time until ctx ends or the bus closes.
func (f *Feature) Run(ctx context.Context) error {
	ch := f.events
	for {
		select {
		case <-ctx.Done():
			return nil
		case e, ok := <-ch:
			if !ok {
				<-ctx.Done()
				return nil
			}
			f.handle(ctx, e)
		}
	}
}

func (f *Feature) handle(ctx context.Context, e core.Event) {
	m, ok := message(e)
	if !ok {
		return
	}
	p, ok := f.d.People.ByUser(e.Request.UserID)
	if !ok || f.d.Prefs.AlertsOff(p.DiscordID) {
		return
	}
	err := f.d.DC.DM(ctx, p.DiscordID, m)
	switch {
	case err == nil:
	case errors.Is(err, core.ErrForbidden):
		f.dmsClosed(p.DiscordID)
	default:
		f.d.Log.Warn("notify: DM failed", "err", err)
		f.d.Staff.Problem(ctx, "Discord DMs", err)
	}
}

// dmsClosed logs at most once per person per day, keeping only the last day.
func (f *Feature) dmsClosed(discordID string) {
	now := f.d.Now()
	for id, at := range f.closed {
		if now.Sub(at) >= closedOnce {
			delete(f.closed, id)
		}
	}
	if _, seen := f.closed[discordID]; seen {
		return
	}
	f.closed[discordID] = now
	f.d.Log.Info("notify: DMs closed, skipping", "discord_id", discordID)
}

func message(e core.Event) (core.Message, bool) {
	r := e.Request
	switch e.Type {
	case core.EventRequestApproved:
		return core.Message{Content: fmt.Sprintf("Your request for **%s** was approved.", r.Name)}, true
	case core.EventRequestDeclined:
		text := fmt.Sprintf("Your request for **%s** was declined.", r.Name)
		if reason := strings.TrimSpace(core.Clean(r.OutcomeReason)); reason != "" {
			text += "\n" + reason
		}
		return core.Message{Content: text}, true
	case core.EventRequestReady:
		m := core.Message{Content: fmt.Sprintf("**%s** is ready to watch on NotCinema.", r.Name)}
		if r.ContentID != "" {
			m.Rows = [][]core.Button{{{Label: "Watch", URL: siteURL + "/item/" + string(r.ContentID), Style: core.ButtonLink}}}
		}
		return m, true
	}
	return core.Message{}, false
}
