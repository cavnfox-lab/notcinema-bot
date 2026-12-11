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
	botV = core.Viewer{Key: "bot", ProfileID: "p0"}
	anaV = core.Viewer{Key: "ana", ProfileID: "p1"}
	ctx  = context.Background()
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
	check   func()
}

func (s *fakeSilo) rec(m string, v core.Viewer, a any) {
	if s.check != nil {
		s.check()
	}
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

type fakePeople struct {
	err   error
	check func()
}

func (p *fakePeople) Resolve(_ context.Context, id string) (core.Person, core.Viewer, error) {
	if p.check != nil {
		p.check()
	}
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
	// Every Resolve and Silo call must come after the interaction was
	// acknowledged, or a slow call passes Discord's 3 s deadline.
	acked := func() {
		if len(f.DC.CallsTo("Defer"))+len(f.DC.CallsTo("DeferUpdate")) == 0 {
			t.Error("Resolve or Silo called before Defer/DeferUpdate")
		}
	}
	s.check, p.check = acked, acked
	// No reply in any test may carry HolyArrs or .lan wording.
	t.Cleanup(func() {
		for _, c := range f.DC.Calls() {
			switch c.Method {
			case "Respond", "Update", "FollowUp":
				if leak := leakIn(c.Args[1].(core.Message)); leak != "" {
					t.Errorf("%s leaks: %q", c.Method, leak)
				}
			}
		}
	})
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
		if b.Label == label || strings.HasPrefix(b.Label, label+" ") {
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

// A show's Request button must never lead to a movie with the same TMDB id
// (or the other way round): the detail's kind is checked against the ask.
func TestRequest_DetailKindMismatch(t *testing.T) {
	for _, tc := range []struct {
		id   string
		got  core.Kind
		vals []string
	}{
		{"requests:pick:show:5", core.KindMovie, nil},
		{"requests:pick:movie:5", core.KindShow, nil},
		{"requests:go:movie:5", core.KindShow, nil},
		{"requests:seasons:5", core.KindMovie, []string{"1"}},
	} {
		_, f, s, _ := setup(t)
		s.detail = core.SearchResult{TMDBID: 5, Kind: tc.got, Name: "Other", Requestable: true}
		s.seasons = []core.Season{{Number: 1, Availability: "missing"}}
		_ = press(f, "1", tc.id, tc.vals...)
		for _, c := range s.all() {
			if c.Method == "CreateRequest" {
				t.Fatalf("%s: created %+v", tc.id, c.Arg)
			}
		}
		m, _ := last(t, f)
		if m.Content != core.GenericFailure || len(flat(m)) != 0 {
			t.Fatalf("%s: reply %+v", tc.id, m)
		}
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

// leakIn returns every user-visible string of m, or "" when none names
// HolyArrs or a .lan host.
func leakIn(m core.Message) string {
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
		return all.String()
	}
	return ""
}

// Rows as the Silo adapter maps them from listMyRequests: wording only while
// queued or downloading, state always, outcome_reason on a decline.
func TestStatus_StateWithoutWording(t *testing.T) {
	_, f, s, _ := setup(t)
	s.mine = []core.Request{
		{Name: "Heat", State: "processing", Status: core.StatusDownloading, Outcome: core.OutcomeActive, Label: "Searching", Detail: "Looking for a release"},
		{Name: "Game of Thrones", State: "pending", Status: core.StatusPending, Outcome: core.OutcomeActive},
		{Name: "The Matrix", State: "declined", Status: core.StatusPending, Outcome: core.OutcomeDeclined, OutcomeReason: "Not on any service yet."},
		{Name: "Pulp Fiction", State: "available", Status: core.StatusCompleted, Outcome: core.OutcomeActive},
		{Name: "Lost", State: "partially_available", Status: core.StatusCompleted, Outcome: core.OutcomeActive},
		{Name: "Dune", State: "failed", Status: core.StatusQueued, Outcome: core.OutcomeFailed, OutcomeReason: "HolyArrs at holyarrs.lan said no"},
		{Name: "Old", Status: core.StatusApproved, Outcome: core.OutcomeCancelled},
	}
	if err := f.DC.Invoke(ctx, &core.Interaction{Command: "status", UserID: "1"}); err != nil {
		t.Fatal(err)
	}
	m, _ := last(t, f)
	want := strings.Join([]string{
		"**Heat** · Searching · Looking for a release",
		"**Game of Thrones** · Waiting for approval",
		"**The Matrix** · Declined · Not on any service yet.",
		"**Pulp Fiction** · On NotCinema",
		"**Lost** · Partly on NotCinema",
		"**Dune** · Could not be added",
		"**Old** · Cancelled",
	}, "\n")
	if m.Content != want {
		t.Fatalf("got\n%s\nwant\n%s", m.Content, want)
	}
}

func TestSearch_FooterFromState(t *testing.T) {
	_, f, s, _ := setup(t)
	s.results = []core.SearchResult{
		{TMDBID: 1, Kind: core.KindMovie, Name: "A", State: "pending", Reason: "already_requested"},
		{TMDBID: 2, Kind: core.KindMovie, Name: "B", Reason: "already_available", ContentID: "movie:b"},
		{TMDBID: 3, Kind: core.KindMovie, Name: "C", Reason: "quota_exceeded"},
		{TMDBID: 4, Kind: core.KindMovie, Name: "D", Requestable: true},
	}
	_ = slash(f, "1", "search", "query", "x")
	m, _ := last(t, f)
	var got []string
	for _, e := range m.Embeds {
		got = append(got, e.Footer)
	}
	if strings.Join(got, "|") != "Waiting for approval|On NotCinema|Quota exceeded|" {
		t.Fatalf("footers %q", got)
	}
}

func TestCopy_NoHolyArrs(t *testing.T) {
	const bad1, bad2 = "HolyArrs answered HTTP 500", "x.lan"
	_, f, s, _ := setup(t)
	s.results = []core.SearchResult{{TMDBID: 5, Kind: core.KindMovie, Name: "Heat", Requestable: true, StateLabel: bad1}}
	s.detail = core.SearchResult{TMDBID: 5, Kind: core.KindMovie, Name: "Heat", Requestable: true}
	s.mine = []core.Request{{Name: "Heat", Label: bad1, Detail: "ok"}, {Name: "Lost", Label: "Queued", Detail: bad2}, {Name: "Up", Label: bad2, Detail: bad1}}
	s.created = core.Request{Name: "Heat", Label: bad1}
	_ = slash(f, "1", "search", "query", "heat")
	m, _ := last(t, f)
	if m.Embeds[0].Footer != "" {
		t.Fatalf("footer %q", m.Embeds[0].Footer)
	}
	_ = f.DC.Invoke(ctx, &core.Interaction{Command: "status", UserID: "1"})
	if m, _ := last(t, f); m.Content != "**Heat** · ok\n**Lost** · Queued\n**Up**" {
		t.Fatalf("%q", m.Content)
	}
	_ = press(f, "1", "requests:go:movie:5")
	if m, _ := last(t, f); m.Content != "Requested **Heat**." {
		t.Fatalf("%q", m.Content)
	}
	s.createE = core.Refused{Message: "HolyArrs said no at holyarrs.lan"}
	_ = press(f, "1", "requests:go:movie:5")
	if m, _ := last(t, f); m.Content != core.GenericFailure {
		t.Fatalf("%q", m.Content)
	}
}

func TestSearch_ButtonsNameTheirTitle(t *testing.T) {
	_, f, s, _ := setup(t)
	s.results = []core.SearchResult{
		{TMDBID: 1, Kind: core.KindMovie, Name: "Requested One", Year: 2001}, // nothing to do
		{TMDBID: 2, Kind: core.KindMovie, Name: "In Library", Year: 2002, ContentID: "c2"},
		{TMDBID: 3, Kind: core.KindShow, Name: "Wanted", Requestable: true},
		{TMDBID: 4, Kind: core.KindMovie, Name: strings.Repeat("L", 200), Year: 2004, Requestable: true},
	}
	if err := slash(f, "1", "search", "query", "x"); err != nil {
		t.Fatal(err)
	}
	m, _ := last(t, f)
	var labels []string
	for _, b := range flat(m) {
		labels = append(labels, b.Label)
		if len([]rune(b.Label)) > 80 {
			t.Errorf("label over 80: %d", len([]rune(b.Label)))
		}
	}
	want := []string{"Watch In Library (2002)", "Request Wanted"}
	if len(labels) != 3 || labels[0] != want[0] || labels[1] != want[1] || !strings.HasPrefix(labels[2], "Request LLL") {
		t.Fatalf("labels %q", labels)
	}
}

func TestRequest_Robustness(t *testing.T) {
	_, f, s, _ := setup(t)
	_ = press(f, "1", "requests:pick:movie:2147483648")
	_ = press(f, "1", "requests:pick:movie:99999999999999999999")
	if len(s.all()) != 0 {
		t.Fatalf("Silo called: %+v", s.all())
	}
	s.detail = core.SearchResult{TMDBID: 7, Kind: core.KindShow, Name: "Dup", Requestable: true}
	s.seasons = []core.Season{{Number: 2, Availability: "missing"}, {Number: 2, Availability: "missing"}, {Number: 3, Availability: "missing"}}
	_ = press(f, "1", "requests:pick:show:7")
	m, _ := last(t, f)
	if len(m.Select.Options) != 2 || m.Select.Max != 2 {
		t.Fatalf("%+v", m.Select)
	}
}

func TestStatus_ClipsToDiscordLimit(t *testing.T) {
	_, f, s, _ := setup(t)
	for i := 0; i < 10; i++ {
		s.mine = append(s.mine, core.Request{Name: strings.Repeat("n", 300), Label: "Queued"})
	}
	_ = f.DC.Invoke(ctx, &core.Interaction{Command: "status", UserID: "1"})
	m, _ := last(t, f)
	if n := len([]rune(m.Content)); n > 2000 || n == 0 || strings.Count(m.Content, "\n") != 5 {
		t.Fatalf("len %d lines %d", n, strings.Count(m.Content, "\n")+1)
	}
}

func TestDefer_BeforeWork(t *testing.T) {
	_, f, _, _ := setup(t)
	_ = slash(f, "1", "search", "query", "x")
	_ = slash(f, "1", "request", "title", "x")
	_ = f.DC.Invoke(ctx, &core.Interaction{Command: "status", UserID: "1"})
	if n := len(f.DC.CallsTo("Defer")); n != 3 {
		t.Fatalf("Defer calls %d", n)
	}
	for _, c := range f.DC.CallsTo("Defer") {
		if !c.Args[1].(bool) {
			t.Fatal("defer must be ephemeral like the reply")
		}
	}
	_ = press(f, "1", "requests:pick:movie:5")
	if n := len(f.DC.CallsTo("DeferUpdate")); n != 1 {
		t.Fatalf("DeferUpdate calls %d", n)
	}
}

func TestPick_Reasons(t *testing.T) {
	for _, k := range []core.Kind{core.KindMovie, core.KindShow} {
		for _, tc := range []struct {
			reason, want string
			watch        bool
		}{
			{"quota_exceeded", "You've reached your request limit for now.", false},
			{"requests_disabled", "**T** can't be requested.", false},
			{"blocked", "**T** can't be requested.", false},
		} {
			_, f, s, _ := setup(t)
			s.detail = core.SearchResult{TMDBID: 5, Kind: k, Name: "T", Reason: tc.reason}
			s.seasons = []core.Season{{Number: 1, Availability: "missing"}}
			if err := press(f, "1", "requests:pick:"+string(k)+":5"); err != nil {
				t.Fatal(err)
			}
			m, eph := last(t, f)
			if m.Content != tc.want || m.Select != nil || !eph {
				t.Fatalf("%s %s: %+v eph=%v", k, tc.reason, m, eph)
			}
			if _, ok := find(m, "Request"); ok {
				t.Fatalf("%s %s offers a request", k, tc.reason)
			}
		}
	}
}

func TestPick_MovieAlreadyRequestedAndAvailable(t *testing.T) {
	_, f, s, _ := setup(t)
	s.detail = core.SearchResult{TMDBID: 5, Kind: core.KindMovie, Name: "T", Reason: "already_requested"}
	if err := press(f, "1", "requests:pick:movie:5"); err != nil {
		t.Fatal(err)
	}
	if m, _ := last(t, f); m.Content != "**T** is already requested." {
		t.Fatalf("%+v", m)
	}
	_, f, s, _ = setup(t)
	s.detail = core.SearchResult{TMDBID: 5, Kind: core.KindMovie, Name: "T", Reason: "already_available", ContentID: "abc"}
	if err := press(f, "1", "requests:pick:movie:5"); err != nil {
		t.Fatal(err)
	}
	m, _ := last(t, f)
	if b, ok := find(m, "Watch"); m.Content != "Already on NotCinema." || !ok || b.URL != "https://notcinema.com/item/abc" {
		t.Fatalf("%+v", m)
	}
}
