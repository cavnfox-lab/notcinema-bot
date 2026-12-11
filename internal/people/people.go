// Package people decides who a Discord member is (Discord id → authentik
// user → Silo account) and holds each person's requests-only Silo key,
// made with the Silo admin key.
//
// Guardrails (keys.go): a key is made only for an enabled, non-admin Silo
// account linked to Discord, checked against a Silo read made right then,
// through SiloAdmin.CreateRequestsKey (fixed label, ["requests"] scope);
// the bot deletes only keys Silo lists with exactly its label, never on
// failed or implausible reads (no links at all, or a mass removal not yet
// confirmed by a second pass); every key made or deleted is posted in the
// staff channel; key values never reach logs, errors or staff posts.
package people

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
)

const (
	refreshEvery   = 5 * time.Minute
	missEvery      = 30 * time.Second // a miss refreshes at most this often
	reconcileEvery = 10 * time.Minute
)

// errNoData is a miss before any refresh has worked.
var errNoData = fmt.Errorf("no people data yet: %w", core.ErrUnavailable)

// Book implements core.People. It is safe for concurrent use.
//
// Lock order: a person's lock (userLocks), then the refresh lock
// (refreshing), then mu. mu is never held across a network call.
type Book struct {
	id    core.Identity
	admin core.SiloAdmin
	st    core.Store
	staff core.Staff
	log   *slog.Logger
	now   func() time.Time

	ready     chan struct{} // closed on the first good refresh
	readyOnce sync.Once

	refreshing chan struct{} // one refresh at a time; waiters can give up

	mu        sync.Mutex
	links     map[string]string       // Discord id → authentik uuid
	discordOf map[string]string       // authentik uuid → Discord id
	bySubject map[string]core.Account // authentik uuid → Silo account
	byUser    map[string]core.Account // Silo user id → Silo account
	have      bool                    // a refresh has worked
	gen       uint64                  // counts refreshes that worked
	tried     time.Time               // when the newest refresh ran to the end
	lastErr   error                   // its error; nil when it worked
	keys      map[string]record       // Silo user id → key (keys.json)
	loaded    bool                    // keys.json has been read
	userLocks map[string]chan struct{}

	// held is a mass removal reconcile put off until a pass on a newer
	// refresh (gen > heldGen) agrees; nil when there is none.
	held    map[string]doomed
	heldGen uint64
}

var _ core.People = (*Book)(nil)

// New returns a Book. Call Run in its own goroutine for the refresh and
// reconcile loops; Resolve also refreshes on a miss.
func New(id core.Identity, admin core.SiloAdmin, st core.Store, staff core.Staff, log *slog.Logger, now func() time.Time) *Book {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if now == nil {
		now = time.Now
	}
	if staff == nil {
		staff = noStaff{}
	}
	return &Book{
		id: id, admin: admin, st: st, staff: staff, log: log, now: now,
		refreshing: make(chan struct{}, 1),
		ready:      make(chan struct{}),
		keys:       make(map[string]record),
		userLocks:  make(map[string]chan struct{}),
	}
}

// Ready is closed once the first refresh has worked, so ByUser has data.
func (b *Book) Ready() <-chan struct{} { return b.ready }

// Run refreshes who is who every 5 minutes and reconciles the keys every
// 10, starting with one of each. It returns nil when ctx ends. Failures are
// logged and told to staff by the steps themselves.
func (b *Book) Run(ctx context.Context) error {
	_ = b.load(ctx)
	_ = b.refresh(ctx)
	_ = b.reconcile(ctx)
	refresh := time.NewTicker(refreshEvery)
	defer refresh.Stop()
	reconcile := time.NewTicker(reconcileEvery)
	defer reconcile.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-refresh.C:
			_ = b.refresh(ctx)
		case <-reconcile.C:
			_ = b.reconcile(ctx)
		}
	}
}

// Resolve returns who discordID is and the Viewer to act as them, making
// their key on first use. It returns core.ErrNotLinked, core.ErrNoSiloAccount
// or core.ErrAdminAccount for answers a person can act on; any other error
// is a failure staff has already been told about.
func (b *Book) Resolve(ctx context.Context, discordID string) (core.Person, core.Viewer, error) {
	if err := b.load(ctx); err != nil {
		return core.Person{}, core.Viewer{}, err
	}
	acc, uuid, err := b.who(ctx, discordID)
	if err != nil {
		return core.Person{}, core.Viewer{}, err
	}
	rec, acc, err := b.keyFor(ctx, discordID, uuid, acc)
	if err != nil {
		return core.Person{}, core.Viewer{}, err
	}
	return person(discordID, uuid, acc), core.Viewer{Key: rec.Key, ProfileID: acc.ProfileID}, nil
}

// ByUser returns the linked person behind a Silo account, from the cache.
func (b *Book) ByUser(siloUserID string) (core.Person, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	acc, ok := b.byUser[siloUserID]
	if !ok || acc.Subject == "" || b.bySubject[acc.Subject].SiloUserID != siloUserID {
		return core.Person{}, false
	}
	d, ok := b.discordOf[acc.Subject]
	if !ok {
		return core.Person{}, false
	}
	return person(d, acc.Subject, acc), true
}

// Forget deletes the key of discordID's Silo account, if the bot holds one.
func (b *Book) Forget(ctx context.Context, discordID string) error {
	if err := b.load(ctx); err != nil {
		return err
	}
	userID, err := b.accountOf(ctx, discordID)
	if err != nil || userID == "" {
		return err
	}
	return b.drop(ctx, userID, "", reasonForgotten)
}

// who classifies discordID from the cache, refreshing on a miss. A miss is
// answered from data at most 30 s old; when the newest refresh failed, the
// miss is that failure, never a "not linked" the person cannot fix.
func (b *Book) who(ctx context.Context, discordID string) (core.Account, string, error) {
	acc, uuid, err := b.lookup(discordID)
	if !isMiss(err) {
		return acc, uuid, err
	}
	if err := b.refreshIfOlder(ctx, missEvery); err != nil {
		return core.Account{}, "", err
	}
	return b.lookup(discordID)
}

func isMiss(err error) bool {
	return errors.Is(err, core.ErrNotLinked) || errors.Is(err, core.ErrNoSiloAccount) || errors.Is(err, errNoData)
}

// lookup answers from the cache only.
func (b *Book) lookup(discordID string) (core.Account, string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.have {
		return core.Account{}, "", errNoData
	}
	uuid, ok := b.links[discordID]
	if !ok {
		return core.Account{}, "", core.ErrNotLinked
	}
	acc, ok := b.bySubject[uuid]
	if !ok || !acc.Enabled {
		return core.Account{}, "", core.ErrNoSiloAccount
	}
	if acc.Admin {
		return core.Account{}, "", core.ErrAdminAccount
	}
	return acc, uuid, nil
}

// accountOf returns the Silo user id linked to discordID whatever the
// account's state, or "" when there is none.
func (b *Book) accountOf(ctx context.Context, discordID string) (string, error) {
	find := func() string {
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.bySubject[b.links[discordID]].SiloUserID
	}
	if id := find(); id != "" {
		return id, nil
	}
	if err := b.refreshIfOlder(ctx, missEvery); err != nil {
		return "", err
	}
	return find(), nil
}

// refreshIfOlder refreshes unless a refresh ran to the end less than age
// ago, in which case it returns that refresh's error. Callers that arrive
// while a refresh runs wait for it instead of starting their own.
func (b *Book) refreshIfOlder(ctx context.Context, age time.Duration) error {
	if err := b.lockRefresh(ctx); err != nil {
		return err
	}
	defer b.unlockRefresh()
	b.mu.Lock()
	tried, lastErr := b.tried, b.lastErr
	b.mu.Unlock()
	if !tried.IsZero() && b.now().Sub(tried) < age {
		return lastErr
	}
	return b.refreshLocked(ctx)
}

// refresh reads who is who now.
func (b *Book) refresh(ctx context.Context) error {
	if err := b.lockRefresh(ctx); err != nil {
		return err
	}
	defer b.unlockRefresh()
	return b.refreshLocked(ctx)
}

func (b *Book) lockRefresh(ctx context.Context) error {
	select {
	case b.refreshing <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (b *Book) unlockRefresh() { <-b.refreshing }

// refreshLocked reads the Discord links and the Silo accounts and swaps
// them in only when both reads worked. Must hold the refresh lock.
func (b *Book) refreshLocked(ctx context.Context) error {
	source := "authentik"
	links, err := b.id.DiscordLinks(ctx)
	var accts []core.Account
	if err != nil {
		err = fmt.Errorf("read Discord links: %w", err)
	} else {
		source = "Silo"
		accts, err = b.admin.Accounts(ctx)
		if err == nil && len(accts) == 0 {
			// Silo always lists at least the admin account the bot's key
			// belongs to; an empty list is a broken read, not "everyone left".
			err = fmt.Errorf("silo listed no accounts: %w", core.ErrUnavailable)
		}
		if err != nil {
			err = fmt.Errorf("read Silo accounts: %w", err)
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return err // cut short by the caller: says nothing about the dependency
		}
		b.mu.Lock()
		b.tried, b.lastErr = b.now(), err
		b.mu.Unlock()
		b.log.Warn("people refresh failed", "err", err)
		b.staff.Problem(context.WithoutCancel(ctx), source, err)
		return err
	}

	byLink := make(map[string]string, len(links))
	discordOf := make(map[string]string, len(links))
	for d, u := range links {
		u = strings.ToLower(u)
		if d == "" || u == "" {
			continue
		}
		byLink[d] = u
		if prev, ok := discordOf[u]; !ok || d < prev {
			discordOf[u] = d
		}
	}
	bySubject := make(map[string]core.Account, len(accts))
	byUser := make(map[string]core.Account, len(accts))
	shared := map[string]bool{}
	for _, a := range accts {
		if a.SiloUserID == "" {
			continue
		}
		a.Subject = strings.ToLower(a.Subject)
		byUser[a.SiloUserID] = a
		if a.Subject == "" {
			continue
		}
		if _, dup := bySubject[a.Subject]; dup {
			shared[a.Subject] = true
			continue
		}
		bySubject[a.Subject] = a
	}
	for s := range shared {
		delete(bySubject, s)
		b.log.Warn("two Silo accounts share one NotCinema identity; neither is matched", "subject", s)
	}

	b.mu.Lock()
	b.links, b.discordOf, b.bySubject, b.byUser = byLink, discordOf, bySubject, byUser
	b.have = true
	b.gen++
	b.tried, b.lastErr = b.now(), nil
	b.mu.Unlock()
	b.readyOnce.Do(func() { close(b.ready) })
	return nil
}

func person(discordID, uuid string, acc core.Account) core.Person {
	return core.Person{
		DiscordID:     discordID,
		AuthentikUUID: uuid,
		SiloUserID:    acc.SiloUserID,
		SiloProfileID: acc.ProfileID,
		Name:          acc.Username,
	}
}

type noStaff struct{}

func (noStaff) Post(context.Context, string)           {}
func (noStaff) Problem(context.Context, string, error) {}
