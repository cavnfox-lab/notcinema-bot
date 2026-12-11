package people

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
	"github.com/cavnfox-lab/notcinema-bot/internal/coretest"
)

const staffCh = "staff-channel"

var t0 = time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)

var (
	alice = core.Account{SiloUserID: "u-alice", Username: "alice", ProfileID: "p-alice", Subject: "uuid-alice", Enabled: true}
	bob   = core.Account{SiloUserID: "u-bob", Username: "bob", ProfileID: "p-bob", Subject: "uuid-bob", Admin: true, Enabled: true}
	carol = core.Account{SiloUserID: "u-carol", Username: "carol", ProfileID: "p-carol", Subject: "uuid-carol", Enabled: true}
)

// clock is the injected now; tests move it by hand.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// syncBuf is a log sink safe for the goroutines a test starts.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type rig struct {
	id    *coretest.FakeIdentity
	silo  *coretest.FakeSiloAdmin
	st    *coretest.FakeStore
	dc    *coretest.FakeDiscord
	clock *clock
	logs  *syncBuf
	book  *Book
}

// newRig links three people: alice (ordinary account), bob (admin account)
// and carol (linked, never signed in to Silo).
func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{
		id:    coretest.NewFakeIdentity(),
		silo:  coretest.NewFakeSiloAdmin(),
		st:    coretest.NewFakeStore(),
		dc:    coretest.NewFakeDiscord(),
		clock: &clock{t: t0},
		logs:  &syncBuf{},
	}
	r.id.Link("d-alice", "uuid-alice")
	r.id.Link("d-bob", "uuid-bob")
	r.id.Link("d-carol", "uuid-carol")
	r.silo.SetAccount(alice)
	r.silo.SetAccount(bob)
	r.book = r.newBook()
	return r
}

// newBook is a fresh Book on the same fakes and store, as after a restart.
func (r *rig) newBook() *Book {
	log := slog.New(slog.NewTextHandler(r.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return New(r.id, r.silo, r.st, NewStaff(r.dc, staffCh, r.clock.Now), log, r.clock.Now)
}

// posts returns the staff channel messages in order.
func (r *rig) posts(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, c := range r.dc.CallsTo("Send") {
		if c.Args[0] != staffCh {
			t.Fatalf("message sent to %v, not the staff channel", c.Args[0])
		}
		out = append(out, c.Args[1].(core.Message).Content)
	}
	return out
}

func (r *rig) wantPosts(t *testing.T, want ...string) {
	t.Helper()
	if got := r.posts(t); !slices.Equal(got, want) {
		t.Fatalf("staff posts:\n got %q\nwant %q", got, want)
	}
}

func (r *rig) count(method string) int { return len(r.silo.CallsTo(method)) }

func (r *rig) deleted() []string {
	var out []string
	for _, c := range r.silo.CallsTo("DeleteKey") {
		out = append(out, c.Args[0].(string))
	}
	return out
}

func (r *rig) keysDoc(t *testing.T) string {
	t.Helper()
	raw, _ := r.st.Raw("keys")
	return string(raw)
}

// personError reports whether err is one of the replies a person can act on.
func personError(err error) bool {
	return errors.Is(err, core.ErrNotLinked) || errors.Is(err, core.ErrNoSiloAccount) || errors.Is(err, core.ErrAdminAccount)
}

func TestResolve_NotLinked(t *testing.T) {
	r := newRig(t)
	p, v, err := r.book.Resolve(context.Background(), "d-stranger")
	if !errors.Is(err, core.ErrNotLinked) {
		t.Fatalf("err = %v, want ErrNotLinked", err)
	}
	if p != (core.Person{}) || v != (core.Viewer{}) {
		t.Fatalf("got a person or viewer with the error: %+v", p)
	}
	if r.count("KeysOf")+r.count("CreateRequestsKey") != 0 {
		t.Fatal("a key call for someone not linked")
	}
	r.wantPosts(t)
}

func TestResolve_NoSiloAccount(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	// Linked in authentik, never signed in to Silo.
	if _, _, err := r.book.Resolve(ctx, "d-carol"); !errors.Is(err, core.ErrNoSiloAccount) {
		t.Fatalf("never signed in: err = %v, want ErrNoSiloAccount", err)
	}
	// A disabled account counts as none.
	dave := core.Account{SiloUserID: "u-dave", Username: "dave", ProfileID: "p-dave", Subject: "uuid-dave"}
	r.silo.SetAccount(dave)
	r.id.Link("d-dave", "uuid-dave")
	r.clock.Add(31 * time.Second)
	if _, _, err := r.book.Resolve(ctx, "d-dave"); !errors.Is(err, core.ErrNoSiloAccount) {
		t.Fatalf("disabled: err = %v, want ErrNoSiloAccount", err)
	}
	// The subject matches case-insensitively.
	eve := core.Account{SiloUserID: "u-eve", Username: "eve", ProfileID: "p-eve", Subject: "UUID-EVE", Enabled: true}
	r.silo.SetAccount(eve)
	r.id.Link("d-eve", "uuid-eve")
	r.clock.Add(31 * time.Second)
	if p, _, err := r.book.Resolve(ctx, "d-eve"); err != nil || p.Name != "eve" {
		t.Fatalf("upper-case subject: %+v, %v", p, err)
	}
	if n := r.count("CreateRequestsKey"); n != 1 {
		t.Fatalf("CreateRequestsKey calls = %d, want 1 (eve only)", n)
	}
	r.wantPosts(t, "Made a Discord key for eve.")
}

func TestResolve_MissRefreshesAtMostEvery30s(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	links := func() int { return len(r.id.CallsTo("DiscordLinks")) }

	if _, _, err := r.book.Resolve(ctx, "d-carol"); !errors.Is(err, core.ErrNoSiloAccount) {
		t.Fatalf("err = %v", err)
	}
	// carol signs in to Silo; a retry inside 30 s answers from the cache.
	r.silo.SetAccount(carol)
	r.clock.Add(29 * time.Second)
	if _, _, err := r.book.Resolve(ctx, "d-carol"); !errors.Is(err, core.ErrNoSiloAccount) {
		t.Fatalf("inside 30 s: err = %v", err)
	}
	if n := links(); n != 1 {
		t.Fatalf("refreshes inside 30 s = %d, want 1", n)
	}
	r.clock.Add(2 * time.Second)
	p, v, err := r.book.Resolve(ctx, "d-carol")
	if err != nil || p.Name != "carol" || v.ProfileID != "p-carol" {
		t.Fatalf("after 30 s: %+v, %v", p, err)
	}
	if n := links(); n != 2 {
		t.Fatalf("refreshes = %d, want 2", n)
	}
	// A hit needs no refresh at all.
	r.clock.Add(time.Minute * 4)
	if _, _, err := r.book.Resolve(ctx, "d-carol"); err != nil {
		t.Fatal(err)
	}
	if n := links(); n != 2 {
		t.Fatalf("a hit refreshed: %d", n)
	}
}

func TestResolve_AdminRefused(t *testing.T) {
	r := newRig(t)
	if _, _, err := r.book.Resolve(context.Background(), "d-bob"); !errors.Is(err, core.ErrAdminAccount) {
		t.Fatalf("err = %v, want ErrAdminAccount", err)
	}
	if r.count("KeysOf")+r.count("CreateRequestsKey")+r.count("DeleteKey") != 0 {
		t.Fatalf("key calls for an admin account: %v", r.silo.Calls())
	}
	if len(r.st.CallsTo("Save")) != 0 {
		t.Fatal("the key book was written for an admin")
	}
	r.wantPosts(t)
}

func TestResolve_RechecksBeforeMaking(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	// The cache says alice is an ordinary account...
	if _, ok := r.book.ByUser("u-alice"); ok {
		t.Fatal("cache filled too early")
	}
	if err := r.book.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	// ...then she becomes an admin and uses the bot for the first time
	// before the next scheduled refresh.
	promoted := alice
	promoted.Admin = true
	r.silo.SetAccount(promoted)
	r.clock.Add(time.Minute)
	if _, _, err := r.book.Resolve(ctx, "d-alice"); !errors.Is(err, core.ErrAdminAccount) {
		t.Fatalf("err = %v, want ErrAdminAccount from the fresh read", err)
	}
	if r.count("KeysOf")+r.count("CreateRequestsKey") != 0 {
		t.Fatal("key calls for an account that is now an admin")
	}
	r.wantPosts(t)
}

func TestResolve_FreshAdminCheckBeforeMint(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if err := r.book.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	// Seconds later, well inside the 30 s throttle, alice is promoted. The
	// cache still says ordinary; the read right before making a key does not.
	promoted := alice
	promoted.Admin = true
	r.silo.SetAccount(promoted)
	r.clock.Add(5 * time.Second)
	if _, _, err := r.book.Resolve(ctx, "d-alice"); !errors.Is(err, core.ErrAdminAccount) {
		t.Fatalf("err = %v, want ErrAdminAccount", err)
	}
	if r.count("KeysOf")+r.count("CreateRequestsKey") != 0 {
		t.Fatal("key calls for an account that is an admin now")
	}
	if n := len(r.id.CallsTo("DiscordLinks")); n != 1 {
		t.Fatalf("lookups refreshed past the throttle: %d", n)
	}
	r.wantPosts(t)

	// Disabled or re-linked to another identity since the cache: no key either.
	for _, tc := range []struct {
		name string
		acc  core.Account
		want error
	}{
		{"disabled", core.Account{SiloUserID: "u-alice", Username: "alice", ProfileID: "p-alice", Subject: "uuid-alice"}, core.ErrNoSiloAccount},
		{"other subject", core.Account{SiloUserID: "u-alice", Username: "alice", ProfileID: "p-alice", Subject: "uuid-someone", Enabled: true}, core.ErrUnavailable},
	} {
		r.silo.SetAccount(tc.acc)
		if _, _, err := r.book.Resolve(ctx, "d-alice"); !errors.Is(err, tc.want) {
			t.Fatalf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
	r.silo.RemoveAccount("u-alice")
	if _, _, err := r.book.Resolve(ctx, "d-alice"); !errors.Is(err, core.ErrNoSiloAccount) {
		t.Fatalf("gone: err = %v", err)
	}
	// The fresh read failing is a generic failure, not a key.
	r.silo.SetAccount(alice)
	r.silo.SetErr("Accounts", core.ErrUnavailable)
	if _, _, err := r.book.Resolve(ctx, "d-alice"); err == nil || personError(err) {
		t.Fatalf("fresh read down: err = %v", err)
	}
	if n := r.count("CreateRequestsKey"); n != 0 {
		t.Fatalf("CreateRequestsKey = %d", n)
	}
	// Back to ordinary: the key is made.
	r.silo.SetErr("Accounts", nil)
	if _, v, err := r.book.Resolve(ctx, "d-alice"); err != nil || v.Key == "" {
		t.Fatalf("ordinary again: %v", err)
	}
}

func TestResolve_NoPrimaryProfileMakesNoKey(t *testing.T) {
	r := newRig(t)
	bare := alice
	bare.ProfileID = ""
	r.silo.SetAccount(bare)
	_, _, err := r.book.Resolve(context.Background(), "d-alice")
	if err == nil || personError(err) || !errors.Is(err, core.ErrUnavailable) {
		t.Fatalf("err = %v, want a generic failure", err)
	}
	if r.count("KeysOf")+r.count("CreateRequestsKey") != 0 {
		t.Fatal("key calls for an account with no profile to act as")
	}
	if p := r.posts(t); len(p) != 1 || !strings.HasPrefix(p[0], "Discord keys is failing: ") {
		t.Fatalf("posts = %q", p)
	}
}

func TestResolve_MintsOnceAndReuses(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	p1, v1, err := r.book.Resolve(ctx, "d-alice")
	if err != nil {
		t.Fatal(err)
	}
	p2, v2, err := r.book.Resolve(ctx, "d-alice")
	if err != nil {
		t.Fatal(err)
	}
	want := core.Person{DiscordID: "d-alice", AuthentikUUID: "uuid-alice", SiloUserID: "u-alice", SiloProfileID: "p-alice", Name: "alice"}
	if p1 != want || p2 != want {
		t.Fatalf("person = %+v / %+v, want %+v", p1, p2, want)
	}
	if v1 != v2 || v1.Key != coretest.FakeSecret("key-1") || v1.ProfileID != "p-alice" {
		t.Fatal("the viewer is not the one key made, bound to the primary profile")
	}
	if c := r.silo.CallsTo("CreateRequestsKey"); len(c) != 1 || c[0].Args[0] != "u-alice" {
		t.Fatalf("CreateRequestsKey calls = %v", c)
	}
	r.wantPosts(t, "Made a Discord key for alice.")
	if doc := r.keysDoc(t); !strings.Contains(doc, `"u-alice"`) || !strings.Contains(doc, `"key_id":"key-1"`) {
		t.Fatalf("keys.json = %s", doc)
	}

	// After a restart the stored key is used again.
	_, v3, err := r.newBook().Resolve(ctx, "d-alice")
	if err != nil || v3 != v1 {
		t.Fatalf("after restart: err %v, same key %v", err, v3 == v1)
	}
	if n := r.count("CreateRequestsKey"); n != 1 {
		t.Fatalf("CreateRequestsKey after restart = %d", n)
	}
	r.wantPosts(t, "Made a Discord key for alice.")
}

func TestResolve_ConcurrentFirstUseMintsOnce(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	const n = 16
	keys := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, v, err := r.book.Resolve(ctx, "d-alice")
			keys[i], errs[i] = v.Key, err
		}()
	}
	wg.Wait()
	for i := range n {
		if errs[i] != nil || keys[i] != keys[0] {
			t.Fatalf("call %d: err %v, same key %v", i, errs[i], keys[i] == keys[0])
		}
	}
	if c := r.count("CreateRequestsKey"); c != 1 {
		t.Fatalf("CreateRequestsKey calls = %d, want 1", c)
	}
	r.wantPosts(t, "Made a Discord key for alice.")
}

func TestResolve_DeletesOrphanBotKeysFirst(t *testing.T) {
	r := newRig(t)
	r.silo.AddKey(core.BotKey{ID: "stray", UserID: "u-alice", Label: "NotCinema Discord bot"})
	r.silo.AddKey(core.BotKey{ID: "phone", UserID: "u-alice", Label: "Phone"})
	r.silo.AddKey(core.BotKey{ID: "near", UserID: "u-alice", Label: "NotCinema Discord bot (old)"})
	r.silo.AddKey(core.BotKey{ID: "lower", UserID: "u-alice", Label: "notcinema discord bot"})
	if _, _, err := r.book.Resolve(context.Background(), "d-alice"); err != nil {
		t.Fatal(err)
	}
	if got := r.deleted(); !slices.Equal(got, []string{"stray"}) {
		t.Fatalf("deleted %v, want only the stray bot key", got)
	}
	var order []string
	for _, c := range r.silo.Calls() {
		if c.Method == "DeleteKey" || c.Method == "CreateRequestsKey" {
			order = append(order, c.Method)
		}
	}
	if !slices.Equal(order, []string{"DeleteKey", "CreateRequestsKey"}) {
		t.Fatalf("order = %v, want the stray deleted before the new key", order)
	}
	var left []string
	for _, k := range r.silo.Keys("u-alice") {
		left = append(left, k.ID)
	}
	if !slices.Equal(left, []string{"phone", "near", "lower", "key-1"}) {
		t.Fatalf("keys left = %v", left)
	}
	r.wantPosts(t, "Removed the Discord key for alice (left over).", "Made a Discord key for alice.")
}

func TestResolve_OrphanDeleteFailsMakesNoKey(t *testing.T) {
	r := newRig(t)
	r.silo.AddKey(core.BotKey{ID: "stray", UserID: "u-alice", Label: "NotCinema Discord bot"})
	r.silo.SetErr("DeleteKey", fmt.Errorf("silo delete key: %w (status 502)", core.ErrUnavailable))
	_, _, err := r.book.Resolve(context.Background(), "d-alice")
	if err == nil || personError(err) {
		t.Fatalf("err = %v, want a generic failure", err)
	}
	if n := r.count("CreateRequestsKey"); n != 0 {
		t.Fatal("made a key while a stray one could not be deleted")
	}
	if p := r.posts(t); len(p) != 1 || !strings.HasPrefix(p[0], "Discord keys is failing: ") {
		t.Fatalf("posts = %q", p)
	}
}

func TestResolve_KeyErrorsAreGeneric(t *testing.T) {
	r := newRig(t)
	// Even a refusal-shaped error from the admin API must not reach a person.
	r.silo.SetErr("CreateRequestsKey", core.Refused{Message: "admin-only wording"})
	_, v, err := r.book.Resolve(context.Background(), "d-alice")
	var ref core.Refused
	if err == nil || personError(err) || errors.As(err, &ref) || !errors.Is(err, core.ErrUnavailable) {
		t.Fatalf("err = %v, want an opaque unavailable error", err)
	}
	if v != (core.Viewer{}) || r.keysDoc(t) != "" {
		t.Fatal("a failed create left a key behind")
	}
	if p := r.posts(t); len(p) != 1 || !strings.HasPrefix(p[0], "Discord keys is failing: ") {
		t.Fatalf("posts = %q", p)
	}
}

func TestResolve_SaveFailsRollsBack(t *testing.T) {
	r := newRig(t)
	r.st.SetErr("Save", errors.New("disk full"))
	_, v, err := r.book.Resolve(context.Background(), "d-alice")
	if err == nil || personError(err) {
		t.Fatalf("err = %v, want a generic failure", err)
	}
	if v != (core.Viewer{}) {
		t.Fatal("handed out a key that is not on disk")
	}
	if got := r.deleted(); !slices.Equal(got, []string{"key-1"}) {
		t.Fatalf("deleted %v, want the unsaved key-1", got)
	}
	if left := r.silo.Keys("u-alice"); len(left) != 0 {
		t.Fatalf("keys left in Silo: %v", left)
	}
	posts := r.posts(t)
	if len(posts) != 3 || posts[0] != "Made a Discord key for alice." ||
		posts[1] != "Removed the Discord key for alice (could not save it)." ||
		!strings.HasPrefix(posts[2], "Discord keys is failing: ") {
		t.Fatalf("posts = %q", posts)
	}
	// The disk recovers: the next try works and uses a fresh key.
	r.st.SetErr("Save", nil)
	_, v, err = r.book.Resolve(context.Background(), "d-alice")
	if err != nil || v.Key != coretest.FakeSecret("key-2") {
		t.Fatalf("after recovery: %v", err)
	}
}

func TestResolve_KeyBookUnreadable(t *testing.T) {
	r := newRig(t)
	r.st.SetRaw("keys", []byte("{not json"))
	_, _, err := r.book.Resolve(context.Background(), "d-alice")
	if err == nil || personError(err) {
		t.Fatalf("err = %v, want a generic failure", err)
	}
	if r.count("CreateRequestsKey") != 0 || len(r.st.CallsTo("Save")) != 0 {
		t.Fatal("made or saved keys without being able to read the key book")
	}
	if raw, _ := r.st.Raw("keys"); string(raw) != "{not json" {
		t.Fatal("the unreadable key book was overwritten")
	}
	if p := r.posts(t); len(p) != 1 || !strings.HasPrefix(p[0], "Discord keys is failing: ") {
		t.Fatalf("posts = %q", p)
	}
}

func TestResolve_DependencyDownPostsOncePerHour(t *testing.T) {
	for _, tc := range []struct {
		name, source string
		fail         func(r *rig, err error)
	}{
		{"authentik", "authentik", func(r *rig, err error) { r.id.SetErr("DiscordLinks", err) }},
		{"Silo", "Silo", func(r *rig, err error) { r.silo.SetErr("Accounts", err) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			ctx := context.Background()
			down := fmt.Errorf("%s read: %w (status 502)", tc.name, core.ErrUnavailable)
			tc.fail(r, down)
			for i := range 5 {
				_, _, err := r.book.Resolve(ctx, "d-alice")
				if err == nil || personError(err) || !errors.Is(err, core.ErrUnavailable) {
					t.Fatalf("try %d: err = %v, want unavailable", i, err)
				}
				r.clock.Add(31 * time.Second)
			}
			if n := len(r.id.CallsTo("DiscordLinks")); n != 5 {
				t.Fatalf("refresh tries = %d, want 5 (one per 30 s)", n)
			}
			p := r.posts(t)
			if len(p) != 1 || !strings.HasPrefix(p[0], tc.source+" is failing: ") {
				t.Fatalf("posts = %q, want one %s problem", p, tc.source)
			}
			tc.fail(r, nil)
			if _, _, err := r.book.Resolve(ctx, "d-alice"); err != nil {
				t.Fatalf("after recovery: %v", err)
			}
		})
	}
}

func TestResolve_CachedPersonWorksWhileDown(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	_, v1, err := r.book.Resolve(ctx, "d-alice")
	if err != nil {
		t.Fatal(err)
	}
	r.id.SetErr("DiscordLinks", core.ErrUnavailable)
	r.clock.Add(time.Minute)
	if _, v2, err := r.book.Resolve(ctx, "d-alice"); err != nil || v2 != v1 {
		t.Fatalf("cached person while authentik is down: %v", err)
	}
	// Someone who just linked is not in the cache: while the read fails
	// they get the generic failure, not "connect Discord".
	r.id.Link("d-newcomer", "uuid-alice")
	if _, _, err := r.book.Resolve(ctx, "d-newcomer"); err == nil || personError(err) || !errors.Is(err, core.ErrUnavailable) {
		t.Fatalf("miss while down: err = %v, want unavailable", err)
	}
	if err := r.book.Forget(ctx, "d-newcomer"); err == nil {
		t.Fatal("Forget on a miss while down claimed success")
	}
}

func TestReconcile_UnlinkedKeyDeleted(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if _, _, err := r.book.Resolve(ctx, "d-alice"); err != nil {
		t.Fatal(err)
	}
	r.id.Unlink("d-alice")
	r.clock.Add(time.Minute)
	if err := r.book.reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if got := r.deleted(); !slices.Equal(got, []string{"key-1"}) {
		t.Fatalf("deleted %v", got)
	}
	if left := r.silo.Keys("u-alice"); len(left) != 0 {
		t.Fatalf("keys left in Silo: %v", left)
	}
	if doc := r.keysDoc(t); strings.Contains(doc, "u-alice") {
		t.Fatalf("keys.json still holds alice: %s", doc)
	}
	r.wantPosts(t, "Made a Discord key for alice.", "Removed the Discord key for alice (Discord removed).")
	if _, _, err := r.book.Resolve(ctx, "d-alice"); !errors.Is(err, core.ErrNotLinked) {
		t.Fatalf("next Resolve: err = %v, want ErrNotLinked", err)
	}
}

func TestReconcile_BecameAdmin(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if _, _, err := r.book.Resolve(ctx, "d-alice"); err != nil {
		t.Fatal(err)
	}
	promoted := alice
	promoted.Admin = true
	r.silo.SetAccount(promoted)
	r.clock.Add(time.Minute)
	if err := r.book.reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if got := r.deleted(); !slices.Equal(got, []string{"key-1"}) {
		t.Fatalf("deleted %v", got)
	}
	r.wantPosts(t, "Made a Discord key for alice.", "Removed the Discord key for alice (now an admin).")
	if _, _, err := r.book.Resolve(ctx, "d-alice"); !errors.Is(err, core.ErrAdminAccount) {
		t.Fatalf("next Resolve: err = %v, want ErrAdminAccount", err)
	}
	if n := r.count("CreateRequestsKey"); n != 1 {
		t.Fatalf("CreateRequestsKey = %d", n)
	}
}

func TestReconcile_AccountGone(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if _, _, err := r.book.Resolve(ctx, "d-alice"); err != nil {
		t.Fatal(err)
	}
	r.silo.RemoveAccount("u-alice")
	r.clock.Add(time.Minute)
	if err := r.book.reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	r.wantPosts(t, "Made a Discord key for alice.", "Removed the Discord key for alice (account gone).")
	if doc := r.keysDoc(t); strings.Contains(doc, "u-alice") {
		t.Fatalf("keys.json still holds alice: %s", doc)
	}
}

func TestReconcile_AccountGoneSiloHasNoKeys(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if _, _, err := r.book.Resolve(ctx, "d-alice"); err != nil {
		t.Fatal(err)
	}
	// Silo answers 404 for a deleted account's keys: nothing to delete.
	r.silo.RemoveAccount("u-alice")
	r.silo.SetErr("KeysOf", fmt.Errorf("silo list keys: %w", core.ErrNotFound))
	r.clock.Add(time.Minute)
	if err := r.book.reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if got := r.deleted(); len(got) != 0 {
		t.Fatalf("deleted %v without Silo listing it as the bot's", got)
	}
	if doc := r.keysDoc(t); strings.Contains(doc, "u-alice") {
		t.Fatalf("keys.json still holds alice: %s", doc)
	}
	r.wantPosts(t, "Made a Discord key for alice.", "Removed the Discord key for alice (account gone).")
}

// R11: a key revoked in Silo's admin UI (or lost in a restore) stops being
// handed out. Reconcile drops the record without deleting anything, tells
// staff, and the next Resolve makes a fresh key.
func TestReconcile_KeyGoneFromSilo(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if _, _, err := r.book.Resolve(ctx, "d-alice"); err != nil {
		t.Fatal(err)
	}
	r.silo.RevokeKey("key-1")
	r.clock.Add(time.Minute)
	if err := r.book.reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if got := r.deleted(); len(got) != 0 {
		t.Fatalf("deleted %v: there was nothing to delete", got)
	}
	if doc := r.keysDoc(t); strings.Contains(doc, "u-alice") {
		t.Fatalf("keys.json still holds alice: %s", doc)
	}
	r.wantPosts(t, "Made a Discord key for alice.", "Removed the Discord key for alice (gone from Silo).")
	_, v, err := r.book.Resolve(ctx, "d-alice")
	if err != nil || v.Key != coretest.FakeSecret("key-2") {
		t.Fatalf("next Resolve: %v, key %v", err, v.Key == coretest.FakeSecret("key-1"))
	}
}

// Keys Silo still lists are kept, and a failed key read keeps the record.
func TestReconcile_KeyCheckKeepsListedAndUnread(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if _, _, err := r.book.Resolve(ctx, "d-alice"); err != nil {
		t.Fatal(err)
	}
	r.clock.Add(time.Minute)
	if err := r.book.reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	r.silo.RevokeKey("key-1")
	r.silo.SetErr("KeysOf", core.ErrUnavailable)
	r.clock.Add(time.Minute)
	if err := r.book.reconcile(ctx); err == nil {
		t.Fatal("a failed key read returned nil")
	}
	if doc := r.keysDoc(t); !strings.Contains(doc, `"u-alice"`) {
		t.Fatalf("dropped alice on a failed read: %s", doc)
	}
	if p := r.problems(t); len(p) != 1 || !strings.HasPrefix(p[0], "Discord keys is failing: ") {
		t.Fatalf("problems %q", p)
	}
	if got := r.deleted(); len(got) != 0 {
		t.Fatalf("deleted %v", got)
	}
}

// Every stored key gone at once (a Silo restore) is dropped in one pass:
// nothing is deleted in Silo, so the mass-removal hold does not apply.
func TestReconcile_AllKeysGoneNotHeld(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if _, _, err := r.book.Resolve(ctx, "d-alice"); err != nil {
		t.Fatal(err)
	}
	r.addPeople(t, "dave", "eve", "frank")
	for _, k := range r.silo.Keys("") {
		r.silo.RevokeKey(k.ID)
	}
	r.clock.Add(time.Minute)
	if err := r.book.reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if doc := r.keysDoc(t); strings.Contains(doc, "u-") {
		t.Fatalf("records left: %s", doc)
	}
	if got := r.deleted(); len(got) != 0 {
		t.Fatalf("deleted %v", got)
	}
}

// addPeople links ordinary accounts u-{name} to d-{name} and makes their keys.
func (r *rig) addPeople(t *testing.T, names ...string) {
	t.Helper()
	for _, n := range names {
		r.silo.SetAccount(core.Account{SiloUserID: "u-" + n, Username: n, ProfileID: "p-" + n, Subject: "uuid-" + n, Enabled: true})
		r.id.Link("d-"+n, "uuid-"+n)
		r.clock.Add(31 * time.Second) // so the miss refreshes
		if _, _, err := r.book.Resolve(context.Background(), "d-"+n); err != nil {
			t.Fatalf("Resolve(%s): %v", n, err)
		}
	}
}

// problems returns the staff posts that are not key made/removed posts.
func (r *rig) problems(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, p := range r.posts(t) {
		if !strings.HasPrefix(p, "Made a Discord key") && !strings.HasPrefix(p, "Removed the Discord key") {
			out = append(out, p)
		}
	}
	return out
}

func TestReconcile_KeepsKeysWhenReadsFail(t *testing.T) {
	for _, tc := range []struct {
		name, source string
		people       []string // linked people with keys besides alice
		breakReads   func(r *rig)
	}{
		{"authentik down", "authentik", nil, func(r *rig) { r.id.SetErr("DiscordLinks", core.ErrUnavailable) }},
		{"Silo down", "Silo", nil, func(r *rig) { r.silo.SetErr("Accounts", core.ErrUnavailable) }},
		{"Silo lists nobody", "Silo", nil, func(r *rig) { r.silo.RemoveAccount("u-alice"); r.silo.RemoveAccount("u-bob") }},
		// authentik answers 200 with no connections (lost view rights, renamed source).
		{"authentik lists nobody", "authentik", []string{"dave"}, func(r *rig) {
			for _, d := range []string{"d-bob", "d-carol", "d-dave"} {
				r.id.Unlink(d)
			}
		}},
		// A cut-short user list: three of four key holders seem gone at once.
		{"Silo lists far fewer accounts", "people", []string{"dave", "eve", "frank"}, func(r *rig) {
			for _, u := range []string{"u-dave", "u-eve"} {
				r.silo.RemoveAccount(u)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			ctx := context.Background()
			if _, _, err := r.book.Resolve(ctx, "d-alice"); err != nil {
				t.Fatal(err)
			}
			r.addPeople(t, tc.people...)
			r.id.Unlink("d-alice") // would be deleted if the reads were trusted
			tc.breakReads(r)
			r.clock.Add(time.Minute)
			if err := r.book.reconcile(ctx); err == nil {
				t.Fatal("reconcile on failed reads returned nil")
			}
			if got := r.deleted(); len(got) != 0 {
				t.Fatalf("deleted %v on failed reads", got)
			}
			doc := r.keysDoc(t)
			for _, n := range append([]string{"alice"}, tc.people...) {
				if !strings.Contains(doc, `"u-`+n+`"`) {
					t.Fatalf("dropped the stored key of %s on failed reads", n)
				}
			}
			if p := r.problems(t); len(p) != 1 || !strings.HasPrefix(p[0], tc.source+" is failing: ") {
				t.Fatalf("problems = %q, want one from %s", p, tc.source)
			}
		})
	}
}

func TestReconcile_MassRemovalNeedsTwoPasses(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if _, _, err := r.book.Resolve(ctx, "d-alice"); err != nil {
		t.Fatal(err)
	}
	r.addPeople(t, "dave", "eve", "frank") // key-1 .. key-4
	for _, u := range []string{"u-alice", "u-dave", "u-eve"} {
		r.silo.RemoveAccount(u)
	}
	r.clock.Add(time.Minute)
	if err := r.book.reconcile(ctx); err == nil {
		t.Fatal("first pass of a mass removal returned nil")
	}
	// The same reads again (no newer refresh) do not count as agreement.
	if err := r.book.reconcile(ctx); err == nil {
		t.Fatal("second pass on the same reads returned nil")
	}
	if got := r.deleted(); len(got) != 0 {
		t.Fatalf("deleted %v before two reads agreed", got)
	}
	// The next check reads the same: now they go.
	r.clock.Add(10 * time.Minute)
	if err := r.book.reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if got := r.deleted(); !slices.Equal(got, []string{"key-1", "key-2", "key-3"}) {
		t.Fatalf("deleted %v", got)
	}
	doc := r.keysDoc(t)
	if strings.Contains(doc, "u-alice") || strings.Contains(doc, "u-dave") || strings.Contains(doc, "u-eve") || !strings.Contains(doc, "u-frank") {
		t.Fatalf("keys.json = %s", doc)
	}
	var removed []string
	for _, p := range r.posts(t) {
		if strings.HasPrefix(p, "Removed") {
			removed = append(removed, p)
		}
	}
	want := []string{
		"Removed the Discord key for alice (account gone).",
		"Removed the Discord key for dave (account gone).",
		"Removed the Discord key for eve (account gone).",
	}
	if !slices.Equal(removed, want) {
		t.Fatalf("removed posts = %q", removed)
	}
	if p := r.problems(t); len(p) != 1 || !strings.HasPrefix(p[0], "people is failing: ") {
		t.Fatalf("problems = %q", p)
	}
}

func TestReconcile_MassRemovalForgottenWhenReadsRecover(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if _, _, err := r.book.Resolve(ctx, "d-alice"); err != nil {
		t.Fatal(err)
	}
	r.addPeople(t, "dave", "eve", "frank")
	gone := []string{"u-alice", "u-dave", "u-eve"}
	remove := func() {
		for _, u := range gone {
			r.silo.RemoveAccount(u)
		}
	}
	remove()
	r.clock.Add(time.Minute)
	if err := r.book.reconcile(ctx); err == nil {
		t.Fatal("mass removal not held")
	}
	// The reads recover...
	r.silo.SetAccount(alice)
	for _, n := range []string{"dave", "eve"} {
		r.silo.SetAccount(core.Account{SiloUserID: "u-" + n, Username: n, ProfileID: "p-" + n, Subject: "uuid-" + n, Enabled: true})
	}
	r.clock.Add(10 * time.Minute)
	if err := r.book.reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	// ...and break again: that is a new first pass, not the second.
	remove()
	r.clock.Add(10 * time.Minute)
	if err := r.book.reconcile(ctx); err == nil {
		t.Fatal("a broken read after a good one was treated as agreement")
	}
	if got := r.deleted(); len(got) != 0 {
		t.Fatalf("deleted %v", got)
	}
}

func TestForget_DeletesKey(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if _, _, err := r.book.Resolve(ctx, "d-alice"); err != nil {
		t.Fatal(err)
	}
	if err := r.book.Forget(ctx, "d-alice"); err != nil {
		t.Fatal(err)
	}
	if got := r.deleted(); !slices.Equal(got, []string{"key-1"}) {
		t.Fatalf("deleted %v", got)
	}
	if doc := r.keysDoc(t); strings.Contains(doc, "u-alice") {
		t.Fatalf("keys.json still holds alice: %s", doc)
	}
	r.wantPosts(t, "Made a Discord key for alice.", "Removed the Discord key for alice (asked to be forgotten).")

	// Nothing to forget: no calls, no posts, no error.
	for _, who := range []string{"d-alice", "d-stranger", "d-bob", "d-carol"} {
		if err := r.book.Forget(ctx, who); err != nil {
			t.Fatalf("Forget(%s) = %v", who, err)
		}
	}
	if n := len(r.deleted()); n != 1 {
		t.Fatalf("DeleteKey calls = %d", n)
	}
	r.wantPosts(t, "Made a Discord key for alice.", "Removed the Discord key for alice (asked to be forgotten).")

	// Using the bot again makes a new key.
	if _, v, err := r.book.Resolve(ctx, "d-alice"); err != nil || v.Key != coretest.FakeSecret("key-2") {
		t.Fatalf("after Forget: %v", err)
	}
}

func TestForget_DeleteFailsKeepsKey(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if _, _, err := r.book.Resolve(ctx, "d-alice"); err != nil {
		t.Fatal(err)
	}
	r.silo.SetErr("DeleteKey", core.ErrUnavailable)
	if err := r.book.Forget(ctx, "d-alice"); err == nil || personError(err) {
		t.Fatalf("err = %v, want a generic failure", err)
	}
	if doc := r.keysDoc(t); !strings.Contains(doc, "u-alice") {
		t.Fatal("dropped a key Silo still has")
	}
	r.silo.SetErr("DeleteKey", nil)
	if err := r.book.Forget(ctx, "d-alice"); err != nil {
		t.Fatal(err)
	}
	if left := r.silo.Keys("u-alice"); len(left) != 0 {
		t.Fatalf("keys left: %v", left)
	}
}

func TestDelete_OnlyOwnLabel(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if _, _, err := r.book.Resolve(ctx, "d-alice"); err != nil {
		t.Fatal(err)
	}
	r.silo.Relabel("key-1", "Alice's phone")
	if err := r.book.Forget(ctx, "d-alice"); err != nil {
		t.Fatal(err)
	}
	if got := r.deleted(); len(got) != 0 {
		t.Fatalf("deleted %v, a key no longer labelled as the bot's", got)
	}
	if left := r.silo.Keys("u-alice"); len(left) != 1 {
		t.Fatalf("keys = %v", left)
	}
	if doc := r.keysDoc(t); strings.Contains(doc, "u-alice") {
		t.Fatal("still holds a key it may not manage")
	}
	r.wantPosts(t, "Made a Discord key for alice.",
		"Left the key for alice in Silo (asked to be forgotten): its label is no longer NotCinema Discord bot.")
}

func TestStaffErrors_OncePerHour(t *testing.T) {
	ctx := context.Background()
	dc := coretest.NewFakeDiscord()
	c := &clock{t: t0}
	s := NewStaff(dc, staffCh, c.Now)
	boom := errors.New("connection refused")
	for range 3 {
		s.Problem(ctx, "Silo", boom)
	}
	s.Problem(ctx, "authentik", boom)
	s.Problem(ctx, "Silo", nil)
	c.Add(59 * time.Minute)
	s.Problem(ctx, "Silo", boom)
	c.Add(time.Minute)
	s.Problem(ctx, "Silo", boom)
	s.Post(ctx, "Plain words.")
	s.Post(ctx, "Plain words.")

	var got []string
	for _, call := range dc.CallsTo("Send") {
		if call.Args[0] != staffCh {
			t.Fatalf("sent to %v", call.Args[0])
		}
		got = append(got, call.Args[1].(core.Message).Content)
	}
	want := []string{
		"Silo is failing: connection refused",
		"authentik is failing: connection refused",
		"Silo is failing: connection refused",
		"Plain words.",
		"Plain words.",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("posts:\n got %q\nwant %q", got, want)
	}
}

func TestStaff_LongErrorFitsOneMessage(t *testing.T) {
	dc := coretest.NewFakeDiscord()
	s := NewStaff(dc, staffCh, (&clock{t: t0}).Now)
	s.Problem(context.Background(), "Silo", errors.New(strings.Repeat("é", 3000)))
	sends := dc.CallsTo("Send")
	if len(sends) != 1 {
		t.Fatalf("sends = %d", len(sends))
	}
	if msg := sends[0].Args[1].(core.Message).Content; len([]rune(msg)) > 2000 {
		t.Fatalf("message is %d characters", len([]rune(msg)))
	}
}

func TestKeys_NotInLogs(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	var errs []error
	note := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}
	r.silo.AddKey(core.BotKey{ID: "stray", UserID: "u-alice", Label: "NotCinema Discord bot"})
	_, _, err := r.book.Resolve(ctx, "d-alice") // key-1, after deleting the stray
	note(err)
	_, _, err = r.book.Resolve(ctx, "d-alice")
	note(err)
	note(r.book.Forget(ctx, "d-alice"))
	r.st.SetErr("Save", errors.New("disk full"))
	_, _, err = r.book.Resolve(ctx, "d-alice") // key-2, rolled back
	note(err)
	r.st.SetErr("Save", nil)
	_, _, err = r.book.Resolve(ctx, "d-alice") // key-3
	note(err)
	r.silo.SetErr("DeleteKey", core.ErrUnavailable)
	note(r.book.Forget(ctx, "d-alice"))
	r.silo.SetErr("DeleteKey", nil)
	r.id.Unlink("d-alice")
	r.clock.Add(time.Minute)
	note(r.book.reconcile(ctx))
	r.id.Link("d-alice", "uuid-alice")
	r.clock.Add(time.Minute)
	_, _, err = r.book.Resolve(ctx, "d-alice") // key-4
	note(err)
	r.book.mu.Lock()
	rec := r.book.keys["u-alice"]
	r.book.mu.Unlock()

	logs := r.logs.String()
	if !strings.Contains(logs, "u-alice") {
		t.Fatalf("expected key events in the log, got:\n%s", logs)
	}
	haystacks := []string{logs, strings.Join(r.posts(t), "\n"),
		fmt.Sprintf("%v %+v %#v %s", rec, rec, rec, rec)}
	for _, e := range errs {
		haystacks = append(haystacks, e.Error())
	}
	slog.New(slog.NewTextHandler(r.logs, nil)).Info("record", "rec", rec)
	haystacks = append(haystacks, r.logs.String())
	for i := 1; i <= 4; i++ {
		secret := coretest.FakeSecret(fmt.Sprintf("key-%d", i))
		for _, h := range haystacks {
			if strings.Contains(h, secret) {
				t.Fatalf("key %d leaked into:\n%s", i, h)
			}
		}
	}
	for _, c := range r.st.Calls() {
		if c.Args[0] != "keys" {
			t.Fatalf("store document %v", c.Args[0])
		}
	}
	if !strings.Contains(r.keysDoc(t), coretest.FakeSecret("key-4")) {
		t.Fatal("keys.json does not hold the key it hands out")
	}
}

func TestByUser(t *testing.T) {
	r := newRig(t)
	if _, ok := r.book.ByUser("u-alice"); ok {
		t.Fatal("knows someone before any read")
	}
	if _, _, err := r.book.Resolve(context.Background(), "d-carol"); !errors.Is(err, core.ErrNoSiloAccount) {
		t.Fatal(err) // fills the cache
	}
	p, ok := r.book.ByUser("u-alice")
	want := core.Person{DiscordID: "d-alice", AuthentikUUID: "uuid-alice", SiloUserID: "u-alice", SiloProfileID: "p-alice", Name: "alice"}
	if !ok || p != want {
		t.Fatalf("ByUser = %+v, %v", p, ok)
	}
	if _, ok := r.book.ByUser("u-nobody"); ok {
		t.Fatal("found an unknown account")
	}
	r.silo.SetAccount(core.Account{SiloUserID: "u-solo", Username: "solo", Subject: "uuid-solo", Enabled: true})
	r.clock.Add(time.Minute)
	if err := r.book.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.book.ByUser("u-solo"); ok {
		t.Fatal("found an account with no Discord link")
	}
}

func TestRun_RefreshesReconcilesAndStops(t *testing.T) {
	r := newRig(t)
	// A key from before a restart, for someone who has since unlinked.
	r.st.SetRaw("keys", []byte(`{"u-alice":{"key_id":"old","key":"fake-secret-for-old","name":"alice"}}`))
	r.silo.AddKey(core.BotKey{ID: "old", UserID: "u-alice", Label: "NotCinema Discord bot"})
	r.id.Unlink("d-alice")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.book.Run(ctx) }()
	coretest.Eventually(t, "the start-up reconcile", func() bool { return len(r.deleted()) == 1 })
	if _, ok := r.book.ByUser("u-bob"); !ok {
		t.Fatal("Run did not fill the cache")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop")
	}
	if got := r.deleted(); got[0] != "old" {
		t.Fatalf("deleted %v", got)
	}
	r.wantPosts(t, "Removed the Discord key for alice (Discord removed).")
}

func TestReady_ClosesAfterFirstSuccessfulRefresh(t *testing.T) {
	r := newRig(t)
	closed := func() bool {
		select {
		case <-r.book.Ready():
			return true
		default:
			return false
		}
	}
	if closed() {
		t.Fatal("ready before any refresh")
	}
	r.id.SetErr("DiscordLinks", errors.New("down"))
	if err := r.book.refresh(context.Background()); err == nil {
		t.Fatal("want error")
	}
	if closed() {
		t.Fatal("ready after a failed refresh")
	}
	r.id.SetErr("DiscordLinks", nil)
	if err := r.book.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !closed() {
		t.Fatal("not ready after a good refresh")
	}
	if err := r.book.refresh(context.Background()); err != nil { // closing twice must not panic
		t.Fatal(err)
	}
}
