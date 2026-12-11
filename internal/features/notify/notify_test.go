package notify

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
	"github.com/cavnfox-lab/notcinema-bot/internal/coretest"
)

type fakePeople struct{ m map[string]core.Person }

func (f *fakePeople) Resolve(context.Context, string) (core.Person, core.Viewer, error) {
	return core.Person{}, core.Viewer{}, core.ErrNotLinked
}
func (f *fakePeople) ByUser(id string) (core.Person, bool) { p, ok := f.m[id]; return p, ok }
func (f *fakePeople) Forget(context.Context, string) error { return nil }

type fakePrefs struct{ off map[string]bool }

func (f *fakePrefs) AlertsOff(id string) bool     { return f.off[id] }
func (f *fakePrefs) SetAlerts(string, bool) error { return nil }
func (f *fakePrefs) Remove(string) error          { return nil }

type fakeStaff struct {
	mu       sync.Mutex
	problems []string
}

func (s *fakeStaff) Post(context.Context, string) {}
func (s *fakeStaff) Problem(_ context.Context, src string, _ error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.problems = append(s.problems, src)
}
func (s *fakeStaff) count() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.problems) }

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuf) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

type env struct {
	f     *Feature
	fk    *coretest.Fakes
	staff *fakeStaff
	prefs *fakePrefs
	logs  *lockedBuf
	now   *time.Time
	mu    sync.Mutex
}

func setup(t *testing.T) *env {
	d, fk := coretest.NewDeps(t)
	e := &env{fk: fk, staff: &fakeStaff{}, prefs: &fakePrefs{off: map[string]bool{}}, logs: &lockedBuf{}}
	now := coretest.Now
	e.now = &now
	d.People = &fakePeople{m: map[string]core.Person{"u1": {DiscordID: "d1", Name: "Ana"}, "u2": {DiscordID: "d2", Name: "Bo"}}}
	d.Prefs, d.Staff = e.prefs, e.staff
	d.Log = slog.New(slog.NewTextHandler(e.logs, nil))
	d.Now = func() time.Time { e.mu.Lock(); defer e.mu.Unlock(); return *e.now }
	e.f = New(d)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = e.f.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	coretest.Eventually(t, "subscribe", func() bool { return len(fk.Events.Subscribers()) == 1 })
	return e
}

func (e *env) dms() []coretest.Call { return e.fk.DC.CallsTo("DM") }

func ev(typ core.EventType, r core.Request) core.Event { return core.Event{Type: typ, Request: r} }

func TestNotify_Approved(t *testing.T) {
	e := setup(t)
	e.fk.Events.Emit(ev(core.EventRequestApproved, core.Request{UserID: "u1", Name: "Dune"}))
	coretest.Eventually(t, "dm", func() bool { return len(e.dms()) == 1 })
	c := e.dms()[0]
	m := c.Args[1].(core.Message)
	if c.Args[0] != "d1" || m.Content != "Your request for **Dune** was approved." || len(m.Rows) != 0 {
		t.Fatalf("got %v %+v", c.Args[0], m)
	}
}

func TestNotify_DeclinedWithReason(t *testing.T) {
	e := setup(t)
	e.fk.Events.Emit(ev(core.EventRequestDeclined, core.Request{UserID: "u1", Name: "Dune", OutcomeReason: "Already on disc."}))
	coretest.Eventually(t, "dm", func() bool { return len(e.dms()) == 1 })
	m := e.dms()[0].Args[1].(core.Message)
	if m.Content != "Your request for **Dune** was declined.\nAlready on disc." {
		t.Fatalf("got %q", m.Content)
	}
}

func TestNotify_DeclinedReasonCleaned(t *testing.T) {
	for _, reason := range []string{"", "  ", "not on holyarrs.lan"} {
		e := setup(t)
		e.fk.Events.Emit(ev(core.EventRequestDeclined, core.Request{UserID: "u1", Name: "Dune", OutcomeReason: reason}))
		coretest.Eventually(t, "dm", func() bool { return len(e.dms()) == 1 })
		m := e.dms()[0].Args[1].(core.Message)
		if m.Content != "Your request for **Dune** was declined." {
			t.Fatalf("reason %q: got %q", reason, m.Content)
		}
	}
}

func TestNotify_ReadyWatchButton(t *testing.T) {
	e := setup(t)
	e.fk.Events.Emit(ev(core.EventRequestReady, core.Request{UserID: "u1", Name: "Dune", ContentID: "abc"}))
	coretest.Eventually(t, "dm", func() bool { return len(e.dms()) == 1 })
	m := e.dms()[0].Args[1].(core.Message)
	if m.Content != "**Dune** is ready to watch on NotCinema." || len(m.Rows) != 1 || len(m.Rows[0]) != 1 {
		t.Fatalf("got %+v", m)
	}
	b := m.Rows[0][0]
	if b.Label != "Watch" || b.URL != "https://notcinema.com/item/abc" || b.Style != core.ButtonLink {
		t.Fatalf("button %+v", b)
	}
}

func TestNotify_ReadyNoContentID(t *testing.T) {
	e := setup(t)
	e.fk.Events.Emit(ev(core.EventRequestReady, core.Request{UserID: "u1", Name: "Dune"}))
	coretest.Eventually(t, "dm", func() bool { return len(e.dms()) == 1 })
	if m := e.dms()[0].Args[1].(core.Message); len(m.Rows) != 0 {
		t.Fatalf("got %+v", m)
	}
}

func TestNotify_AlertsOffSkips(t *testing.T) {
	e := setup(t)
	e.prefs.off["d1"] = true // set before any event, so no race
	e.fk.Events.Emit(ev(core.EventRequestApproved, core.Request{UserID: "u1", Name: "Dune"}))
	e.fk.Events.Emit(ev(core.EventRequestApproved, core.Request{UserID: "u2", Name: "Two"}))
	coretest.Eventually(t, "dm", func() bool { return len(e.dms()) >= 1 })
	time.Sleep(20 * time.Millisecond)
	if d := e.dms(); len(d) != 1 || d[0].Args[0] != "d2" {
		t.Fatalf("dms = %v", d)
	}
}

func TestNotify_UnknownUserSkips(t *testing.T) {
	e := setup(t)
	e.fk.Events.Emit(ev(core.EventRequestApproved, core.Request{UserID: "nobody", Name: "Dune"}))
	e.fk.Events.Emit(ev(core.EventRequestApproved, core.Request{UserID: "u1", Name: "Two"}))
	coretest.Eventually(t, "dm", func() bool { return len(e.dms()) >= 1 })
	time.Sleep(20 * time.Millisecond)
	if n := len(e.dms()); n != 1 || e.staff.count() != 0 {
		t.Fatalf("dms = %d problems = %d", n, e.staff.count())
	}
}

func TestNotify_DMsClosed(t *testing.T) {
	e := setup(t)
	e.fk.DC.SetErr("DM", fmt.Errorf("discord dm: %w (http 403, code 50007)", core.ErrForbidden))
	r := core.Request{UserID: "u1", Name: "Dune"}
	e.fk.Events.Emit(ev(core.EventRequestApproved, r))
	e.fk.Events.Emit(ev(core.EventRequestReady, r))
	coretest.Eventually(t, "two attempts", func() bool { return len(e.dms()) == 2 })
	time.Sleep(20 * time.Millisecond)
	if n := len(e.dms()); n != 2 {
		t.Fatalf("retried: %d DM calls", n)
	}
	if e.staff.count() != 0 {
		t.Fatal("staff was told")
	}
	if n := strings.Count(e.logs.String(), "DMs closed"); n != 1 {
		t.Fatalf("logged %d times, want 1: %s", n, e.logs.String())
	}
	// a day later it logs again
	e.mu.Lock()
	*e.now = e.now.Add(25 * time.Hour)
	e.mu.Unlock()
	e.fk.Events.Emit(ev(core.EventRequestDeclined, r))
	coretest.Eventually(t, "third", func() bool { return len(e.dms()) == 3 })
	coretest.Eventually(t, "second log", func() bool { return strings.Count(e.logs.String(), "DMs closed") == 2 })
}

func TestNotify_OtherErrorToStaff(t *testing.T) {
	e := setup(t)
	e.fk.DC.SetErr("DM", errors.New("boom"))
	e.fk.Events.Emit(ev(core.EventRequestApproved, core.Request{UserID: "u1", Name: "Dune"}))
	coretest.Eventually(t, "problem", func() bool { return e.staff.count() == 1 })
	if e.staff.problems[0] != "Discord DMs" {
		t.Fatalf("source %q", e.staff.problems[0])
	}
}

func TestNotify_Name(t *testing.T) {
	d, _ := coretest.NewDeps(t)
	f := New(d)
	if f.Name() != "notify" || len(f.Commands()) != 0 {
		t.Fatal("bad name or commands")
	}
}

func TestNotify_SubscribesInNew(t *testing.T) {
	d, fk := coretest.NewDeps(t)
	New(d)
	if got := fk.Events.Subscribers(); len(got) != 1 || got[0] != "notify" {
		t.Fatalf("subscribers right after New = %v", got)
	}
}
