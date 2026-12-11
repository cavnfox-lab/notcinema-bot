// Package requests holds /search, /request and /status. Every call goes
// through Silo as the person (their Viewer), never through HolyArrs.
package requests

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
)

// Feature is the requests feature.
type Feature struct{ d core.Deps }

var _ core.ComponentFeature = (*Feature)(nil)

func New(d core.Deps) *Feature { return &Feature{d: d} }

func (*Feature) Name() string { return "requests" }

func (f *Feature) Commands() []core.Command {
	return []core.Command{
		{Name: "search", Description: "Find a movie or show on NotCinema",
			Options: []core.Option{{Name: "query", Description: "Movie or show name", Type: core.OptString, Required: true}},
			Handle:  f.search},
		{Name: "request", Description: "Ask for a movie or show",
			Options: []core.Option{{Name: "title", Description: "Movie or show name", Type: core.OptString, Required: true}},
			Handle:  f.request},
		{Name: "status", Description: "See your requests", Handle: f.status},
	}
}

func (*Feature) Run(ctx context.Context) error { <-ctx.Done(); return nil }

func (f *Feature) reply(ctx context.Context, in *core.Interaction, m core.Message) error {
	return f.d.DC.Respond(ctx, in, m, true)
}

// answer replies to a command with Respond and to a component press by
// editing the message the press came from.
func (f *Feature) answer(ctx context.Context, in *core.Interaction, m core.Message) error {
	if in.CustomID != "" {
		return f.d.DC.Update(ctx, in, m)
	}
	return f.reply(ctx, in, m)
}

func (f *Feature) fail(ctx context.Context, in *core.Interaction, err error) error {
	m := core.ReplyFor(err)
	if m.Content == core.GenericFailure {
		f.d.Log.Warn("requests failed", "command", in.Command, "err", err)
		f.d.Staff.Problem(ctx, "requests", err)
	}
	return f.answer(ctx, in, m)
}

func (f *Feature) search(ctx context.Context, in *core.Interaction) error {
	q, ok := cleanQuery(in.Options["query"])
	if !ok {
		return f.reply(ctx, in, core.Message{Content: badQueryMsg})
	}
	if err := f.d.DC.Defer(ctx, in, true); err != nil {
		return err
	}
	v := f.d.Bot
	_, pv, err := f.d.People.Resolve(ctx, in.UserID)
	switch {
	case err == nil:
		v = pv
	case errors.Is(err, core.ErrNotLinked), errors.Is(err, core.ErrNoSiloAccount), errors.Is(err, core.ErrAdminAccount):
		// Anyone else searches as the bot.
	default:
		return f.fail(ctx, in, err)
	}
	return f.showResults(ctx, in, v, q)
}

func (f *Feature) showResults(ctx context.Context, in *core.Interaction, v core.Viewer, q string) error {
	rs, err := f.d.Silo.Search(ctx, v, q)
	if err != nil {
		return f.fail(ctx, in, err)
	}
	return f.reply(ctx, in, resultsMessage(rs))
}

// request needs a linked person first, then shows results to pick from.
func (f *Feature) request(ctx context.Context, in *core.Interaction) error {
	q, ok := cleanQuery(in.Options["title"])
	if !ok {
		return f.reply(ctx, in, core.Message{Content: badQueryMsg})
	}
	if err := f.d.DC.Defer(ctx, in, true); err != nil {
		return err
	}
	_, v, err := f.d.People.Resolve(ctx, in.UserID)
	if err != nil {
		return f.fail(ctx, in, err)
	}
	return f.showResults(ctx, in, v, q)
}

func (f *Feature) status(ctx context.Context, in *core.Interaction) error {
	if err := f.d.DC.Defer(ctx, in, true); err != nil {
		return err
	}
	_, v, err := f.d.People.Resolve(ctx, in.UserID)
	if err != nil {
		return f.fail(ctx, in, err)
	}
	rs, err := f.d.Silo.MyRequests(ctx, v, 10)
	if err != nil {
		return f.fail(ctx, in, err)
	}
	if len(rs) == 0 {
		return f.reply(ctx, in, core.Message{Content: "You have no requests yet."})
	}
	lines := make([]string, 0, len(rs))
	for _, r := range rs {
		l := "**" + r.Name + "**"
		for _, part := range statusParts(r) {
			if part = core.Clean(part); part != "" {
				l += " · " + part
			}
		}
		lines = append(lines, l)
	}
	return f.reply(ctx, in, core.Message{Content: clipLines(lines, maxContent)})
}

// HandleComponent handles the Request button, the season menu and the
// confirm button. The person is always the one who pressed: nothing about who
// they are is read from the CustomID.
func (f *Feature) HandleComponent(ctx context.Context, in *core.Interaction) error {
	parts := strings.Split(in.CustomID, ":")
	if len(parts) < 3 || parts[0] != "requests" {
		return fmt.Errorf("requests: unknown component %q", in.CustomID)
	}
	switch {
	case parts[1] == "pick" && len(parts) == 4:
		k, ok1 := parseKind(parts[2])
		id, ok2 := parseTMDB(parts[3])
		if ok1 && ok2 {
			return f.pick(ctx, in, k, id)
		}
	case parts[1] == "go" && len(parts) == 4 && parts[2] == "movie":
		if id, ok := parseTMDB(parts[3]); ok {
			return f.create(ctx, in, core.KindMovie, id, nil)
		}
	case parts[1] == "seasons" && len(parts) == 3:
		if id, ok := parseTMDB(parts[2]); ok {
			return f.create(ctx, in, core.KindShow, id, in.Values)
		}
	}
	return fmt.Errorf("requests: bad component %q", in.CustomID)
}

func alreadyThere(content core.ContentID) core.Message {
	m := core.Message{Content: "Already on NotCinema."}
	if content != "" {
		m.Rows = [][]core.Button{{watchButton("Watch", content, "")}}
	}
	return m
}

func (f *Feature) pick(ctx context.Context, in *core.Interaction, k core.Kind, id int) error {
	if err := f.d.DC.DeferUpdate(ctx, in); err != nil {
		return err
	}
	_, v, err := f.d.People.Resolve(ctx, in.UserID)
	if err != nil {
		return f.fail(ctx, in, err)
	}
	r, seasons, err := f.detail(ctx, v, k, id)
	if err != nil {
		return f.fail(ctx, in, err)
	}
	cant := core.Message{Content: "**" + r.Name + "** can't be requested."}
	switch r.Reason {
	case "quota_exceeded":
		if k == core.KindMovie || !r.Requestable {
			return f.answer(ctx, in, core.Message{Content: "You've reached your request limit for now."})
		}
	case "requests_disabled", "blocked":
		if k == core.KindMovie || !r.Requestable {
			return f.answer(ctx, in, cant)
		}
	}
	if k == core.KindMovie {
		switch {
		case r.Availability == "available" || (r.ContentID != "" && !r.Requestable):
			return f.answer(ctx, in, alreadyThere(r.ContentID))
		case !r.Requestable:
			return f.answer(ctx, in, core.Message{Content: "**" + r.Name + "** is already requested.", Rows: [][]core.Button{{requestsButton()}}})
		}
		return f.answer(ctx, in, core.Message{
			Content: "Request **" + titleOf(r) + "**?",
			Rows:    [][]core.Button{{{Label: "Request", CustomID: goID(id), Style: core.ButtonSuccess}}},
		})
	}
	missing := missingSeasons(seasons)
	if len(missing) == 0 {
		if len(seasons) > 0 && !slices.ContainsFunc(seasons, func(s core.Season) bool { return s.Availability != "available" }) {
			return f.answer(ctx, in, alreadyThere(r.ContentID))
		}
		return f.answer(ctx, in, core.Message{Content: "**" + r.Name + "** is already requested.", Rows: [][]core.Button{{requestsButton()}}})
	}
	return f.answer(ctx, in, seasonMenu(r, missing))
}

// detail reads a title and checks it is the kind that was asked for: TMDB
// movie and show ids overlap, so a mismatch would offer an unrelated title.
func (f *Feature) detail(ctx context.Context, v core.Viewer, k core.Kind, id int) (core.SearchResult, []core.Season, error) {
	r, seasons, err := f.d.Silo.Detail(ctx, v, k, id)
	if err != nil {
		return core.SearchResult{}, nil, err
	}
	if r.Kind != k {
		return core.SearchResult{}, nil, fmt.Errorf("requests: asked for a %s %d, Silo answered a %q: %w", k, id, r.Kind, core.ErrUnavailable)
	}
	return r, seasons, nil
}

// create validates what was chosen against Silo's fresh detail, then asks.
func (f *Feature) create(ctx context.Context, in *core.Interaction, k core.Kind, id int, values []string) error {
	if err := f.d.DC.DeferUpdate(ctx, in); err != nil {
		return err
	}
	_, v, err := f.d.People.Resolve(ctx, in.UserID)
	if err != nil {
		return f.fail(ctx, in, err)
	}
	r, seasons, err := f.detail(ctx, v, k, id)
	if err != nil {
		return f.fail(ctx, in, err)
	}
	nr := core.NewRequest{Kind: k, TMDBID: id, Name: r.Name, Year: r.Year, PosterPath: r.PosterPath}
	if k == core.KindShow {
		offered := map[int]bool{}
		missing := missingSeasons(seasons)
		for _, s := range missing[:min(len(missing), maxSeasons)] {
			offered[s.Number] = true
		}
		for _, raw := range values {
			n, err := strconv.Atoi(raw)
			if err != nil || !offered[n] {
				continue
			}
			if !slices.Contains(nr.Seasons, n) {
				nr.Seasons = append(nr.Seasons, n)
			}
		}
		slices.Sort(nr.Seasons)
		if len(nr.Seasons) == 0 {
			return f.answer(ctx, in, core.Message{Content: "Pick at least one season from the list."})
		}
	}
	got, err := f.d.Silo.CreateRequest(ctx, v, nr)
	if err != nil {
		return f.fail(ctx, in, err)
	}
	name := got.Name
	if name == "" {
		name = r.Name
	}
	return f.answer(ctx, in, core.Message{
		Content: strings.TrimSpace("Requested **" + name + "**. " + core.Clean(got.Label)),
		Rows:    [][]core.Button{{requestsButton()}},
	})
}
