package announce

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
	"github.com/cavnfox-lab/notcinema-bot/internal/coretest"
)

type fakeSilo struct {
	core.Silo
	mu     sync.Mutex
	items  []core.NewItem
	err    error
	days   int
	limit  int
	viewer core.Viewer
}

func (s *fakeSilo) RecentlyAdded(_ context.Context, v core.Viewer, days, limit int) ([]core.NewItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.viewer, s.days, s.limit = v, days, limit
	if s.err != nil {
		return nil, s.err
	}
	return append([]core.NewItem(nil), s.items...), nil
}
func (s *fakeSilo) Image(context.Context, core.Viewer, string) ([]byte, string, error) {
	return []byte("png"), "image/png", nil
}
func (s *fakeSilo) set(items ...core.NewItem) { s.mu.Lock(); s.items = items; s.mu.Unlock() }

type fakeStaff struct{ n int }

func (s *fakeStaff) Post(context.Context, string)           {}
func (s *fakeStaff) Problem(context.Context, string, error) { s.n++ }

type env struct {
	d     core.Deps
	fk    *coretest.Fakes
	silo  *fakeSilo
	staff *fakeStaff
	now   time.Time
}

func setup(t *testing.T) *env {
	d, fk := coretest.NewDeps(t)
	e := &env{fk: fk, silo: &fakeSilo{}, staff: &fakeStaff{}, now: coretest.Now}
	d.Silo, d.Staff = e.silo, e.staff
	d.Bot = core.Viewer{Key: "k", ProfileID: "p"}
	d.Now = func() time.Time { return e.now }
	e.d = d
	return e
}

func movie(id, name string) core.NewItem {
	return core.NewItem{ContentID: core.ContentID(id), Kind: core.KindMovie, Name: name, Year: 2020, PosterURL: "http://silo/p/" + id, AddedAt: coretest.Now}
}
func ep(id, series, name string, at time.Time) core.NewItem {
	return core.NewItem{ContentID: core.ContentID(id), SeriesID: core.ContentID(series), Kind: core.KindShow, Name: name, Year: 2021, AddedAt: at}
}

func (e *env) sends() []core.Message {
	var out []core.Message
	for _, c := range e.fk.DC.CallsTo("Send") {
		if c.Args[0] != e.d.Cfg.AnnounceChannel {
			continue
		}
		out = append(out, c.Args[1].(core.Message))
	}
	return out
}

func TestAnnounce_FirstRunSilent(t *testing.T) {
	e := setup(t)
	e.silo.set(movie("m1", "One"), ep("e1", "s1", "Show", e.now))
	New(e.d).Check(context.Background())
	if n := len(e.sends()); n != 0 {
		t.Fatalf("first run posted %d", n)
	}
	if e.silo.days != 2 || e.silo.limit != 50 || e.silo.viewer != e.d.Bot {
		t.Fatalf("silo call: %d %d", e.silo.days, e.silo.limit)
	}
	f := New(e.d)
	f.Check(context.Background())
	if n := len(e.sends()); n != 0 {
		t.Fatalf("second run reposted %d", n)
	}
}

func TestAnnounce_NewMovie(t *testing.T) {
	e := setup(t)
	f := New(e.d)
	e.silo.set(movie("m1", "One"))
	f.Check(context.Background())
	e.silo.set(movie("m1", "One"), movie("m2", "Two *x* holyarrs"), movie("m3", "Three_"))
	f.Check(context.Background())
	got := e.sends()
	if len(got) != 1 {
		t.Fatalf("posts = %d (m2 leaks and must be dropped)", len(got))
	}
	m := got[0]
	if m.Embeds[0].Title != `Three\_ (2020)` {
		t.Fatalf("title %q", m.Embeds[0].Title)
	}
	b := m.Rows[0][0]
	if b.Label != "Watch" || b.URL != "https://notcinema.com/item/m3" || b.Style != core.ButtonLink {
		t.Fatalf("button %+v", b)
	}
	if len(m.Files) != 1 || m.Embeds[0].Image != "attachment://poster.png" {
		t.Fatalf("poster %+v", m.Embeds[0])
	}
}

func TestAnnounce_NewShowOnce(t *testing.T) {
	e := setup(t)
	f := New(e.d)
	e.silo.set(movie("m1", "One"))
	f.Check(context.Background())
	e.silo.set(ep("e1", "s1", "Show", e.now), ep("e2", "s1", "Show", e.now), ep("e3", "s1", "Show", e.now))
	f.Check(context.Background())
	got := e.sends()
	if len(got) != 1 || got[0].Rows[0][0].URL != "https://notcinema.com/item/s1" {
		t.Fatalf("posts %+v", got)
	}
	e.silo.set(ep("e4", "s1", "Show", e.now))
	f.Check(context.Background())
	if len(e.sends()) != 1 {
		t.Fatal("show announced twice")
	}
}

func TestAnnounce_RestartNoRepeat(t *testing.T) {
	e := setup(t)
	e.silo.set(movie("m1", "One"))
	New(e.d).Check(context.Background())
	e.silo.set(movie("m1", "One"), movie("m2", "Two"))
	New(e.d).Check(context.Background())
	New(e.d).Check(context.Background()) // restarted again
	if n := len(e.sends()); n != 1 {
		t.Fatalf("posts = %d", n)
	}
}

func TestAnnounce_EmptyAnswerIsHiccup(t *testing.T) {
	e := setup(t)
	f := New(e.d)
	e.silo.set(movie("m1", "One"))
	f.Check(context.Background())
	e.silo.set()
	f.Check(context.Background())
	e.silo.set(movie("m1", "One"))
	f.Check(context.Background())
	if len(e.sends()) != 0 {
		t.Fatal("repost after empty answer")
	}
}

func TestAnnounce_CapAndRecord(t *testing.T) {
	e := setup(t)
	f := New(e.d)
	e.silo.set(movie("m0", "Zero"))
	f.Check(context.Background())
	var items []core.NewItem
	for i := 1; i <= 15; i++ {
		it := movie(fmt.Sprintf("n%d", i), fmt.Sprintf("T%d", i))
		it.AddedAt = e.now.Add(time.Duration(i) * time.Minute)
		items = append(items, it)
	}
	e.silo.set(items...)
	f.Check(context.Background())
	got := e.sends()
	if len(got) != 10 || !strings.HasPrefix(got[0].Embeds[0].Title, "T15") {
		t.Fatalf("posts %d", len(got))
	}
	f.Check(context.Background())
	if len(e.sends()) != 10 {
		t.Fatal("the rest were posted later")
	}
}

func TestAnnounce_PruneOld(t *testing.T) {
	e := setup(t)
	f := New(e.d)
	e.silo.set(movie("m1", "One"))
	f.Check(context.Background())
	e.now = e.now.Add(31 * 24 * time.Hour)
	e.silo.set(movie("m2", "Two"))
	f.Check(context.Background())
	var st doc
	_ = e.d.Store.Load(storeDoc, &st)
	if _, ok := st.Seen["m1"]; ok || len(st.Seen) != 1 {
		t.Fatalf("seen %v", st.Seen)
	}
}

func TestAnnounce_SaveFailurePostsNothing(t *testing.T) {
	e := setup(t)
	f := New(e.d)
	e.silo.set(movie("m1", "One"))
	f.Check(context.Background())
	e.fk.Store.SetErr("Save", errors.New("disk"))
	e.silo.set(movie("m1", "One"), movie("m2", "Two"))
	f.Check(context.Background())
	if len(e.sends()) != 0 {
		t.Fatal("posted without saving")
	}
}

func TestAnnounce_SiloDownTellsStaff(t *testing.T) {
	e := setup(t)
	e.silo.err = core.ErrUnavailable
	New(e.d).Check(context.Background())
	if e.staff.n != 1 || len(e.sends()) != 0 {
		t.Fatalf("staff %d", e.staff.n)
	}
}

func TestAnnounce_DiscordFailureNotRetried(t *testing.T) {
	e := setup(t)
	f := New(e.d)
	e.silo.set(movie("m1", "One"))
	f.Check(context.Background())
	e.fk.DC.SetErr("Send", errors.New("boom"))
	e.silo.set(movie("m1", "One"), movie("m2", "Two"))
	f.Check(context.Background())
	e.fk.DC.SetErr("Send", nil)
	f.Check(context.Background())
	if n := len(e.fk.DC.CallsTo("Send")); n != 1 {
		t.Fatalf("send calls %d", n)
	}
}
