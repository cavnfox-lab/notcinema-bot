// Package account holds /link, /alerts and /privacy.
package account

import (
	"context"
	"fmt"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
)

const forgetID = "account:forget"

// Feature is the account feature.
type Feature struct{ d core.Deps }

var _ core.ComponentFeature = (*Feature)(nil)

func New(d core.Deps) *Feature { return &Feature{d: d} }

func (*Feature) Name() string { return "account" }

func (f *Feature) Commands() []core.Command {
	return []core.Command{
		{Name: "link", Description: "Check your NotCinema link", Handle: f.link},
		{Name: "alerts", Description: "Turn DMs about your requests on or off",
			Options: []core.Option{{Name: "state", Description: "on or off", Type: core.OptString, Required: true, Choices: []string{"on", "off"}}},
			Handle:  f.alerts},
		{Name: "privacy", Description: "What NotCinema keeps about you", Handle: f.privacy},
	}
}

func (*Feature) Run(ctx context.Context) error { <-ctx.Done(); return nil }

func (f *Feature) reply(ctx context.Context, in *core.Interaction, m core.Message) error {
	return f.d.DC.Respond(ctx, in, m, true)
}

func (f *Feature) fail(ctx context.Context, in *core.Interaction, err error) error {
	m := core.ReplyFor(err)
	if m.Content == core.GenericFailure {
		f.d.Log.Warn("account command failed", "command", in.Command, "err", err)
		f.d.Staff.Problem(ctx, "account", err)
	}
	return f.reply(ctx, in, m)
}

// Resolve can mean a people refresh, Silo reads and a key mint, so every
// handler acknowledges first (Respond after Defer fills in the reply, Update
// after DeferUpdate edits the pressed message).
func (f *Feature) link(ctx context.Context, in *core.Interaction) error {
	if err := f.d.DC.Defer(ctx, in, true); err != nil {
		return err
	}
	p, _, err := f.d.People.Resolve(ctx, in.UserID)
	if err != nil {
		return f.fail(ctx, in, err)
	}
	return f.reply(ctx, in, core.Message{Content: fmt.Sprintf("You're linked as **%s**.", p.Name)})
}

func (f *Feature) alerts(ctx context.Context, in *core.Interaction) error {
	state := in.Options["state"]
	if state != "on" && state != "off" {
		return f.reply(ctx, in, core.Message{Content: "Choose on or off."})
	}
	if err := f.d.DC.Defer(ctx, in, true); err != nil {
		return err
	}
	if _, _, err := f.d.People.Resolve(ctx, in.UserID); err != nil {
		return f.fail(ctx, in, err)
	}
	if err := f.d.Prefs.SetAlerts(in.UserID, state == "on"); err != nil {
		return f.fail(ctx, in, err)
	}
	return f.reply(ctx, in, core.Message{Content: "DMs about your requests are " + state + "."})
}

func (f *Feature) privacy(ctx context.Context, in *core.Interaction) error {
	return f.reply(ctx, in, core.Message{
		Content: "NotCinema keeps your Discord id, whether DMs are on, and a key that lets it make requests as you. Forget me removes all of it.",
		Rows:    [][]core.Button{{{Label: "Forget me", CustomID: forgetID, Style: core.ButtonDanger}}},
	})
}

// HandleComponent handles the Forget me button.
func (f *Feature) HandleComponent(ctx context.Context, in *core.Interaction) error {
	if in.CustomID != forgetID {
		return fmt.Errorf("account: unknown component %q", in.CustomID)
	}
	if err := f.d.DC.DeferUpdate(ctx, in); err != nil {
		return err
	}
	err := f.d.People.Forget(ctx, in.UserID)
	if err == nil {
		err = f.d.Prefs.Remove(in.UserID)
	}
	if err != nil {
		f.d.Log.Warn("forget failed", "err", err)
		f.d.Staff.Problem(ctx, "account", err)
		return f.d.DC.Update(ctx, in, core.Message{Content: core.GenericFailure})
	}
	return f.d.DC.Update(ctx, in, core.Message{Content: "Done. Connect Discord again any time to use the bot."})
}
