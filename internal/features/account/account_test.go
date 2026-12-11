package account

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
	"github.com/cavnfox-lab/notcinema-bot/internal/coretest"
)

type fakePeople struct {
	person    core.Person
	err       error
	forgotten []string
	forgetErr error
	check     func()
}

func (f *fakePeople) Resolve(context.Context, string) (core.Person, core.Viewer, error) {
	f.check()
	return f.person, core.Viewer{}, f.err
}
func (f *fakePeople) ByUser(string) (core.Person, bool) { return core.Person{}, false }
func (f *fakePeople) Forget(_ context.Context, id string) error {
	f.check()
	f.forgotten = append(f.forgotten, id)
	return f.forgetErr
}

type fakePrefs struct {
	off     map[string]bool
	removed []string
	rmErr   error
	check   func()
}

func (f *fakePrefs) AlertsOff(id string) bool { return f.off[id] }
func (f *fakePrefs) SetAlerts(id string, on bool) error {
	f.check()
	f.off[id] = !on
	return nil
}
func (f *fakePrefs) Remove(id string) error {
	f.check()
	delete(f.off, id)
	f.removed = append(f.removed, id)
	return f.rmErr
}

func setup(t *testing.T) (*Feature, *coretest.Fakes, *fakePeople, *fakePrefs) {
	d, f := coretest.NewDeps(t)
	pp := &fakePeople{person: core.Person{Name: "Ana"}}
	pr := &fakePrefs{off: map[string]bool{}}
	// Resolve, Forget and the prefs writes can be slow (a people refresh,
	// Silo calls, a key mint): the interaction must be acknowledged first or
	// Discord's 3 s deadline passes.
	acked := func() {
		if len(f.DC.CallsTo("Defer"))+len(f.DC.CallsTo("DeferUpdate")) == 0 {
			t.Error("People or Prefs called before Defer/DeferUpdate")
		}
	}
	pp.check, pr.check = acked, acked
	d.People, d.Prefs = pp, pr
	feat := New(d)
	if err := f.DC.Open(context.Background(), feat.Commands(), func(ctx context.Context, in *core.Interaction) error {
		return feat.HandleComponent(ctx, in)
	}); err != nil {
		t.Fatal(err)
	}
	return feat, f, pp, pr
}

func lastRespond(t *testing.T, f *coretest.Fakes) (core.Message, bool) {
	t.Helper()
	c := f.DC.CallsTo("Respond")
	if len(c) == 0 {
		t.Fatal("no Respond")
	}
	a := c[len(c)-1].Args
	return a[1].(core.Message), a[2].(bool)
}

func TestLink_Linked(t *testing.T) {
	_, f, _, _ := setup(t)
	if err := f.DC.Invoke(context.Background(), &core.Interaction{Command: "link", UserID: "1"}); err != nil {
		t.Fatal(err)
	}
	m, eph := lastRespond(t, f)
	if m.Content != "You're linked as **Ana**." || !eph {
		t.Fatalf("got %+v eph=%v", m, eph)
	}
}

func TestLink_NotLinkedShowsButton(t *testing.T) {
	_, f, pp, _ := setup(t)
	pp.err = core.ErrNotLinked
	_ = f.DC.Invoke(context.Background(), &core.Interaction{Command: "link", UserID: "1"})
	m, eph := lastRespond(t, f)
	if !eph || len(m.Rows) != 1 || m.Rows[0][0].URL != "https://notcinema.com/account" || m.Rows[0][0].Label != "Connect Discord" {
		t.Fatalf("got %+v eph=%v", m, eph)
	}
}

func TestAlerts_OffSaved(t *testing.T) {
	_, f, _, pr := setup(t)
	_ = f.DC.Invoke(context.Background(), &core.Interaction{Command: "alerts", UserID: "1", Options: map[string]string{"state": "off"}})
	m, eph := lastRespond(t, f)
	if m.Content != "DMs about your requests are off." || !eph || !pr.off["1"] {
		t.Fatalf("got %+v eph=%v off=%v", m, eph, pr.off)
	}
	_ = f.DC.Invoke(context.Background(), &core.Interaction{Command: "alerts", UserID: "1", Options: map[string]string{"state": "on"}})
	m, _ = lastRespond(t, f)
	if m.Content != "DMs about your requests are on." || pr.off["1"] {
		t.Fatalf("got %+v", m)
	}
}

func TestAlerts_NeedsLink(t *testing.T) {
	_, f, pp, pr := setup(t)
	pp.err = core.ErrNotLinked
	_ = f.DC.Invoke(context.Background(), &core.Interaction{Command: "alerts", UserID: "1", Options: map[string]string{"state": "off"}})
	if len(pr.off) != 0 {
		t.Fatal("saved for unlinked person")
	}
	m, _ := lastRespond(t, f)
	if !strings.HasPrefix(m.Content, "Connect Discord") {
		t.Fatalf("got %q", m.Content)
	}
}

func TestAlerts_BadState(t *testing.T) {
	_, f, _, pr := setup(t)
	_ = f.DC.Invoke(context.Background(), &core.Interaction{Command: "alerts", UserID: "1", Options: map[string]string{"state": "maybe"}})
	if len(pr.off) != 0 {
		t.Fatal("saved on bad state")
	}
	if _, eph := lastRespond(t, f); !eph {
		t.Fatal("not ephemeral")
	}
}

func TestPrivacy_ForgetRemovesAll(t *testing.T) {
	_, f, pp, pr := setup(t)
	_ = f.DC.Invoke(context.Background(), &core.Interaction{Command: "privacy", UserID: "1"})
	m, eph := lastRespond(t, f)
	if !eph || m.Content != "NotCinema keeps your Discord id, whether DMs are on, and a key that lets it make requests as you. Forget me removes all of it." {
		t.Fatalf("got %+v", m)
	}
	b := m.Rows[0][0]
	if b.Label != "Forget me" || b.CustomID != "account:forget" || b.Style != core.ButtonDanger {
		t.Fatalf("button %+v", b)
	}
	if err := f.DC.Press(context.Background(), &core.Interaction{CustomID: "account:forget", UserID: "1"}); err != nil {
		t.Fatal(err)
	}
	if len(pp.forgotten) != 1 || pp.forgotten[0] != "1" || len(pr.removed) != 1 || pr.removed[0] != "1" {
		t.Fatalf("forgotten=%v removed=%v", pp.forgotten, pr.removed)
	}
	u := f.DC.CallsTo("Update")
	if len(u) != 1 {
		t.Fatalf("updates %d", len(u))
	}
	um := u[0].Args[1].(core.Message)
	if um.Content != "Done. Connect Discord again any time to use the bot." || len(um.Rows) != 0 {
		t.Fatalf("got %+v", um)
	}
}

func TestComponent_UnknownID(t *testing.T) {
	_, f, _, _ := setup(t)
	if err := f.DC.Press(context.Background(), &core.Interaction{CustomID: "account:nope", UserID: "1"}); err == nil {
		t.Fatal("want error")
	}
}

func lastUpdate(t *testing.T, f *coretest.Fakes) core.Message {
	t.Helper()
	u := f.DC.CallsTo("Update")
	if len(u) != 1 {
		t.Fatalf("updates %d", len(u))
	}
	return u[0].Args[1].(core.Message)
}

func TestPrivacy_ForgetFailure(t *testing.T) {
	feat, f, pp, pr := setup(t)
	feat.d.Staff = &fakeStaff{}
	pp.forgetErr = errors.New("boom")
	if err := f.DC.Press(context.Background(), &core.Interaction{CustomID: "account:forget", UserID: "1"}); err != nil {
		t.Fatal(err)
	}
	if m := lastUpdate(t, f); m.Content != core.GenericFailure {
		t.Fatalf("got %q", m.Content)
	}
	if len(pr.removed) != 0 {
		t.Fatal("Prefs.Remove called after Forget failed")
	}
}

func TestPrivacy_RemoveFailure(t *testing.T) {
	feat, f, _, pr := setup(t)
	feat.d.Staff = &fakeStaff{}
	pr.rmErr = errors.New("boom")
	if err := f.DC.Press(context.Background(), &core.Interaction{CustomID: "account:forget", UserID: "1"}); err != nil {
		t.Fatal(err)
	}
	if m := lastUpdate(t, f); m.Content != core.GenericFailure {
		t.Fatalf("got %q", m.Content)
	}
}

type fakeStaff struct{}

func (*fakeStaff) Post(context.Context, string)           {}
func (*fakeStaff) Problem(context.Context, string, error) {}

func TestDefer_BeforeWork(t *testing.T) {
	_, f, _, _ := setup(t)
	ctx := context.Background()
	_ = f.DC.Invoke(ctx, &core.Interaction{Command: "link", UserID: "1"})
	_ = f.DC.Invoke(ctx, &core.Interaction{Command: "alerts", UserID: "1", Options: map[string]string{"state": "off"}})
	defers := f.DC.CallsTo("Defer")
	if len(defers) != 2 {
		t.Fatalf("Defer calls %d", len(defers))
	}
	for _, c := range defers {
		if !c.Args[1].(bool) {
			t.Fatal("defer must be ephemeral like the reply")
		}
	}
	_ = f.DC.Press(ctx, &core.Interaction{UserID: "1", CustomID: "account:forget"})
	if n := len(f.DC.CallsTo("DeferUpdate")); n != 1 {
		t.Fatalf("DeferUpdate calls %d", n)
	}
}
