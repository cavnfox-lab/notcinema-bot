package dashboard

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
	"github.com/cavnfox-lab/notcinema-bot/internal/coretest"
)

type fakeSilo struct {
	core.Silo // unused methods panic
	mu        sync.Mutex
	items     []core.NewItem
	err       error
	imgErr    error
	gotViewer core.Viewer
	gotDays   int
	gotLimit  int
	images    []string
}

func (s *fakeSilo) RecentlyAdded(_ context.Context, v core.Viewer, days, limit int) ([]core.NewItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gotViewer, s.gotDays, s.gotLimit = v, days, limit
	if s.err != nil {
		return nil, s.err
	}
	return append([]core.NewItem(nil), s.items...), nil
}

func (s *fakeSilo) Image(_ context.Context, _ core.Viewer, url string) ([]byte, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.images = append(s.images, url)
	if s.imgErr != nil {
		return nil, "", s.imgErr
	}
	return pngBytes(), "image/png", nil
}

type fakeCal struct {
	mu     sync.Mutex
	items  []core.CalendarItem
	err    error
	imgErr error
	days   int
}

func (c *fakeCal) Upcoming(_ context.Context, days int) ([]core.CalendarItem, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.days = days
	if c.err != nil {
		return nil, c.err
	}
	return append([]core.CalendarItem(nil), c.items...), nil
}

func (c *fakeCal) Image(context.Context, string) ([]byte, string, error) {
	if c.imgErr != nil {
		return nil, "", c.imgErr
	}
	return pngBytes(), "image/png", nil
}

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
func (s *fakeStaff) list() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.problems...)
}

func pngBytes() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 40, 60))
	for x := 0; x < 40; x++ {
		for y := 0; y < 60; y++ {
			img.Set(x, y, color.RGBA{200, 30, 30, 255})
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

type env struct {
	f     *Feature
	fk    *coretest.Fakes
	silo  *fakeSilo
	cal   *fakeCal
	staff *fakeStaff
	now   time.Time
}

func newEnv(t *testing.T) *env {
	t.Helper()
	d, fk := coretest.NewDeps(t)
	e := &env{fk: fk, silo: &fakeSilo{}, cal: &fakeCal{}, staff: &fakeStaff{}, now: coretest.Now}
	d.Silo, d.Cal, d.Staff = e.silo, e.cal, e.staff
	d.Bot = core.Viewer{Key: "bot-key", ProfileID: "bot-profile"}
	d.Now = func() time.Time { return e.now }
	e.f = New(d)
	return e
}

// embeds returns the embed text of every Send and Edit, in order.
func (e *env) posted() []core.Message {
	var out []core.Message
	for _, c := range e.fk.DC.Calls() {
		switch c.Method {
		case "Send":
			out = append(out, c.Args[1].(core.Message))
		case "Edit":
			out = append(out, c.Args[2].(core.Message))
		}
	}
	return out
}

func tile(msgs []core.Message, title string) (core.Message, bool) {
	for i := len(msgs) - 1; i >= 0; i-- {
		if len(msgs[i].Embeds) > 0 && msgs[i].Embeds[0].Title == title {
			return msgs[i], true
		}
	}
	return core.Message{}, false
}

func TestRecent_OnePerShow(t *testing.T) {
	e := newEnv(t)
	at := coretest.Now
	e.silo.items = []core.NewItem{
		{ContentID: "series:severance", Kind: core.KindShow, Name: "Severance", Year: 2022, Season: 2, PosterURL: "/p/s", AddedAt: at.Add(-1 * time.Hour)},
		{ContentID: "series:severance", Kind: core.KindShow, Name: "Severance", Year: 2022, Season: 1, PosterURL: "/p/s", AddedAt: at.Add(-2 * time.Hour)},
		{ContentID: "m1", Kind: core.KindMovie, Name: "Heat", Year: 1995, PosterURL: "/p/h", AddedAt: at.Add(-3 * time.Hour)},
		{ContentID: "series:andor", Kind: core.KindShow, Name: "Andor", Year: 2022, Season: 1, PosterURL: "/p/a", AddedAt: at.Add(-30 * time.Minute)},
	}
	if err := e.f.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	m, ok := tile(e.posted(), "Recently added")
	if !ok {
		t.Fatal("no Recently added tile")
	}
	d := m.Embeds[0].Description
	if n := strings.Count(d, "Severance"); n != 1 {
		t.Fatalf("Severance appears %d times:\n%s", n, d)
	}
	for _, want := range []string{
		// A later season is named; season 1 is just the title.
		"[**Severance** · Season 2](https://notcinema.com/item/series:severance)",
		"[**Heat** (1995)](https://notcinema.com/item/m1)",
		"[**Andor** (2022)](https://notcinema.com/item/series:andor)",
	} {
		if !strings.Contains(d, want) {
			t.Errorf("missing %q in:\n%s", want, d)
		}
	}
	if strings.Contains(d, "Season 1") {
		t.Errorf("season 1 labelled:\n%s", d)
	}
	// newest first: Andor, Severance, Heat
	if !(strings.Index(d, "Andor") < strings.Index(d, "Severance") && strings.Index(d, "Severance") < strings.Index(d, "Heat")) {
		t.Errorf("not newest first:\n%s", d)
	}
	if e.silo.gotDays != 30 || e.silo.gotLimit != 50 {
		t.Errorf("asked days=%d limit=%d, want 30 and 50", e.silo.gotDays, e.silo.gotLimit)
	}
	if e.silo.gotViewer.Key != "bot-key" {
		t.Errorf("not the bot viewer: %v", e.silo.gotViewer)
	}
	if len(m.Files) != 1 || m.Embeds[0].Image == "" {
		t.Errorf("want one grid file, got %d (image %q)", len(m.Files), m.Embeds[0].Image)
	}
}

// A show's entry names its newest season even when an older season got the
// latest episode, and sits where its latest episode puts it.
func TestRecent_NewestSeasonNamed(t *testing.T) {
	e := newEnv(t)
	at := coretest.Now
	e.silo.items = []core.NewItem{
		{ContentID: "series:bear", Kind: core.KindShow, Name: "The Bear", Year: 2022, Season: 1, AddedAt: at.Add(-1 * time.Hour)},
		{ContentID: "m1", Kind: core.KindMovie, Name: "Heat", Year: 1995, AddedAt: at.Add(-2 * time.Hour)},
		{ContentID: "series:bear", Kind: core.KindShow, Name: "The Bear", Year: 2022, Season: 3, AddedAt: at.Add(-3 * time.Hour)},
	}
	if err := e.f.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	m, _ := tile(e.posted(), "Recently added")
	d := m.Embeds[0].Description
	want := "1\\. [**The Bear** · Season 3](https://notcinema.com/item/series:bear)\n2\\. [**Heat** (1995)]"
	if !strings.HasPrefix(d, want) {
		t.Fatalf("got:\n%s\nwant prefix:\n%s", d, want)
	}
}

func TestRecent_ShowsNine(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 20; i++ {
		e.silo.items = append(e.silo.items, core.NewItem{
			ContentID: core.ContentID(fmt.Sprintf("m%02d", i)), Kind: core.KindMovie, Name: fmt.Sprintf("Film %02d", i),
			AddedAt: coretest.Now.Add(-time.Duration(i) * time.Hour),
		})
	}
	if err := e.f.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	m, _ := tile(e.posted(), "Recently added")
	if n := strings.Count(m.Embeds[0].Description, "notcinema.com/item/"); n != 9 {
		t.Fatalf("%d lines, want 9", n)
	}
}

func TestUpcoming_NoLinks(t *testing.T) {
	e := newEnv(t)
	at := coretest.Now.Add(48 * time.Hour)
	e.cal.items = []core.CalendarItem{
		{Name: "Dune Messiah", Year: 2026, Kind: core.KindMovie, Date: at, PosterRef: "r1"},
		{Name: "Andor", Kind: core.KindShow, Label: "S03E01", Date: at.Add(time.Hour), PosterRef: "r2"},
	}
	if err := e.f.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	m, ok := tile(e.posted(), "Coming up")
	if !ok {
		t.Fatal("no Coming up tile")
	}
	d := m.Embeds[0].Description
	if strings.Contains(d, "http") || strings.Contains(d, "](") {
		t.Errorf("link in Coming up:\n%s", d)
	}
	want := fmt.Sprintf("**Andor** · S03E01 · <t:%d:R>", at.Add(time.Hour).Unix())
	if !strings.Contains(d, want) {
		t.Errorf("missing %q in:\n%s", want, d)
	}
	if e.cal.days != 14 {
		t.Errorf("days = %d, want 14", e.cal.days)
	}
}

func TestTiles_EditInPlace(t *testing.T) {
	e := newEnv(t)
	e.silo.items = []core.NewItem{{ContentID: "m1", Kind: core.KindMovie, Name: "Heat", AddedAt: coretest.Now}}
	e.cal.items = []core.CalendarItem{{Name: "X", Kind: core.KindMovie, Date: coretest.Now.Add(24 * time.Hour)}}
	ctx := context.Background()
	if err := e.f.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(e.fk.DC.CallsTo("Send")); n != 2 {
		t.Fatalf("first refresh sent %d, want 2", n)
	}
	if n := len(e.fk.DC.CallsTo("Pin")); n != 2 {
		t.Fatalf("pinned %d, want 2", n)
	}
	// Content changes: the next refresh edits, never sends.
	e.silo.items = append(e.silo.items, core.NewItem{ContentID: "m2", Kind: core.KindMovie, Name: "Ronin", AddedAt: coretest.Now.Add(time.Hour)})
	e.now = e.now.Add(15 * time.Minute)
	if err := e.f.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(e.fk.DC.CallsTo("Send")); n != 2 {
		t.Errorf("second refresh sent again: %d sends", n)
	}
	if n := len(e.fk.DC.CallsTo("Edit")); n != 1 {
		t.Errorf("edits = %d, want 1 (only the changed tile)", n)
	}
	// A restart keeps the ids: a new Feature on the same store edits.
	e2 := *e
	d, _ := coretest.NewDeps(t)
	d.Store, d.DC = e.fk.Store, e.fk.DC
	d.Silo, d.Cal, d.Staff, d.Bot, d.Now = e.silo, e.cal, e.staff, core.Viewer{Key: "k"}, func() time.Time { return e2.now }
	e.silo.items = append(e.silo.items, core.NewItem{ContentID: "m3", Kind: core.KindMovie, Name: "Thief", AddedAt: coretest.Now.Add(2 * time.Hour)})
	if err := New(d).Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(e.fk.DC.CallsTo("Send")); n != 2 {
		t.Errorf("after restart sent again: %d sends", n)
	}
}

func TestTiles_DeletedMessageResent(t *testing.T) {
	e := newEnv(t)
	e.silo.items = []core.NewItem{{ContentID: "m1", Kind: core.KindMovie, Name: "Heat", AddedAt: coretest.Now}}
	ctx := context.Background()
	if err := e.f.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	e.fk.DC.SetErr("Edit", core.ErrNotFound)
	e.silo.items = append(e.silo.items, core.NewItem{ContentID: "m2", Kind: core.KindMovie, Name: "Ronin", AddedAt: coretest.Now.Add(time.Hour)})
	if err := e.f.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(e.fk.DC.CallsTo("Send")); n < 2 {
		t.Fatalf("sends = %d, want a new message after the 404", n)
	}
	e.fk.DC.SetErr("Edit", nil)
	e.fk.DC.ResetCalls()
	e.silo.items = append(e.silo.items, core.NewItem{ContentID: "m3", Kind: core.KindMovie, Name: "Thief", AddedAt: coretest.Now.Add(2 * time.Hour)})
	if err := e.f.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	edits := e.fk.DC.CallsTo("Edit")
	if len(edits) != 1 || len(e.fk.DC.CallsTo("Send")) != 0 {
		t.Fatalf("after resend: %d edits %d sends", len(edits), len(e.fk.DC.CallsTo("Send")))
	}
	if id := edits[0].Args[1].(string); id == "1" {
		t.Errorf("edited the deleted message id %q", id)
	}
}

func TestTiles_UnchangedSkipped(t *testing.T) {
	e := newEnv(t)
	e.silo.items = []core.NewItem{{ContentID: "m1", Kind: core.KindMovie, Name: "Heat", AddedAt: coretest.Now}}
	ctx := context.Background()
	_ = e.f.Refresh(ctx)
	e.fk.DC.ResetCalls()
	e.now = e.now.Add(15 * time.Minute)
	_ = e.f.Refresh(ctx)
	if n := len(e.fk.DC.Calls()); n != 0 {
		t.Errorf("unchanged refresh made %d Discord calls", n)
	}
}

func TestTiles_SourceDownKeepsTile(t *testing.T) {
	e := newEnv(t)
	e.silo.items = []core.NewItem{{ContentID: "m1", Kind: core.KindMovie, Name: "Heat", AddedAt: coretest.Now}}
	e.cal.items = []core.CalendarItem{{Name: "X", Kind: core.KindMovie, Date: coretest.Now.Add(24 * time.Hour)}}
	ctx := context.Background()
	_ = e.f.Refresh(ctx)
	e.fk.DC.ResetCalls()
	e.silo.err = core.ErrUnavailable
	e.cal.items = append(e.cal.items, core.CalendarItem{Name: "Y", Kind: core.KindMovie, Date: coretest.Now.Add(30 * time.Hour)})
	err := e.f.Refresh(ctx)
	if err == nil {
		t.Error("want the failure returned")
	}
	if got := e.staff.list(); len(got) != 1 || got[0] != "Silo" {
		t.Errorf("problems = %v, want [Silo]", got)
	}
	msgs := e.posted()
	if _, ok := tile(msgs, "Recently added"); ok {
		t.Error("Recently added was touched while Silo is down")
	}
	if m, ok := tile(msgs, "Coming up"); !ok || !strings.Contains(m.Embeds[0].Description, "Y") {
		t.Error("Coming up did not refresh while Silo is down")
	}
	// And the other way round.
	e.silo.err, e.cal.err = nil, core.ErrUnavailable
	e.fk.DC.ResetCalls()
	_ = e.f.Refresh(ctx)
	if got := e.staff.list(); len(got) != 2 || got[1] != "Calendar" {
		t.Errorf("problems = %v, want Silo then Calendar", got)
	}
	if _, ok := tile(e.posted(), "Coming up"); ok {
		t.Error("Coming up was touched while the calendar is down")
	}
}

func TestTiles_PosterFailureStillPosts(t *testing.T) {
	e := newEnv(t)
	e.silo.imgErr = core.ErrUnavailable
	e.cal.imgErr = core.ErrNotFound
	e.silo.items = []core.NewItem{{ContentID: "m1", Kind: core.KindMovie, Name: "Heat", PosterURL: "/p", AddedAt: coretest.Now}}
	e.cal.items = []core.CalendarItem{{Name: "X", Kind: core.KindMovie, Date: coretest.Now.Add(24 * time.Hour), PosterRef: "r"}}
	if err := e.f.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := len(e.fk.DC.CallsTo("Send")); n != 2 {
		t.Fatalf("sent %d, want both tiles", n)
	}
	for _, m := range e.posted() {
		if len(m.Files) != 1 {
			t.Errorf("tile without its grid (placeholder expected)")
		}
	}
	if len(e.staff.list()) != 0 {
		t.Errorf("a poster failure reached staff: %v", e.staff.list())
	}
}

func TestTiles_NoHolyArrsText(t *testing.T) {
	e := newEnv(t)
	e.silo.items = []core.NewItem{
		{ContentID: "m1", Kind: core.KindMovie, Name: "HolyArrs Heat", AddedAt: coretest.Now},
		{ContentID: "m2", Kind: core.KindMovie, Name: "Ronin", Year: 1998, AddedAt: coretest.Now.Add(-time.Hour)},
	}
	e.cal.items = []core.CalendarItem{
		{Name: "Andor", Kind: core.KindShow, Label: "S03E01 · from holyarrs.lan", Date: coretest.Now.Add(24 * time.Hour)},
		{Name: "HOLYARRS Special", Kind: core.KindMovie, Date: coretest.Now.Add(25 * time.Hour)},
		{Name: "Dune", Kind: core.KindMovie, Date: coretest.Now.Add(26 * time.Hour)},
	}
	if err := e.f.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.cal.items = append(e.cal.items, core.CalendarItem{Name: "Next", Kind: core.KindMovie, Date: coretest.Now.Add(27 * time.Hour)})
	e.now = e.now.Add(time.Hour)
	_ = e.f.Refresh(context.Background())
	msgs := e.posted()
	if len(msgs) < 3 {
		t.Fatalf("only %d messages", len(msgs))
	}
	for _, m := range msgs {
		for _, em := range m.Embeds {
			all := strings.ToLower(m.Content + em.Title + em.Description + em.Footer + em.URL)
			if strings.Contains(all, "holyarrs") || strings.Contains(all, ".lan") {
				t.Errorf("leak in %q", all)
			}
		}
	}
	if m, _ := tile(msgs, "Recently added"); !strings.Contains(m.Embeds[0].Description, "Ronin") {
		t.Error("clean titles were lost with the dirty ones")
	}
	if m, _ := tile(msgs, "Coming up"); !strings.Contains(m.Embeds[0].Description, "Dune") || !strings.Contains(m.Embeds[0].Description, "Andor") {
		t.Errorf("clean entries lost:\n%s", m.Embeds[0].Description)
	}
}

func TestRun_RefreshesThenStopsOnCancel(t *testing.T) {
	e := newEnv(t)
	e.silo.items = []core.NewItem{{ContentID: "m1", Kind: core.KindMovie, Name: "Heat", AddedAt: coretest.Now}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- e.f.Run(ctx) }()
	coretest.Eventually(t, "first refresh", func() bool { return len(e.fk.DC.CallsTo("Send")) >= 1 })
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestNoChannel_DoesNothing(t *testing.T) {
	d, fk := coretest.NewDeps(t)
	d.Cfg.DashboardChannel = ""
	f := New(d)
	if err := f.Refresh(context.Background()); err != nil || len(fk.DC.Calls()) != 0 {
		t.Fatalf("err=%v calls=%d", err, len(fk.DC.Calls()))
	}
}
