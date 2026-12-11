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
	img    []byte
	ct     string
	hasDL  bool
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
func (s *fakeSilo) Image(ctx context.Context, _ core.Viewer, _ string) ([]byte, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, s.hasDL = ctx.Deadline()
	if s.img != nil {
		return s.img, s.ct, nil
	}
	return []byte("png"), "image/png", nil
}

// fileFailDC fails any Send that carries a file.
type fileFailDC struct {
	*coretest.FakeDiscord
	fileSends, sends int
}

func (d *fileFailDC) Send(ctx context.Context, ch string, m core.Message) (string, error) {
	d.sends++
	if len(m.Files) > 0 {
		d.fileSends++
		return "", errors.New("file refused")
	}
	return d.FakeDiscord.Send(ctx, ch, m)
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

// season is season n of a show getting episodes, as the adapter reports it.
func season(series, name string, n int, at time.Time) core.NewItem {
	return core.NewItem{ContentID: core.ContentID(series), Kind: core.KindShow, Name: name, Year: 2021, Season: n, PosterURL: "http://silo/p/" + series, AddedAt: at}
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
	e.silo.set(movie("m1", "One"), season("s1", "Show", 1, e.now), season("s2", "Other", 3, e.now))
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
	if !e.silo.hasDL {
		t.Fatal("poster fetch has no timeout")
	}
	var st doc
	_ = e.d.Store.Load(storeDoc, &st)
	if _, ok := st.Seen["m2"]; !ok {
		t.Fatalf("cleaned-out m2 not recorded: %v", st.Seen)
	}
}

// Season 1 of a show the bot does not know is the new-title post.
func TestAnnounce_NewShowSeason1TitlePost(t *testing.T) {
	e := setup(t)
	f := New(e.d)
	e.silo.set(movie("m1", "One"))
	f.Check(context.Background())
	e.silo.set(season("s1", "Show", 1, e.now))
	f.Check(context.Background())
	got := e.sends()
	if len(got) != 1 {
		t.Fatalf("posts %+v", got)
	}
	m := got[0]
	if m.Embeds[0].Title != "Show (2021)" || m.Rows[0][0].URL != "https://notcinema.com/item/s1" || len(m.Files) != 1 {
		t.Fatalf("post %+v", m)
	}
	e.silo.set(season("s1", "Show", 1, e.now.Add(time.Hour)))
	f.Check(context.Background())
	if len(e.sends()) != 1 {
		t.Fatal("show announced twice")
	}
}

// A later season of a show is its own post, named by the show, with the
// show's poster and link.
func TestAnnounce_LaterSeasonPost(t *testing.T) {
	e := setup(t)
	f := New(e.d)
	e.silo.set(movie("m1", "One"))
	f.Check(context.Background())
	e.silo.set(season("series:bm", "Black_Mirror", 2, e.now))
	f.Check(context.Background())
	got := e.sends()
	if len(got) != 1 {
		t.Fatalf("posts %+v", got)
	}
	m := got[0]
	if d := m.Embeds[0].Description; d != `**Black\_Mirror** — Season 2 is on NotCinema` {
		t.Fatalf("description %q", d)
	}
	if m.Embeds[0].Title != "" {
		t.Fatalf("title %q", m.Embeds[0].Title)
	}
	b := m.Rows[0][0]
	if b.Label != "Watch" || b.URL != "https://notcinema.com/item/series:bm" || b.Style != core.ButtonLink {
		t.Fatalf("button %+v", b)
	}
	if len(m.Files) != 1 || m.Embeds[0].Image != "attachment://poster.png" {
		t.Fatalf("poster %+v", m.Embeds[0])
	}
}

// New episodes of a season already announced never post again.
func TestAnnounce_WeeklyEpisodesNoRepost(t *testing.T) {
	e := setup(t)
	f := New(e.d)
	e.silo.set(movie("m1", "One"))
	f.Check(context.Background())
	e.silo.set(season("s1", "Show", 2, e.now))
	f.Check(context.Background())
	for week := 1; week <= 6; week++ {
		// Between episodes the season leaves the two-day window.
		e.now = coretest.Now.Add(time.Duration(week)*7*24*time.Hour - 72*time.Hour)
		e.silo.set(movie("m1", "One"))
		f.Check(context.Background())
		e.now = coretest.Now.Add(time.Duration(week) * 7 * 24 * time.Hour)
		e.silo.set(season("s1", "Show", 2, e.now))
		f.Check(context.Background())
	}
	if n := len(e.sends()); n != 1 {
		t.Fatalf("posts = %d, want the one for season 2", n)
	}
}

// Several seasons of one show in one check make one post: the newest season
// named, or the new-title post when season 1 came with them.
func TestAnnounce_MultiSeasonOnePost(t *testing.T) {
	e := setup(t)
	f := New(e.d)
	e.silo.set(movie("m1", "One"))
	f.Check(context.Background())
	e.silo.set(
		season("old", "Old Show", 2, e.now.Add(-time.Hour)),
		season("old", "Old Show", 3, e.now.Add(-2*time.Hour)),
		season("new", "New Show", 1, e.now.Add(-3*time.Hour)),
		season("new", "New Show", 2, e.now.Add(-4*time.Hour)),
		season("new", "New Show", 3, e.now.Add(-5*time.Hour)),
	)
	f.Check(context.Background())
	got := e.sends()
	if len(got) != 2 {
		t.Fatalf("posts = %d, want one per show: %+v", len(got), got)
	}
	if d := got[0].Embeds[0].Description; d != "**Old Show** — Season 3 is on NotCinema" {
		t.Fatalf("first post %q", d)
	}
	if got[1].Embeds[0].Title != "New Show (2021)" || got[1].Rows[0][0].URL != "https://notcinema.com/item/new" {
		t.Fatalf("second post %+v", got[1].Embeds[0])
	}
}

// Season 1 of a show the bot already knows (its later season is airing)
// adds nothing to say.
func TestAnnounce_KnownShowSeason1Silent(t *testing.T) {
	e := setup(t)
	f := New(e.d)
	e.silo.set(movie("m1", "One"))
	f.Check(context.Background())
	e.silo.set(season("s1", "Show", 2, e.now))
	f.Check(context.Background())
	e.silo.set(season("s1", "Show", 2, e.now), season("s1", "Show", 1, e.now))
	f.Check(context.Background())
	if n := len(e.sends()); n != 1 {
		t.Fatalf("posts = %d", n)
	}
}

func TestAnnounce_SpecialsIgnored(t *testing.T) {
	e := setup(t)
	f := New(e.d)
	e.silo.set(movie("m1", "One"))
	f.Check(context.Background())
	e.silo.set(movie("m1", "One"), season("s1", "Show", 0, e.now))
	f.Check(context.Background())
	if n := len(e.sends()); n != 0 {
		t.Fatalf("specials posted %d", n)
	}
	var st doc
	_ = e.d.Store.Load(storeDoc, &st)
	if len(st.Seen) != 1 {
		t.Fatalf("seen %v", st.Seen)
	}
}

// A store saved before seasons were tracked learns the seasons on the
// screen silently, so the upgrade does not announce every airing show;
// movies still post.
func TestAnnounce_UpgradeLearnsSeasonsSilently(t *testing.T) {
	e := setup(t)
	old := map[string]any{"seen": map[string]time.Time{"m1": e.now, "s-known": e.now}}
	if err := e.d.Store.Save(storeDoc, old); err != nil {
		t.Fatal(err)
	}
	f := New(e.d)
	e.silo.set(movie("m1", "One"), movie("m2", "Two"), season("s-known", "Known", 1, e.now), season("s-air", "Airing", 3, e.now))
	f.Check(context.Background())
	got := e.sends()
	if len(got) != 1 || got[0].Embeds[0].Title != "Two (2020)" {
		t.Fatalf("posts %+v", got)
	}
	f.Check(context.Background())
	e.silo.set(season("s-air", "Airing", 3, e.now), season("s-air", "Airing", 4, e.now))
	f.Check(context.Background())
	got = e.sends()
	if len(got) != 2 || got[1].Embeds[0].Description != "**Airing** — Season 4 is on NotCinema" {
		t.Fatalf("posts %+v", got)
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
	saves := len(e.fk.Store.CallsTo("Save"))
	e.silo.set()
	f.Check(context.Background())
	if n := len(e.fk.Store.CallsTo("Save")); n != saves {
		t.Fatalf("saved on an empty answer: %d -> %d", saves, n)
	}
	e.silo.set(movie("m1", "One"))
	f.Check(context.Background())
	if len(e.sends()) != 0 {
		t.Fatal("repost after empty answer")
	}
}

func TestAnnounce_EmptyFirstAnswerStaysFirstRun(t *testing.T) {
	e := setup(t)
	f := New(e.d)
	f.Check(context.Background())
	if n := len(e.fk.Store.CallsTo("Save")); n != 0 {
		t.Fatalf("saved on an empty first answer: %d", n)
	}
	e.silo.set(movie("m1", "One"), movie("m2", "Two"))
	f.Check(context.Background())
	if len(e.sends()) != 0 {
		t.Fatal("old items posted after an empty first answer")
	}
}

func TestAnnounce_OversizedPosterSkipped(t *testing.T) {
	e := setup(t)
	f := New(e.d)
	e.silo.set(movie("m1", "One"))
	f.Check(context.Background())
	e.silo.img, e.silo.ct = make([]byte, 5<<20+1), "image/png"
	e.silo.set(movie("m1", "One"), movie("m2", "Two"))
	f.Check(context.Background())
	got := e.sends()
	if len(got) != 1 || len(got[0].Files) != 0 || got[0].Embeds[0].Image != "" {
		t.Fatalf("posts %+v", got)
	}
}

func TestAnnounce_NonImagePosterSkipped(t *testing.T) {
	e := setup(t)
	f := New(e.d)
	e.silo.set(movie("m1", "One"))
	f.Check(context.Background())
	e.silo.img, e.silo.ct = []byte("<html>"), "text/html"
	e.silo.set(movie("m1", "One"), movie("m2", "Two"))
	f.Check(context.Background())
	got := e.sends()
	if len(got) != 1 || len(got[0].Files) != 0 || got[0].Embeds[0].Image != "" {
		t.Fatalf("posts %+v", got)
	}
}

func TestAnnounce_SendWithFileFailsRetriesWithout(t *testing.T) {
	e := setup(t)
	dc := &fileFailDC{FakeDiscord: e.fk.DC}
	e.d.DC = dc
	f := New(e.d)
	e.silo.set(movie("m1", "One"))
	f.Check(context.Background())
	e.silo.set(movie("m1", "One"), movie("m2", "Two"))
	f.Check(context.Background())
	got := e.sends()
	if dc.fileSends != 1 || len(got) != 1 || len(got[0].Files) != 0 || got[0].Embeds[0].Image != "" {
		t.Fatalf("fileSends %d posts %+v", dc.fileSends, got)
	}
	if e.staff.n != 0 {
		t.Fatalf("staff told %d times", e.staff.n)
	}
}

func TestAnnounce_StillListedShowNotReannounced(t *testing.T) {
	e := setup(t)
	f := New(e.d)
	e.silo.set(season("s1", "Show", 1, e.now))
	f.Check(context.Background())
	for day := 10; day <= 40; day += 10 {
		e.now = coretest.Now.Add(time.Duration(day) * 24 * time.Hour)
		e.silo.set(season("s1", "Show", 1, e.now))
		f.Check(context.Background())
	}
	if n := len(e.sends()); n != 0 {
		t.Fatalf("show announced again: %d", n)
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
	m2 := movie("m2", "Two")
	m2.PosterURL = "" // a poster would earn one retry without it
	e.silo.set(movie("m1", "One"), m2)
	f.Check(context.Background())
	e.fk.DC.SetErr("Send", nil)
	f.Check(context.Background())
	if n := len(e.fk.DC.CallsTo("Send")); n != 1 {
		t.Fatalf("send calls %d", n)
	}
}
