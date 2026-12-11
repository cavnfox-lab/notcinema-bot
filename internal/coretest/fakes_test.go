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
