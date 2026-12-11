// Package watch polls Silo's request list and turns changes into events
// (approved, declined, ready) for other features to react to.
package watch

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
)

const (
	// Every is how often Silo is asked.
	Every = 60 * time.Second
	// seenFile maps request id to "status/outcome" as last seen.
	seenFile = "requests-seen"
)

// Watcher compares each poll of Silo's requests with the last one it saw.
type Watcher struct {
	admin   core.SiloAdmin
	st      core.Store
	staff   core.Staff
	publish func(core.Event)
	now     func() time.Time
}

// New returns a Watcher. publish is called once per change, after the new
// state is saved, so a restart never repeats an event.
func New(admin core.SiloAdmin, st core.Store, staff core.Staff, publish func(core.Event), now func() time.Time) *Watcher {
	if now == nil {
		now = time.Now
	}
	return &Watcher{admin: admin, st: st, staff: staff, publish: publish, now: now}
}

// Run polls now and then every minute until ctx ends.
func (w *Watcher) Run(ctx context.Context) error {
	t := time.NewTicker(Every)
	defer t.Stop()
	for {
		if err := w.poll(ctx); err != nil && ctx.Err() == nil {
			slog.Default().Warn("request watch failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}

func state(r core.Request) string { return string(r.Status) + "/" + string(r.Outcome) }

// classify returns the one event a change from prev ("status/outcome") to r
// deserves, if any. Each event fires only on the edge into its state.
func classify(prev string, r core.Request) (core.EventType, bool) {
	ps, po, _ := strings.Cut(prev, "/")
	switch {
	case r.Outcome == core.OutcomeDeclined:
		if po != string(core.OutcomeDeclined) {
			return core.EventRequestDeclined, true
		}
	case r.Outcome != core.OutcomeActive:
		// cancelled and failed are not events
	case r.Status == core.StatusCompleted:
		if ps != string(core.StatusCompleted) {
			return core.EventRequestReady, true
		}
	case r.Status != core.StatusPending:
		if ps == string(core.StatusPending) && po == string(core.OutcomeActive) {
			return core.EventRequestApproved, true
		}
	}
	return "", false
}

func (w *Watcher) poll(ctx context.Context) error {
	reqs, err := w.admin.AllRequests(ctx)
	if err != nil {
		if ctx.Err() == nil { // not a shutdown
			w.staff.Problem(ctx, "Silo", err)
		}
		return err
	}
	var old map[string]string
	if err := w.st.Load(seenFile, &old); err != nil {
		return fmt.Errorf("watch: load seen requests: %w", err)
	}
	// An id not in the seen file is recorded without an event: the first run,
	// and a request that fell out of Silo's window and came back.
	cur := make(map[string]string, len(reqs))
	var events []core.Event
	for _, r := range reqs {
		s := state(r)
		cur[r.ID] = s
		prev, known := old[r.ID]
		if !known || prev == s {
			continue
		}
		if typ, ok := classify(prev, r); ok {
			events = append(events, core.Event{Type: typ, Request: r, At: w.now()})
		}
	}
	if len(reqs) == 0 && len(old) > 0 {
		// An empty list is more likely a hiccup than the end of every
		// request: keep what we know.
		return nil
	}
	if err := w.st.Save(seenFile, cur); err != nil {
		// Publish nothing: unsaved events would repeat on the next poll.
		return fmt.Errorf("watch: save seen requests: %w", err)
	}
	for _, e := range events {
		w.publish(e)
	}
	return nil
}
