package people

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
)

const (
	keysDoc    = "keys"                  // keys.json in the bot's data volume
	botLabel   = "NotCinema Discord bot" // the label CreateRequestsKey gives every key
	sourceKeys = "Discord keys"          // staff problem source for key work

	reasonUnlinked  = "Discord removed"
	reasonAdmin     = "now an admin"
	reasonGone      = "account gone"
	reasonForgotten = "asked to be forgotten"
	reasonLeftOver  = "left over"
	reasonUnsaved   = "could not save it"
	reasonVanished  = "gone from Silo"
)

// errNotOurs means Silo lists the key with a label other than the bot's, so
// the bot may not delete it.
var errNotOurs = errors.New("the key's label is not the bot's")

// record is one person's key as keys.json holds it, under their Silo user
// id. String, GoString and LogValue hide the key.
type record struct {
	KeyID string `json:"key_id"`
	Key   string `json:"key"`
	Name  string `json:"name,omitempty"` // Silo username, for posts after the account is gone
}

func (r record) String() string       { return "key " + r.KeyID + " (redacted)" }
func (r record) GoString() string     { return r.String() }
func (r record) LogValue() slog.Value { return slog.StringValue(r.String()) }

// load reads keys.json once. While it cannot be read, nothing is made,
// deleted or saved: saving over it would lose track of every key in it.
func (b *Book) load(ctx context.Context) error {
	b.mu.Lock()
	if b.loaded {
		b.mu.Unlock()
		return nil
	}
	keys := map[string]record{}
	err := b.st.Load(keysDoc, &keys)
	if err == nil {
		for userID, rec := range keys {
			if userID == "" || rec.KeyID == "" || rec.Key == "" {
				// Unusable; a key Silo still has is swept as left over
				// the next time this person's key is made.
				delete(keys, userID)
				b.log.Warn("dropped an incomplete entry from the key book", "user", userID)
			}
		}
		if keys == nil {
			keys = map[string]record{}
		}
		b.keys, b.loaded = keys, true
	}
	b.mu.Unlock()
	if err != nil {
		err = fmt.Errorf("read the key book: %w", err)
		b.log.Error("key book unreadable", "err", err)
		if ctx.Err() == nil {
			b.staff.Problem(context.WithoutCancel(ctx), sourceKeys, err)
		}
		return err
	}
	return nil
}

// saveLocked writes keys.json. Must hold b.mu.
func (b *Book) saveLocked() error { return b.st.Save(keysDoc, b.keys) }

func (b *Book) stored(userID string) (record, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rec, ok := b.keys[userID]
	return rec, ok
}

// lockUser serialises key work for one Silo account.
func (b *Book) lockUser(ctx context.Context, userID string) (func(), error) {
	b.mu.Lock()
	ch, ok := b.userLocks[userID]
	if !ok {
		ch = make(chan struct{}, 1)
		b.userLocks[userID] = ch
	}
	b.mu.Unlock()
	select {
	case ch <- struct{}{}:
		return func() { <-ch }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// keyFor returns acc's stored key or makes one. Making happens under the
// person's lock, so two first uses make one key, and only after a fresh
// read of the Silo accounts (past the 30 s throttle) shows the account is
// still enabled, not an admin and this person's. It returns the account as
// last read.
func (b *Book) keyFor(ctx context.Context, discordID, uuid string, acc core.Account) (record, core.Account, error) {
	unlock, err := b.lockUser(ctx, acc.SiloUserID)
	if err != nil {
		return record{}, acc, err
	}
	defer unlock()
	if rec, ok := b.stored(acc.SiloUserID); ok {
		return rec, acc, nil
	}
	fresh, err := b.freshAccount(ctx, discordID, uuid, acc.SiloUserID)
	if err != nil {
		return record{}, acc, err
	}
	if fresh.ProfileID == "" {
		return record{}, fresh, b.keyFailure(ctx, "make a key for "+fresh.Username, errors.New("the account has no primary profile"))
	}
	rec, err := b.mint(ctx, fresh)
	return rec, fresh, err
}

// freshAccount is the check right before a key is made: discordID must
// still be linked to uuid, and a Silo accounts read made now (not the
// cache) must show userID enabled, not an admin, with subject uuid.
func (b *Book) freshAccount(ctx context.Context, discordID, uuid, userID string) (core.Account, error) {
	b.mu.Lock()
	linkedTo := b.links[discordID]
	b.mu.Unlock()
	switch {
	case linkedTo == "":
		return core.Account{}, core.ErrNotLinked
	case linkedTo != uuid:
		return core.Account{}, fmt.Errorf("the Discord member moved to another NotCinema account; try again: %w", core.ErrUnavailable)
	}
	accts, err := b.admin.Accounts(ctx)
	if err == nil && len(accts) == 0 {
		err = errors.New("silo listed no accounts")
	}
	if err != nil {
		return core.Account{}, b.keyFailure(ctx, "read the Silo account before making a key", err)
	}
	for _, a := range accts {
		if a.SiloUserID != userID {
			continue
		}
		a.Subject = strings.ToLower(a.Subject)
		switch {
		case !a.Enabled:
			return core.Account{}, core.ErrNoSiloAccount
		case a.Admin:
			return core.Account{}, core.ErrAdminAccount
		case a.Subject != uuid:
			return core.Account{}, fmt.Errorf("the Silo account changed identity; try again: %w", core.ErrUnavailable)
		}
		return a, nil
	}
	return core.Account{}, core.ErrNoSiloAccount
}

// mint deletes acc's left-over bot keys, makes a new requests key and saves
// it. Must hold acc's person lock.
func (b *Book) mint(ctx context.Context, acc core.Account) (record, error) {
	post := context.WithoutCancel(ctx) // key posts go out even if the caller gave up
	userID := acc.SiloUserID

	// Bot-labelled keys the key book does not hold are left over from a
	// crash or a lost save; nobody holds their value.
	keys, err := b.admin.KeysOf(ctx, userID)
	if err != nil {
		return record{}, b.keyFailure(ctx, "list the keys of "+acc.Username, err)
	}
	for _, k := range keys {
		if !ours(k, userID) {
			continue
		}
		if err := b.admin.DeleteKey(ctx, k.ID); err != nil {
			return record{}, b.keyFailure(ctx, "delete a left-over key of "+acc.Username, err)
		}
		b.log.Info("removed Discord key", "user", userID, "name", acc.Username, "reason", reasonLeftOver)
		b.staff.Post(post, removedText(acc.Username, reasonLeftOver))
	}

	k, secret, err := b.admin.CreateRequestsKey(ctx, userID)
	if err != nil {
		return record{}, b.keyFailure(ctx, "make a key for "+acc.Username, err)
	}
	if k.ID == "" || secret == "" {
		// If Silo made it, the left-over sweep removes it next time.
		return record{}, b.keyFailure(ctx, "make a key for "+acc.Username, errors.New("Silo returned an incomplete key"))
	}
	b.log.Info("made Discord key", "user", userID, "name", acc.Username)
	b.staff.Post(post, fmt.Sprintf("Made a Discord key for %s.", acc.Username))

	rec := record{KeyID: k.ID, Key: secret, Name: acc.Username}
	b.mu.Lock()
	b.keys[userID] = rec
	err = b.saveLocked()
	if err != nil {
		delete(b.keys, userID)
	}
	b.mu.Unlock()
	if err != nil {
		// A key that is not on disk is lost at the next restart with
		// nobody to delete it, so take it back now.
		if derr := b.deleteOwn(ctx, userID, k.ID); derr != nil {
			b.log.Warn("could not take back an unsaved Discord key", "user", userID, "err", derr)
		} else {
			b.log.Info("removed Discord key", "user", userID, "name", acc.Username, "reason", reasonUnsaved)
			b.staff.Post(post, removedText(acc.Username, reasonUnsaved))
		}
		return record{}, b.keyFailure(ctx, "save the key book", err)
	}
	return rec, nil
}

// doomed is a stored key reconcile decided to remove.
type doomed struct{ userID, keyID, reason string }

// reconcile deletes each stored key whose account is gone, is now an admin
// or no longer has a Discord connection. It acts only on a refresh that
// worked and is at most 30 s old, and on reads that look whole (see
// decide): otherwise it deletes nothing, tells staff and returns why.
func (b *Book) reconcile(ctx context.Context) error {
	if err := b.load(ctx); err != nil {
		return err
	}
	if err := b.refreshIfOlder(ctx, missEvery); err != nil {
		return err
	}
	var errs []error
	todo, source, err := b.decide()
	if err != nil {
		b.log.Warn("reconcile deleted nothing", "err", err)
		b.staff.Problem(context.WithoutCancel(ctx), source, err)
		errs = append(errs, err)
	}
	for _, d := range todo {
		if err := b.drop(ctx, d.userID, d.keyID, d.reason); err != nil {
			errs = append(errs, err)
		}
	}
	// A key Silo no longer has is useless whatever the other reads say, and
	// dropping it deletes nothing, so this runs even when decide held back.
	if err := b.dropVanished(ctx); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// dropVanished drops each stored key that Silo no longer lists for its
// account: revoked in Silo's admin UI, or lost in a database restore
// (ledger R11). Every call with such a key gets 401, so the person would
// see the generic failure forever. The next Resolve makes a fresh key.
//
// Only accounts in the last Silo read are checked; a gone account is
// decide's. The mass-removal hold does not apply: nothing is deleted in
// Silo, so a wrong drop costs one new key, and the mint's left-over sweep
// then deletes the old one if Silo did still have it.
func (b *Book) dropVanished(ctx context.Context) error {
	type held struct{ userID, keyID string }
	b.mu.Lock()
	var check []held
	for userID, rec := range b.keys {
		if _, ok := b.byUser[userID]; ok {
			check = append(check, held{userID, rec.KeyID})
		}
	}
	b.mu.Unlock()
	sort.Slice(check, func(i, j int) bool { return check[i].userID < check[j].userID })
	var errs []error
	for _, h := range check {
		if ctx.Err() != nil {
			break
		}
		if err := b.dropIfVanished(ctx, h.userID, h.keyID); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// dropIfVanished reads userID's keys under the person's lock, so a mint
// cannot race it, and drops the stored record when Silo does not list
// keyID. It never deletes anything in Silo.
func (b *Book) dropIfVanished(ctx context.Context, userID, keyID string) error {
	unlock, err := b.lockUser(ctx, userID)
	if err != nil {
		return err
	}
	defer unlock()
	rec, ok := b.stored(userID)
	if !ok || rec.KeyID != keyID {
		return nil
	}
	name := b.nameOf(userID, rec)
	keys, err := b.admin.KeysOf(ctx, userID)
	if errors.Is(err, core.ErrNotFound) {
		return nil // the account itself is gone: decide removes it
	}
	if err != nil {
		return b.keyFailure(ctx, "list the keys of "+name, err)
	}
	for _, k := range keys {
		if k.ID == keyID {
			return nil
		}
	}

	b.mu.Lock()
	delete(b.keys, userID)
	serr := b.saveLocked()
	b.mu.Unlock()
	b.log.Info("dropped a Discord key Silo no longer has", "user", userID, "name", name)
	b.staff.Post(context.WithoutCancel(ctx), removedText(name, reasonVanished))
	if serr != nil {
		return b.keyFailure(ctx, "save the key book", serr)
	}
	return nil
}

// massRemoval reports whether removing n of total keys in one pass is too
// many to trust a single read for: more than half, and more than 2.
func massRemoval(n, total int) bool { return n > 2 && 2*n > total }

// decide picks the stored keys to remove on the current reads, sorted by
// user id, or returns the staff source and reason for removing none.
//
// Two answers look like a broken read rather than people leaving: no
// Discord connections at all while keys are held (authentik answering 200
// with filtered results), and a mass removal (a cut-short Silo user list).
// The first deletes nothing. A mass removal is held; a later pass on a
// newer refresh removes the keys both passes agree on. A pass that is not
// a mass removal forgets the held one.
func (b *Book) decide() ([]doomed, string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.keys) == 0 {
		b.held = nil
		return nil, "", nil
	}
	if len(b.links) == 0 {
		b.held = nil
		return nil, "authentik", fmt.Errorf("listed no Discord connections; kept all %d Discord keys", len(b.keys))
	}
	linked := make(map[string]bool, len(b.links))
	for _, u := range b.links {
		linked[u] = true
	}
	todo := map[string]doomed{}
	for userID, rec := range b.keys {
		acc, ok := b.byUser[userID]
		reason := ""
		switch {
		case !ok:
			reason = reasonGone
		case acc.Admin:
			reason = reasonAdmin
		case acc.Subject == "" || !linked[acc.Subject]:
			reason = reasonUnlinked
		}
		if reason != "" {
			todo[userID] = doomed{userID, rec.KeyID, reason}
		}
	}

	if !massRemoval(len(todo), len(b.keys)) {
		b.held = nil
		return sorted(todo), "", nil
	}
	held := fmt.Errorf("one check would remove %d of %d Discord keys; kept them until the next check agrees", len(todo), len(b.keys))
	if b.held == nil {
		b.held, b.heldGen = todo, b.gen
		return nil, "people", held
	}
	if b.gen <= b.heldGen {
		return nil, "people", held // the same reads again: no second opinion yet
	}
	agreed := map[string]doomed{}
	rest := map[string]doomed{}
	for userID, d := range todo {
		if h, ok := b.held[userID]; ok && h.keyID == d.keyID {
			agreed[userID] = d
		} else {
			rest[userID] = d
		}
	}
	b.held = nil
	if len(rest) > 0 {
		b.held, b.heldGen = rest, b.gen // new in this pass: needs its own second pass
	}
	return sorted(agreed), "", nil
}

func sorted(m map[string]doomed) []doomed {
	out := make([]doomed, 0, len(m))
	for _, d := range m {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].userID < out[j].userID })
	return out
}

// drop deletes userID's stored key in Silo and from the key book and tells
// staff why. A non-empty keyID must still be the stored key (reconcile
// decides on a snapshot). Nothing stored is not an error. A key Silo now
// lists under another label is left in Silo, dropped from the book, and
// staff told.
func (b *Book) drop(ctx context.Context, userID, keyID, reason string) error {
	unlock, err := b.lockUser(ctx, userID)
	if err != nil {
		return err
	}
	defer unlock()
	rec, ok := b.stored(userID)
	if !ok || (keyID != "" && rec.KeyID != keyID) {
		return nil
	}
	name := b.nameOf(userID, rec)
	err = b.deleteOwn(ctx, userID, rec.KeyID)
	notOurs := errors.Is(err, errNotOurs)
	if err != nil && !notOurs {
		return b.keyFailure(ctx, "delete the key of "+name, err)
	}

	b.mu.Lock()
	delete(b.keys, userID)
	serr := b.saveLocked()
	b.mu.Unlock()

	post := context.WithoutCancel(ctx)
	if notOurs {
		b.log.Warn("left a Discord key in Silo: its label changed", "user", userID, "name", name, "reason", reason)
		b.staff.Post(post, fmt.Sprintf("Left the key for %s in Silo (%s): its label is no longer %s.", name, reason, botLabel))
	} else {
		b.log.Info("removed Discord key", "user", userID, "name", name, "reason", reason)
		b.staff.Post(post, removedText(name, reason))
	}
	if serr != nil {
		return b.keyFailure(ctx, "save the key book", serr)
	}
	return nil
}

// deleteOwn deletes key keyID of userID only when Silo lists it with
// exactly the bot's label: DeleteKey is never called on an id Silo did not
// just list as the bot's. A key (or account) Silo no longer has counts as
// deleted. A key under another label returns errNotOurs, untouched.
func (b *Book) deleteOwn(ctx context.Context, userID, keyID string) error {
	keys, err := b.admin.KeysOf(ctx, userID)
	if errors.Is(err, core.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, k := range keys {
		if k.ID != keyID {
			continue
		}
		if !ours(k, userID) {
			return errNotOurs
		}
		return b.admin.DeleteKey(ctx, k.ID)
	}
	return nil
}

// ours reports whether k is a key the bot may delete for userID.
func ours(k core.BotKey, userID string) bool {
	return k.ID != "" && k.Label == botLabel && k.UserID == userID
}

// nameOf is the account's current username, else the one stored with the
// key, else the user id.
func (b *Book) nameOf(userID string, rec record) string {
	b.mu.Lock()
	acc, ok := b.byUser[userID]
	b.mu.Unlock()
	switch {
	case ok && acc.Username != "":
		return acc.Username
	case rec.Name != "":
		return rec.Name
	}
	return userID
}

// keyFailure makes the error Resolve and Forget return for failed key work:
// always core.ErrUnavailable and never a core.Refused, so the person sees
// the generic reply, and tells staff (once an hour).
func (b *Book) keyFailure(ctx context.Context, what string, err error) error {
	var refused core.Refused
	if errors.Is(err, core.ErrUnavailable) && !errors.As(err, &refused) {
		err = fmt.Errorf("%s: %w", what, err)
	} else {
		err = fmt.Errorf("%s: %v: %w", what, err, core.ErrUnavailable)
	}
	b.log.Warn("Discord key work failed", "err", err)
	if ctx.Err() == nil {
		b.staff.Problem(context.WithoutCancel(ctx), sourceKeys, err)
	}
	return err
}

func removedText(name, reason string) string {
	return fmt.Sprintf("Removed the Discord key for %s (%s).", name, reason)
}
