package watch

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
	"github.com/cavnfox-lab/notcinema-bot/internal/coretest"
	"github.com/cavnfox-lab/notcinema-bot/internal/people"
)

var t0 = time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)

type sink struct {
	mu sync.Mutex
	ev []core.Event
}

func (s *sink) publish(e core.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ev = append(s.ev, e)
}

func (s *sink) take() []core.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.ev
	s.ev = nil
	return out
}

type rig struct {
	admin *coretest.FakeSiloAdmin
	st    *coretest.FakeStore
	dc    *coretest.FakeDiscord
	out   *sink
	w     *Watcher
	now   time.Time
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{admin: coretest.NewFakeSiloAdmin(), st: coretest.NewFakeStore(), dc: coretest.NewFakeDiscord(), out: &sink{}, now: t0}
	r.w = r.watcher()
	return r
}

func (r *rig) watcher() *Watcher {
	clock := func() time.Time { return r.now }
	staff := people.NewStaff(r.dc, "staff", clock)
	return New(r.admin, r.st, staff, r.out.publish, clock)
}

func req(id string, st core.RequestStatus, oc core.RequestOutcome) core.Request {
	return core.Request{ID: id, UserID: "u1", Name: "Movie " + id, Status: st, Outcome: oc, ContentID: core.ContentID("c-" + id)}
}

func (r *rig) poll(t *testing.T, rs ...core.Request) []core.Event {
	t.Helper()
	r.admin.SetRequests(rs)
	if err := r.w.poll(context.Background()); err != nil {
		t.Fatalf("poll: %v", err)
	}
	return r.out.take()
}

func TestWatch_FirstRunSilent(t *testing.T) {
	r := newRig(t)
	got := r.poll(t, req("1", core.StatusPending, core.OutcomeActive), req("2", core.StatusCompleted, core.OutcomeActive), req("3", core.StatusApproved, core.OutcomeDeclined))
	if len(got) != 0 {
		t.Fatalf("first run published %v", got)
	}
	if _, ok := r.st.Raw("requests-seen"); !ok {
		t.Fatal("seen file not saved")
	}
}

func TestWatch_Approved(t *testing.T) {
	r := newRig(t)
	r.poll(t, req("1", core.StatusPending, core.OutcomeActive))
	if got := r.poll(t, req("1", core.StatusPending, core.OutcomeActive)); len(got) != 0 {
		t.Fatalf("unchanged published %v", got)
	}
	got := r.poll(t, req("1", core.StatusApproved, core.OutcomeActive))
	if len(got) != 1 || got[0].Type != core.EventRequestApproved || got[0].Request.ID != "1" || !got[0].At.Equal(t0) {
		t.Fatalf("got %+v", got)
	}
	// Moving along afterwards is not a second approval.
	if got := r.poll(t, req("1", core.StatusDownloading, core.OutcomeActive)); len(got) != 0 {
		t.Fatalf("downloading published %v", got)
	}
}

func TestWatch_Declined(t *testing.T) {
	r := newRig(t)
	r.poll(t, req("1", core.StatusPending, core.OutcomeActive))
	d := req("1", core.StatusPending, core.OutcomeDeclined)
	d.OutcomeReason = "no"
	got := r.poll(t, d)
	if len(got) != 1 || got[0].Type != core.EventRequestDeclined || got[0].Request.OutcomeReason != "no" {
		t.Fatalf("got %+v", got)
	}
	// Cancelled and failed are not events.
	r.poll(t, req("2", core.StatusPending, core.OutcomeActive), d)
	if got := r.poll(t, req("2", core.StatusPending, core.OutcomeCancelled), d); len(got) != 0 {
		t.Fatalf("cancelled published %v", got)
	}
}

func TestWatch_Ready(t *testing.T) {
	r := newRig(t)
	r.poll(t, req("1", core.StatusDownloading, core.OutcomeActive), req("2", core.StatusPending, core.OutcomeActive))
	got := r.poll(t, req("1", core.StatusCompleted, core.OutcomeActive), req("2", core.StatusCompleted, core.OutcomeActive))
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	for _, e := range got {
		// Request 2 jumped from pending to completed: Ready only.
		if e.Type != core.EventRequestReady {
			t.Fatalf("event %+v", e)
		}
	}
}

func TestWatch_RestartNoRepeat(t *testing.T) {
	r := newRig(t)
	r.poll(t, req("1", core.StatusPending, core.OutcomeActive), req("2", core.StatusDownloading, core.OutcomeActive))
	if got := r.poll(t, req("1", core.StatusApproved, core.OutcomeActive), req("2", core.StatusCompleted, core.OutcomeActive)); len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	r.w = r.watcher() // restart on the same store
	if got := r.poll(t, req("1", core.StatusApproved, core.OutcomeActive), req("2", core.StatusCompleted, core.OutcomeActive)); len(got) != 0 {
		t.Fatalf("restart repeated %+v", got)
	}
}

func TestWatch_ForgetsDroppedRequests(t *testing.T) {
	r := newRig(t)
	r.poll(t, req("1", core.StatusPending, core.OutcomeActive), req("2", core.StatusPending, core.OutcomeActive))
	r.poll(t, req("2", core.StatusPending, core.OutcomeActive))
	var seen map[string]string
	if err := r.st.Load("requests-seen", &seen); err != nil || len(seen) != 1 {
		t.Fatalf("seen = %v, %v", seen, err)
	}
	// A request that reappears is recorded silently, whatever its state.
	if got := r.poll(t, req("1", core.StatusCompleted, core.OutcomeActive), req("2", core.StatusPending, core.OutcomeActive)); len(got) != 0 {
		t.Fatalf("reappeared id published %v", got)
	}
}

func TestWatch_SiloDownPostsOnce(t *testing.T) {
	r := newRig(t)
	r.admin.SetErr("AllRequests", errors.New("boom"))
	for range 3 {
		if err := r.w.poll(context.Background()); err == nil {
			t.Fatal("poll should fail")
		}
		r.now = r.now.Add(time.Minute)
	}
	if n := len(r.dc.CallsTo("Send")); n != 1 {
		t.Fatalf("staff posts = %d, want 1", n)
	}
	if got := r.out.take(); len(got) != 0 {
		t.Fatalf("published %v", got)
	}
}

func TestWatch_RunStopsOnCancel(t *testing.T) {
	r := newRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.w.Run(ctx) }()
	coretest.Eventually(t, "first poll", func() bool { return len(r.admin.CallsTo("AllRequests")) > 0 })
	cancel()
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("Run = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop")
	}
}

func TestWatch_NoRepeatOnLaterMoves(t *testing.T) {
	r := newRig(t)
	r.poll(t,
		req("d", core.StatusPending, core.OutcomeDeclined),
		req("c", core.StatusCompleted, core.OutcomeActive),
		req("a", core.StatusPending, core.OutcomeActive),
		req("f", core.StatusPending, core.OutcomeActive))
	// A declined request whose status moves, a completed one whose outcome moves.
	if got := r.poll(t, req("d", core.StatusApproved, core.OutcomeDeclined), req("c", core.StatusCompleted, core.OutcomeCancelled),
		req("a", core.StatusApproved, core.OutcomeActive), req("f", core.StatusCompleted, core.OutcomeFailed)); len(got) != 1 || got[0].Request.ID != "a" || got[0].Type != core.EventRequestApproved {
		t.Fatalf("got %+v", got)
	}
	for _, st := range []core.RequestStatus{core.StatusQueued, core.StatusDownloading} {
		if got := r.poll(t, req("a", st, core.OutcomeActive)); len(got) != 0 {
			t.Fatalf("%s published %v", st, got)
		}
	}
}

func TestWatch_CtxCancelNoProblem(t *testing.T) {
	r := newRig(t)
	r.admin.SetErr("AllRequests", context.Canceled)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := r.w.poll(ctx); err == nil {
		t.Fatal("want error")
	}
	if n := len(r.dc.CallsTo("Send")); n != 0 {
		t.Fatalf("posts = %d", n)
	}
}
