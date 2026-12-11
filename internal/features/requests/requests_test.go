package requests

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
	"github.com/cavnfox-lab/notcinema-bot/internal/coretest"
)

var (
	botV  = core.Viewer{Key: "bot", ProfileID: "p0"}
	anaV  = core.Viewer{Key: "ana", ProfileID: "p1"}
	ctx   = context.Background()
	rendr []core.Message // every message the tests rendered
)

type siloCall struct {
	Method string
	V      core.Viewer
	Arg    any
}

type fakeSilo struct {
	mu      sync.Mutex
	calls   []siloCall
	results []core.SearchResult
	detail  core.SearchResult
	seasons []core.Season
	created core.Request
	createE error
	mine    []core.Request
}

func (s *fakeSilo) rec(m string, v core.Viewer, a any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, siloCall{m, v, a})
}
func (s *fakeSilo) all() []siloCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]siloCall(nil), s.calls...)
}
func (s *fakeSilo) Search(_ context.Context, v core.Viewer, q string) ([]core.SearchResult, error) {
	s.rec("Search", v, q)
	return s.results, nil
}
func (s *fakeSilo) Detail(_ context.Context, v core.Viewer, k core.Kind, id int) (core.SearchResult, []core.Season, error) {
	s.rec("Detail", v, fmt.Sprint(k, id))
	return s.detail, s.seasons, nil
}
func (s *fakeSilo) CreateRequest(_ context.Context, v core.Viewer, r core.NewRequest) (core.Request, error) {
	s.rec("CreateRequest", v, r)
	return s.created, s.createE
}
func (s *fakeSilo) MyRequests(_ context.Context, v core.Viewer, n int) ([]core.Request, error) {
	s.rec("MyRequests", v, n)
	return s.mine, nil
}
func (s *fakeSilo) RecentlyAdded(context.Context, core.Viewer, int, int) ([]core.NewItem, error) {
	return nil, nil
}
func (s *fakeSilo) Image(context.Context, core.Viewer, string) ([]byte, string, error) {
	return nil, "", nil
}

type fakePeople struct{ err error }

func (p *fakePeople) Resolve(_ context.Context, id string) (core.Person, core.Viewer, error) {
	if p.err != nil {
		return core.Person{}, core.Viewer{}, p.err
	}
	if id != "1" {
		return core.Person{}, core.Viewer{}, core.ErrNotLinked
	}
	return core.Person{DiscordID: id, Name: "Ana"}, anaV, nil
}
func (p *fakePeople) ByUser(string) (core.Person, bool)    { return core.Person{}, false }
func (p *fakePeople) Forget(context.Context, string) error { return nil }

type fakeStaff struct{}

func (fakeStaff) Post(context.Context, string)           {}
func (fakeStaff) Problem(context.Context, string, error) {}

func setup(t *testing.T) (*Feature, *coretest.Fakes, *fakeSilo, *fakePeople) {
	d, f := coretest.NewDeps(t)
	s := &fakeSilo{}
	p := &fakePeople{}
	d.Silo, d.People, d.Staff, d.Bot = s, p, fakeStaff{}, botV
	feat := New(d)
	if err := f.DC.Open(ctx, feat.Commands(), func(ctx context.Context, in *core.Interaction) error {
		return feat.HandleComponent(ctx, in)
	}); err != nil {
		t.Fatal(err)
	}
	return feat, f, s, p
}

// last returns the newest Respond or Update message.
func last(t *testing.T, f *coretest.Fakes) (core.Message, bool) {
	t.Helper()
	var best core.Message
	var eph bool
	n := -1
	for i, c := range f.DC.Calls() {
		switch c.Method {
		case "Respond":
			best, eph, n = c.Args[1].(core.Message), c.Args[2].(bool), i
		case "Update":
			best, eph, n = c.Args[1].(core.Message), true, i
		}
	}
	if n < 0 {
		t.Fatal("no reply")
	}
	rendr = append(rendr, best)
	return best, eph
}

func slash(f *coretest.Fakes, user, cmd, key, val string) error {
	return f.DC.Invoke(ctx, &core.Interaction{Command: cmd, UserID: user, Options: map[string]string{key: val}})
}

func press(f *coretest.Fakes, user, id string, vals ...string) error {
	return f.DC.Press(ctx, &core.Interaction{UserID: user, CustomID: id, Values: vals})
}

func flat(m core.Message) []core.Button {
	var out []core.Button
	for _, r := range m.Rows {
		out = append(out, r...)
	}
	return out
}

func find(m core.Message, label string) (core.Button, bool) {
	for _, b := range flat(m) {
		if b.Label == label {
			return b, true
		}
	}
	return core.Button{}, false
}

func TestSearch_BadQuery(t *testing.T) {
	for _, q := range []string{"", "   ", strings.Repeat("a", 101)} {
		_, f, s, _ := setup(t)
		if err := slash(f, "1", "search", "query", q); err != nil {
			t.Fatal(err)
		}
		m, eph := last(t, f)
		if m.Content != "Type a movie or show name (up to 100 characters)." || !eph {
			t.Fatalf("%q: %+v", q, m)
		}
		if len(s.all()) != 0 {
			t.Fatalf("%q: Silo was called", q)
		}
	}
	_, f, s, _ := setup(t)
	if err := slash(f, "1", "request", "title", " "); err != nil {
		t.Fatal(err)
	}
	if m, _ := last(t, f); !strings.HasPrefix(m.Content, "Type a movie") || len(s.all()) != 0 {
		t.Fatalf("request bad query: %+v", m)
	}
}

func TestSearch_UnlinkedUsesBotViewer(t *testing.T) {
	_, f, s, _ := setup(t)
	s.results = []core.SearchResult{{TMDBID: 5, Kind: core.KindMovie, Name: "Heat", Year: 1995, PosterPath: "/h.jpg", Requestable: true}}
	if err := slash(f, "999", "search", "query", " heat "); err != nil {
		t.Fatal(err)
	}
	c := s.all()
	if len(c) != 1 || c[0].V != botV || c[0].Arg != "heat" {
		t.Fatalf("calls %+v", c)
	}
	m, eph := last(t, f)
	if !eph || len(m.Embeds) != 1 || m.Embeds[0].Thumbnail != "https://image.tmdb.org/t/p/w342/h.jpg" {
		t.Fatalf("%+v", m)
	}
	b, ok := find(m, "Request")
	if !ok || b.CustomID != "requests:pick:movie:5" {
		t.Fatalf("buttons %+v", flat(m))
	}
	// Linked people search as themselves.
	s.calls = nil
	if err := slash(f, "1", "search", "query", "heat"); err != nil {
		t.Fatal(err)
	}
	if c := s.all(); len(c) != 1 || c[0].V != anaV {
		t.Fatalf("calls %+v", c)
	}
}

func TestSearch_InLibraryWatchButton(t *testing.T) {
	_, f, s, _ := setup(t)
	s.results = []core.SearchResult{{TMDBID: 5, Kind: core.KindMovie, Name: "Heat", ContentID: "abc", Availability: "available"}}
	if err := slash(f, "1", "search", "query", "heat"); err != nil {
		t.Fatal(err)
	}
	m, _ := last(t, f)
	b, ok := find(m, "Watch")
	if !ok || b.URL != "https://notcinema.com/item/abc" || b.Style != core.ButtonLink {
		t.Fatalf("%+v", flat(m))
	}
	if _, ok := find(m, "Request"); ok {
		t.Fatal("in-library title offers Request")
	}
}

func TestSearch_AtMostFive(t *testing.T) {
	_, f, s, _ := setup(t)
	for i := 1; i <= 8; i++ {
		s.results = append(s.results, core.SearchResult{TMDBID: i, Kind: core.KindMovie, Name: "M", Requestable: true})
	}
	if err := slash(f, "1", "search", "query", "m"); err != nil {
		t.Fatal(err)
	}
	if m, _ := last(t, f); len(m.Embeds) != 5 || len(m.Rows) > 5 {
		t.Fatalf("embeds %d rows %d", len(m.Embeds), len(m.Rows))
	}
}

func TestRequest_NotLinked(t *testing.T) {
	_, f, s, _ := setup(t)
	if err := slash(f, "999", "request", "title", "heat"); err != nil {
		t.Fatal(err)
	}
	m, _ := last(t, f)
	if m.Content != "Connect Discord to your NotCinema account first. You only do this once." {
		t.Fatalf("%+v", m)
	}
	if len(s.all()) != 0 {
		t.Fatal("Silo called")
	}
	// A press by an unlinked person gets the same.
	if err := press(f, "999", "requests:pick:movie:5"); err != nil {
		t.Fatal(err)
	}
	if m, _ := last(t, f); !strings.HasPrefix(m.Content, "Connect Discord") || len(s.all()) != 0 {
		t.Fatalf("%+v", m)
	}
}

func TestRequest_MovieCreates(t *testing.T) {
	_, f, s, _ := setup(t)
	s.detail = core.SearchResult{TMDBID: 5, Kind: core.KindMovie, Name: "Heat", Year: 1995, PosterPath: "/h.jpg", Requestable: true}
	s.created = core.Request{Name: "Heat", Label: "Waiting for approval"}
	if err := press(f, "1", "requests:pick:movie:5"); err != nil {
		t.Fatal(err)
	}
	m, _ := last(t, f)
	b, ok := find(m, "Request")
	if !ok || b.CustomID != "requests:go:movie:5" {
		t.Fatalf("confirm %+v", flat(m))
	}
	if n := len(s.all()); n != 1 {
		t.Fatalf("created before confirm: %+v", s.all())
	}
	if err := press(f, "1", b.CustomID); err != nil {
		t.Fatal(err)
	}
	var got *siloCall
	for _, c := range s.all() {
		if c.Method == "CreateRequest" {
			c := c
			got = &c
		}
	}
	if got == nil || got.V != anaV {
		t.Fatalf("calls %+v", s.all())
	}
	nr := got.Arg.(core.NewRequest)
	if nr.Kind != core.KindMovie || nr.TMDBID != 5 || nr.Name != "Heat" || nr.Year != 1995 {
		t.Fatalf("%+v", nr)
	}
	m, _ = last(t, f)
	if m.Content != "Requested **Heat**. Waiting for approval" {
		t.Fatalf("%q", m.Content)
	}
	if l, ok := find(m, "Your requests"); !ok || l.URL != "https://notcinema.com/requests" {
		t.Fatalf("%+v", flat(m))
	}
}

func TestRequest_BadCustomID(t *testing.T) {
	_, f, s, _ := setup(t)
	for _, id := range []string{"requests:pick:podcast:5", "requests:pick:movie:x", "requests:pick:movie:-1", "requests:pick:movie", "requests:go:show:5", "requests:nope:movie:1", "requests:pick:movie:5:1"} {
		_ = press(f, "1", id)
	}
	for _, c := range s.all() {
		t.Fatalf("Silo called: %+v", c)
	}
}

func TestRequest_ShowOffersMissingSeasonsOnly(t *testing.T) {
	_, f, s, _ := setup(t)
	s.detail = core.SearchResult{TMDBID: 7, Kind: core.KindShow, Name: "Lost", Year: 2004, Requestable: true}
	s.seasons = []core.Season{
		{Number: 1, Availability: "available"},
		{Number: 2, Availability: "missing"},
		{Number: 3, Availability: "missing", Requested: true},
		{Number: 4, Availability: "partial", Episodes: 8},
	}
	s.created = core.Request{Name: "Lost", Label: "Waiting for approval"}
	if err := press(f, "1", "requests:pick:show:7"); err != nil {
		t.Fatal(err)
	}
	m, _ := last(t, f)
	if m.Select == nil || m.Select.CustomID != "requests:seasons:7" || len(m.Select.Options) != 2 ||
		m.Select.Options[0].Value != "2" || m.Select.Options[1].Value != "4" || m.Select.Max != 2 {
		t.Fatalf("%+v", m.Select)
	}
	if err := press(f, "1", "requests:seasons:7", "4", "2", "4"); err != nil {
		t.Fatal(err)
	}
	var nr core.NewRequest
	for _, c := range s.all() {
		if c.Method == "CreateRequest" {
			nr = c.Arg.(core.NewRequest)
			if c.V != anaV {
				t.Fatal("wrong viewer")
			}
		}
	}
	if nr.TMDBID != 7 || nr.Kind != core.KindShow || fmt.Sprint(nr.Seasons) != "[2 4]" {
		t.Fatalf("%+v", nr)
	}
	// A season that was not offered is refused with no request.
	s.calls = nil
	_ = press(f, "1", "requests:seasons:7", "1")
	_ = press(f, "1", "requests:seasons:7", "99", "x")
	for _, c := range s.all() {
		if c.Method == "CreateRequest" {
			t.Fatalf("created for a bad season: %+v", c)
		}
	}
}

func TestRequest_SeasonMenuCapped(t *testing.T) {
	_, f, s, _ := setup(t)
	s.detail = core.SearchResult{TMDBID: 7, Kind: core.KindShow, Name: "Long", Requestable: true}
	for i := 1; i <= 40; i++ {
		s.seasons = append(s.seasons, core.Season{Number: i, Availability: "missing"})
	}
	if err := press(f, "1", "requests:pick:show:7"); err != nil {
		t.Fatal(err)
	}
	m, _ := last(t, f)
	if len(m.Select.Options) != 25 || m.Select.Max != 25 {
		t.Fatalf("%d options", len(m.Select.Options))
	}
}

func TestRequest_AllAvailable(t *testing.T) {
	_, f, s, _ := setup(t)
	s.detail = core.SearchResult{TMDBID: 7, Kind: core.KindShow, Name: "Lost", ContentID: "xyz"}
	s.seasons = []core.Season{{Number: 1, Availability: "available"}}
	if err := press(f, "1", "requests:pick:show:7"); err != nil {
		t.Fatal(err)
	}
	m, _ := last(t, f)
	if m.Content != "Already on NotCinema." || m.Select != nil {
		t.Fatalf("%+v", m)
	}
	if b, ok := find(m, "Watch"); !ok || b.URL != "https://notcinema.com/item/xyz" {
		t.Fatalf("%+v", flat(m))
	}
}

func TestRequest_Refused(t *testing.T) {
	_, f, s, _ := setup(t)
	s.detail = core.SearchResult{TMDBID: 5, Kind: core.KindMovie, Name: "Heat", Requestable: true}
	s.createE = core.Refused{Message: "You have 5 open requests. Wait for some to finish."}
	if err := press(f, "1", "requests:go:movie:5"); err != nil {
		t.Fatal(err)
	}
	if m, _ := last(t, f); m.Content != "You have 5 open requests. Wait for some to finish." {
		t.Fatalf("%+v", m)
	}
	s.createE = errors.New("boom 500")
	if err := press(f, "1", "requests:go:movie:5"); err != nil {
		t.Fatal(err)
	}
	if m, _ := last(t, f); m.Content != core.GenericFailure {
		t.Fatalf("%+v", m)
	}
}

func TestStatus_Lines(t *testing.T) {
	_, f, s, _ := setup(t)
	s.mine = []core.Request{
		{Name: "Heat", Label: "Downloading", Detail: "45%"},
		{Name: "Lost", Label: "Waiting for approval"},
	}
	if err := f.DC.Invoke(ctx, &core.Interaction{Command: "status", UserID: "1"}); err != nil {
		t.Fatal(err)
	}
	m, eph := last(t, f)
	if m.Content != "**Heat** · Downloading · 45%\n**Lost** · Waiting for approval" || !eph {
		t.Fatalf("%q", m.Content)
	}
	if c := s.all(); len(c) != 1 || c[0].Arg != 10 || c[0].V != anaV {
		t.Fatalf("%+v", c)
	}
	s.mine = nil
	_ = f.DC.Invoke(ctx, &core.Interaction{Command: "status", UserID: "1"})
	if m, _ := last(t, f); m.Content != "You have no requests yet." {
		t.Fatalf("%q", m.Content)
	}
	_ = f.DC.Invoke(ctx, &core.Interaction{Command: "status", UserID: "999"})
	if m, _ := last(t, f); !strings.HasPrefix(m.Content, "Connect Discord") {
		t.Fatalf("%q", m.Content)
	}
}

func TestCopy_NoHolyArrs(t *testing.T) {
	// Run after the other tests have rendered their replies (same package,
	// file order), plus a few more with hostile wording.
	_, f, s, _ := setup(t)
	s.createE = core.Refused{Message: "HolyArrs said no at holyarrs.lan"}
	s.detail = core.SearchResult{TMDBID: 5, Kind: core.KindMovie, Name: "Heat", Requestable: true}
	_ = press(f, "1", "requests:go:movie:5")
	last(t, f)
	if len(rendr) == 0 {
		t.Fatal("nothing rendered")
	}
	for _, m := range rendr {
		var all strings.Builder
		all.WriteString(m.Content)
		for _, e := range m.Embeds {
			all.WriteString(e.Title + e.Description + e.URL + e.Footer + e.Thumbnail)
		}
		for _, b := range flat(m) {
			all.WriteString(b.Label + b.URL + b.CustomID)
		}
		if m.Select != nil {
			all.WriteString(m.Select.Placeholder + m.Select.CustomID)
			for _, o := range m.Select.Options {
				all.WriteString(o.Label + o.Value)
			}
		}
		low := strings.ToLower(all.String())
		if strings.Contains(low, "holyarrs") || strings.Contains(low, ".lan") {
			t.Fatalf("leak: %q", all.String())
		}
	}
}
