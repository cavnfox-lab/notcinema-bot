package coretest

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
)

func TestFakeStore(t *testing.T) {
	s := NewFakeStore()
	v := map[string]int{"keep": 1}
	if err := s.Load("x", &v); err != nil || v["keep"] != 1 {
		t.Fatalf("missing doc: %v %v", v, err)
	}
	if err := s.Save("x", map[string]int{"a": 2}); err != nil {
		t.Fatal(err)
	}
	var got map[string]int
	if err := s.Load("x", &got); err != nil || got["a"] != 2 {
		t.Fatalf("round trip: %v %v", got, err)
	}
	boom := errors.New("boom")
	s.SetErr("Save", boom)
	if err := s.Save("x", 1); !errors.Is(err, boom) {
		t.Fatalf("Save err = %v", err)
	}
	s.SetErr("Save", nil)
	if err := s.Save("x", 1); err != nil {
		t.Fatal(err)
	}
	if n := len(s.CallsTo("Save")); n != 3 {
		t.Fatalf("Save calls = %d", n)
	}
}

func TestFakeDiscord(t *testing.T) {
	ctx := context.Background()
	d := NewFakeDiscord()
	for _, want := range []string{"1", "2"} {
		if id, err := d.Send(ctx, "c", core.Message{Content: want}); err != nil || id != want {
			t.Fatalf("Send = %q, %v; want %q", id, err, want)
		}
	}
	d.SetErr("DM", core.ErrForbidden)
	if err := d.DM(ctx, "u", core.Message{}); !errors.Is(err, core.ErrForbidden) {
		t.Fatalf("DM err = %v", err)
	}
	_ = d.Pin(ctx, "c", "1")
	calls := d.Calls()
	var order []string
	for _, c := range calls {
		order = append(order, c.Method)
	}
	if len(order) != 4 || order[0] != "Send" || order[2] != "DM" || order[3] != "Pin" {
		t.Fatalf("order = %v", order)
	}
	if calls[1].Args[0] != "c" || calls[1].Args[1].(core.Message).Content != "2" {
		t.Fatalf("args = %v", calls[1].Args)
	}

	pressed := ""
	err := d.Open(ctx, []core.Command{{Name: "ping", Handle: func(context.Context, *core.Interaction) error { pressed = "cmd"; return nil }}},
		func(_ context.Context, in *core.Interaction) error { pressed = in.CustomID; return nil })
	if err != nil || !d.IsOpen() {
		t.Fatalf("Open: %v", err)
	}
	if err := d.Press(ctx, &core.Interaction{CustomID: "f:x"}); err != nil || pressed != "f:x" {
		t.Fatalf("Press: %v %q", err, pressed)
	}
	if err := d.Invoke(ctx, &core.Interaction{Command: "ping"}); err != nil || pressed != "cmd" {
		t.Fatalf("Invoke: %v %q", err, pressed)
	}
	if err := d.Invoke(ctx, &core.Interaction{Command: "nope"}); err == nil {
		t.Fatal("Invoke unknown = nil")
	}
}

func TestFakeIdentity(t *testing.T) {
	ctx := context.Background()
	f := NewFakeIdentity()
	f.Link("d1", "u1")
	f.Link("d2", "u2")
	f.Unlink("d2")
	got, err := f.DiscordLinks(ctx)
	if err != nil || len(got) != 1 || got["d1"] != "u1" {
		t.Fatalf("links = %v, %v", got, err)
	}
	got["d9"] = "x" // a copy
	if again, _ := f.DiscordLinks(ctx); len(again) != 1 {
		t.Fatalf("links leaked: %v", again)
	}
	f.SetErr("DiscordLinks", core.ErrUnavailable)
	if _, err := f.DiscordLinks(ctx); !errors.Is(err, core.ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
}

func TestFakeSiloAdmin(t *testing.T) {
	ctx := context.Background()
	f := NewFakeSiloAdmin()
	f.SetAccount(core.Account{SiloUserID: "u1", Username: "a"})
	f.SetAccount(core.Account{SiloUserID: "u1", Username: "b"})
	f.SetAccount(core.Account{SiloUserID: "u2"})
	f.RemoveAccount("u2")
	accs, err := f.Accounts(ctx)
	if err != nil || len(accs) != 1 || accs[0].Username != "b" {
		t.Fatalf("accounts = %v, %v", accs, err)
	}
	f.AddKey(core.BotKey{ID: "own", UserID: "u1", Label: "Phone"})
	k, secret, err := f.CreateRequestsKey(ctx, "u1")
	if err != nil || k.ID != "key-1" || k.Label != FakeBotLabel || secret != FakeSecret("key-1") {
		t.Fatalf("create = %+v %q %v", k, secret, err)
	}
	if ks, _ := f.KeysOf(ctx, "u1"); len(ks) != 2 {
		t.Fatalf("keys = %v", ks)
	}
	f.Relabel("key-1", "Renamed")
	if ks := f.Keys("u1"); ks[1].Label != "Renamed" {
		t.Fatalf("relabel = %v", ks)
	}
	if err := f.DeleteKey(ctx, "key-1"); err != nil {
		t.Fatal(err)
	}
	if err := f.DeleteKey(ctx, "key-1"); err != nil {
		t.Fatalf("second delete = %v", err)
	}
	if ks := f.Keys(""); len(ks) != 1 || ks[0].ID != "own" {
		t.Fatalf("after delete = %v", ks)
	}
	f.SetRequests([]core.Request{{ID: "r1"}})
	if rs, err := f.AllRequests(ctx); err != nil || len(rs) != 1 {
		t.Fatalf("requests = %v, %v", rs, err)
	}
	f.SetErr("CreateRequestsKey", core.ErrUnavailable)
	if _, _, err := f.CreateRequestsKey(ctx, "u1"); !errors.Is(err, core.ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if n := len(f.Keys("u1")); n != 1 {
		t.Fatalf("failed create made a key: %d", n)
	}
	if c := f.CallsTo("DeleteKey"); len(c) != 2 || c[0].Args[0] != "key-1" {
		t.Fatalf("calls = %v", c)
	}
}

func TestNewDepsAndConcurrency(t *testing.T) {
	deps, f := NewDeps(t)
	if !deps.Now().Equal(Now) || deps.Log == nil || deps.DC == nil {
		t.Fatal("deps not wired")
	}
	ch := deps.Events.Subscribe("a")
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = deps.DC.Send(context.Background(), "c", core.Message{})
			_ = deps.Store.Save("d", 1)
			f.Events.Emit(core.Event{})
		}()
	}
	wg.Wait()
	if len(ch) != 8 || len(f.DC.CallsTo("Send")) != 8 {
		t.Fatalf("events %d, sends %d", len(ch), len(f.DC.CallsTo("Send")))
	}
}
