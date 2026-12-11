// Package coretest holds in-memory fakes of the core ports for tests of other
// packages. Every fake is safe for concurrent use and touches no network or
// disk.
package coretest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sort"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
)

var (
	_ core.Store = (*FakeStore)(nil)

	_ core.Events  = (*FakeEvents)(nil)
	_ core.Discord = (*FakeDiscord)(nil)

	_ core.Identity  = (*FakeIdentity)(nil)
	_ core.SiloAdmin = (*FakeSiloAdmin)(nil)
)

// Call is one recorded method call with its arguments (ctx left out).
type Call struct {
	Method string
	Args   []any
}

// Recorder records calls in order and holds one settable error per method.
// It is embedded in every fake.
type Recorder struct {
	mu    sync.Mutex
	calls []Call
	errs  map[string]error
}

// SetErr makes method (for example "Send") return err until cleared with nil.
func (r *Recorder) SetErr(method string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.errs == nil {
		r.errs = make(map[string]error)
	}
	if err == nil {
		delete(r.errs, method)
		return
	}
	r.errs[method] = err
}

// Calls returns a copy of every call so far, in order.
func (r *Recorder) Calls() []Call {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Call(nil), r.calls...)
}

// CallsTo returns the calls to one method, in order.
func (r *Recorder) CallsTo(method string) []Call {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Call
	for _, c := range r.calls {
		if c.Method == method {
			out = append(out, c)
		}
	}
	return out
}

// ResetCalls forgets the recorded calls (errors stay set).
func (r *Recorder) ResetCalls() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = nil
}

// record must be called with r.mu held.
func (r *Recorder) record(method string, args ...any) error {
	r.calls = append(r.calls, Call{Method: method, Args: args})
	return r.errs[method]
}

// Eventually polls cond every millisecond for up to two seconds and fails
// the test when it never turns true.
func Eventually(t testing.TB, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// ---- Store ----

// FakeStore is a map-backed core.Store. Values go through JSON both ways, so
// a type that does not round-trip fails here as it would on disk.
// Methods recorded: "Load", "Save".
type FakeStore struct {
	Recorder
	docs map[string][]byte
}

func NewFakeStore() *FakeStore { return &FakeStore{docs: make(map[string][]byte)} }

func (s *FakeStore) Load(name string, v any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.record("Load", name); err != nil {
		return err
	}
	data, ok := s.docs[name]
	if !ok {
		return nil
	}
	return json.Unmarshal(data, v)
}

func (s *FakeStore) Save(name string, v any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.record("Save", name); err != nil {
		return err
	}
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.docs[name] = data
	return nil
}

// Raw returns the stored JSON for name.
func (s *FakeStore) Raw(name string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok := s.docs[name]
	return append([]byte(nil), data...), ok
}

// SetRaw stores raw bytes for name, valid JSON or not.
func (s *FakeStore) SetRaw(name string, data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.docs[name] = append([]byte(nil), data...)
}

// ---- Events ----

// FakeEvents is a core.Events the test feeds with Emit.
type FakeEvents struct {
	mu     sync.Mutex
	subs   map[string]chan core.Event
	closed bool
}

func NewFakeEvents() *FakeEvents { return &FakeEvents{subs: make(map[string]chan core.Event)} }

// Subscribe returns the channel for name (buffer 64); the same name gets the
// same channel.
func (f *FakeEvents) Subscribe(name string) <-chan core.Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	if ch, ok := f.subs[name]; ok {
		return ch
	}
	ch := make(chan core.Event, 64)
	if f.closed {
		close(ch)
	}
	f.subs[name] = ch
	return ch
}

// Emit hands e to every subscriber without blocking and returns how many
// took it (a full subscriber drops it).
func (f *FakeEvents) Emit(e core.Event) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return 0
	}
	n := 0
	for _, ch := range f.subs {
		select {
		case ch <- e:
			n++
		default:
		}
	}
	return n
}

// Subscribers returns the subscribed names, sorted.
func (f *FakeEvents) Subscribers() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.subs))
	for name := range f.subs {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// Close closes every subscriber channel. Safe to call twice.
func (f *FakeEvents) Close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return
	}
	f.closed = true
	for _, ch := range f.subs {
		close(ch)
	}
}

// ---- Discord ----

// FakeDiscord records every call in order. Method names are the interface
// method names ("Open", "Close", "Send", "Edit", "Delete", "Pin", "DM",
// "AddRole", "RemoveRole", "Respond", "Defer", "FollowUp", "Update"); Args
// are the arguments after ctx. Send returns "1", "2", ...
type FakeDiscord struct {
	Recorder
	nextID int
	cmds   []core.Command
	router core.InteractionHandler
	open   bool
}

func NewFakeDiscord() *FakeDiscord { return &FakeDiscord{} }

func (d *FakeDiscord) call(method string, args ...any) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.record(method, args...)
}

func (d *FakeDiscord) Open(ctx context.Context, cmds []core.Command, router core.InteractionHandler) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.record("Open", cmds, router); err != nil {
		return err
	}
	d.cmds, d.router, d.open = append([]core.Command(nil), cmds...), router, true
	return nil
}

func (d *FakeDiscord) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.open = false
	return d.record("Close")
}

// IsOpen reports whether Open succeeded and Close has not been called since.
func (d *FakeDiscord) IsOpen() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.open
}

// Commands returns the commands passed to the last successful Open.
func (d *FakeDiscord) Commands() []core.Command {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]core.Command(nil), d.cmds...)
}

// Press delivers a component interaction to the router given to Open.
func (d *FakeDiscord) Press(ctx context.Context, in *core.Interaction) error {
	d.mu.Lock()
	router := d.router
	d.mu.Unlock()
	if router == nil {
		return errors.New("coretest: Discord was not opened with a router")
	}
	return router(ctx, in)
}

// Invoke runs the handler of the registered slash command named by
// in.Command ("name" or "parent sub").
func (d *FakeDiscord) Invoke(ctx context.Context, in *core.Interaction) error {
	for _, c := range d.Commands() {
		if c.Name == in.Command && c.Handle != nil {
			return c.Handle(ctx, in)
		}
		for _, s := range c.Sub {
			if c.Name+" "+s.Name == in.Command && s.Handle != nil {
				return s.Handle(ctx, in)
			}
		}
	}
	return errors.New("coretest: no command " + strconv.Quote(in.Command))
}

func (d *FakeDiscord) Send(ctx context.Context, channelID string, m core.Message) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.record("Send", channelID, m); err != nil {
		return "", err
	}
	d.nextID++
	return strconv.Itoa(d.nextID), nil
}

func (d *FakeDiscord) Edit(ctx context.Context, channelID, messageID string, m core.Message) error {
	return d.call("Edit", channelID, messageID, m)
}

func (d *FakeDiscord) Delete(ctx context.Context, channelID, messageID string) error {
	return d.call("Delete", channelID, messageID)
}

func (d *FakeDiscord) Pin(ctx context.Context, channelID, messageID string) error {
	return d.call("Pin", channelID, messageID)
}

func (d *FakeDiscord) DM(ctx context.Context, userID string, m core.Message) error {
	return d.call("DM", userID, m)
}

func (d *FakeDiscord) AddRole(ctx context.Context, userID, roleID string) error {
	return d.call("AddRole", userID, roleID)
}

func (d *FakeDiscord) RemoveRole(ctx context.Context, userID, roleID string) error {
	return d.call("RemoveRole", userID, roleID)
}

func (d *FakeDiscord) Respond(ctx context.Context, in *core.Interaction, m core.Message, ephemeral bool) error {
	return d.call("Respond", in, m, ephemeral)
}

func (d *FakeDiscord) Defer(ctx context.Context, in *core.Interaction, ephemeral bool) error {
	return d.call("Defer", in, ephemeral)
}

func (d *FakeDiscord) FollowUp(ctx context.Context, in *core.Interaction, m core.Message, ephemeral bool) error {
	return d.call("FollowUp", in, m, ephemeral)
}

func (d *FakeDiscord) DeferUpdate(ctx context.Context, in *core.Interaction) error {
	return d.call("DeferUpdate", in)
}

func (d *FakeDiscord) Update(ctx context.Context, in *core.Interaction, m core.Message) error {
	return d.call("Update", in, m)
}

// ---- Identity ----

// FakeIdentity is a core.Identity whose Discord links the test sets.
// Methods recorded: "DiscordLinks".
type FakeIdentity struct {
	Recorder
	links map[string]string
}

func NewFakeIdentity() *FakeIdentity { return &FakeIdentity{links: make(map[string]string)} }

// Link connects a Discord id to an authentik user uuid.
func (f *FakeIdentity) Link(discordID, uuid string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.links[discordID] = uuid
}

// Unlink removes the Discord connection of discordID.
func (f *FakeIdentity) Unlink(discordID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.links, discordID)
}

// DiscordLinks returns a copy of the links.
func (f *FakeIdentity) DiscordLinks(ctx context.Context) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record("DiscordLinks"); err != nil {
		return nil, err
	}
	out := make(map[string]string, len(f.links))
	for k, v := range f.links {
		out[k] = v
	}
	return out, nil
}

// ---- SiloAdmin ----

// FakeSiloAdmin is a core.SiloAdmin holding accounts, requests and API keys
// in memory. CreateRequestsKey makes keys "key-1", "key-2", ... labelled
// FakeBotLabel, with the secret FakeSecret(id). DeleteKey of a missing key
// is not an error (the adapter treats 404 as done). Methods recorded:
// "Accounts", "AllRequests", "CreateRequestsKey" (userID), "KeysOf"
// (userID), "DeleteKey" (id).
type FakeSiloAdmin struct {
	Recorder
	accounts []core.Account
	requests []core.Request
	keys     []core.BotKey
	next     int
}

// FakeBotLabel is the label the real adapter gives the keys it makes.
const FakeBotLabel = "NotCinema Discord bot"

// FakeSecret is the secret FakeSiloAdmin hands out for key id.
func FakeSecret(id string) string { return "fake-secret-for-" + id }

func NewFakeSiloAdmin() *FakeSiloAdmin { return &FakeSiloAdmin{} }

// SetAccount adds a, or replaces the account with the same SiloUserID.
func (f *FakeSiloAdmin) SetAccount(a core.Account) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.accounts {
		if f.accounts[i].SiloUserID == a.SiloUserID {
			f.accounts[i] = a
			return
		}
	}
	f.accounts = append(f.accounts, a)
}

// RemoveAccount drops the account with this id (its keys stay).
func (f *FakeSiloAdmin) RemoveAccount(userID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []core.Account
	for _, a := range f.accounts {
		if a.SiloUserID != userID {
			out = append(out, a)
		}
	}
	f.accounts = out
}

// SetRequests replaces the requests AllRequests returns.
func (f *FakeSiloAdmin) SetRequests(rs []core.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append([]core.Request(nil), rs...)
}

// AddKey adds a key made some other way (a person's own key, or one a
// crashed bot left behind).
func (f *FakeSiloAdmin) AddKey(k core.BotKey) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, k)
}

// RevokeKey removes key id the way an admin does in Silo's own UI, without
// recording a DeleteKey call.
func (f *FakeSiloAdmin) RevokeKey(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []core.BotKey
	for _, k := range f.keys {
		if k.ID != id {
			out = append(out, k)
		}
	}
	f.keys = out
}

// Relabel changes the label of key id.
func (f *FakeSiloAdmin) Relabel(id, label string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.keys {
		if f.keys[i].ID == id {
			f.keys[i].Label = label
		}
	}
}

// Keys returns the live keys of userID (every key when userID is empty).
func (f *FakeSiloAdmin) Keys(userID string) []core.BotKey {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.keysOf(userID)
}

// keysOf must be called with f.mu held.
func (f *FakeSiloAdmin) keysOf(userID string) []core.BotKey {
	var out []core.BotKey
	for _, k := range f.keys {
		if userID == "" || k.UserID == userID {
			out = append(out, k)
		}
	}
	return out
}

func (f *FakeSiloAdmin) Accounts(ctx context.Context) ([]core.Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record("Accounts"); err != nil {
		return nil, err
	}
	return append([]core.Account(nil), f.accounts...), nil
}

func (f *FakeSiloAdmin) AllRequests(ctx context.Context) ([]core.Request, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record("AllRequests"); err != nil {
		return nil, err
	}
	return append([]core.Request(nil), f.requests...), nil
}

func (f *FakeSiloAdmin) CreateRequestsKey(ctx context.Context, userID string) (core.BotKey, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record("CreateRequestsKey", userID); err != nil {
		return core.BotKey{}, "", err
	}
	f.next++
	k := core.BotKey{ID: "key-" + strconv.Itoa(f.next), UserID: userID, Label: FakeBotLabel}
	f.keys = append(f.keys, k)
	return k, FakeSecret(k.ID), nil
}

func (f *FakeSiloAdmin) KeysOf(ctx context.Context, userID string) ([]core.BotKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record("KeysOf", userID); err != nil {
		return nil, err
	}
	return f.keysOf(userID), nil
}

func (f *FakeSiloAdmin) DeleteKey(ctx context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record("DeleteKey", id); err != nil {
		return err
	}
	var out []core.BotKey
	for _, k := range f.keys {
		if k.ID != id {
			out = append(out, k)
		}
	}
	f.keys = out
	return nil
}

// ---- Deps ----

// Now is the fixed time NewDeps hands out.
var Now = time.Date(2026, time.January, 2, 15, 4, 5, 0, time.UTC)

// Fakes are the handles behind a Deps from NewDeps.
type Fakes struct {
	Store  *FakeStore
	Events *FakeEvents
	DC     *FakeDiscord
}

// NewDeps returns a core.Deps wired to fresh fakes, with a filled-in Config,
// a fixed Now and a logger that discards everything. The ports with no fake
// yet (Silo, Calendar, People, Prefs, Staff) are nil: a test that needs one
// sets it on the returned Deps (it is a value).
func NewDeps(t testing.TB) (core.Deps, *Fakes) {
	t.Helper()
	f := &Fakes{
		Store:  NewFakeStore(),
		Events: NewFakeEvents(),
		DC:     NewFakeDiscord(),
	}
	t.Cleanup(f.Events.Close)
	return core.Deps{
		Cfg: core.Config{
			BotToken:         "test-bot-token",
			GuildID:          "100000000000000001",
			DashboardChannel: "100000000000000002",
			AnnounceChannel:  "100000000000000003",
			StaffChannel:     "100000000000000004",
			SiloURL:          "http://silo.invalid",
			AuthentikURL:     "http://authentik.invalid",
			HolyArrsURL:      "http://holyarrs.invalid",
			DataDir:          "/nonexistent/coretest",
		},
		DC:     f.DC,
		Store:  f.Store,
		Events: f.Events,
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:    func() time.Time { return Now },
	}, f
}
