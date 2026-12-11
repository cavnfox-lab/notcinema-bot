// Package prefs keeps each person's choices (for now, whether request DMs are
// on) in prefs.json. Alerts default to on.
package prefs

import (
	"log/slog"
	"maps"
	"sync"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
)

const file = "prefs"

var _ core.Prefs = (*Prefs)(nil)

type doc struct {
	// AlertsOff holds the Discord ids that turned DMs off.
	AlertsOff map[string]bool `json:"alerts_off"`
}

// Prefs implements core.Prefs on a core.Store.
type Prefs struct {
	st core.Store
	mu sync.Mutex
	d  doc
}

// New loads prefs.json. An unreadable file starts empty (alerts on).
func New(st core.Store) *Prefs {
	p := &Prefs{st: st}
	var d doc
	if err := st.Load(file, &d); err != nil {
		// Start empty, which turns DMs on for everyone; say so.
		slog.Warn("prefs: could not read prefs.json, starting empty", "err", err)
	} else {
		p.d = d
	}
	if p.d.AlertsOff == nil {
		p.d.AlertsOff = map[string]bool{}
	}
	return p
}

func (p *Prefs) AlertsOff(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.d.AlertsOff[id]
}

func (p *Prefs) SetAlerts(id string, on bool) error {
	return p.change(func(m map[string]bool) {
		if on {
			delete(m, id)
		} else {
			m[id] = true
		}
	})
}

func (p *Prefs) Remove(id string) error {
	return p.change(func(m map[string]bool) { delete(m, id) })
}

// change edits a copy and keeps it only when the save worked.
func (p *Prefs) change(f func(map[string]bool)) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	next := maps.Clone(p.d.AlertsOff)
	f(next)
	if err := p.st.Save(file, doc{AlertsOff: next}); err != nil {
		return err
	}
	p.d.AlertsOff = next
	return nil
}
