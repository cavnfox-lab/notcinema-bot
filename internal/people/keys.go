package people

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"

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

// keyFor returns acc's stored key or makes one. Before making a key it
// re-checks the person against data at most 30 s old, under the person's
// lock, so two first uses make one key and an account that just became an
// admin gets none. It returns the account as last read.
func (b *Book) keyFor(ctx context.Context, discordID string, acc core.Account) (record, core.Account, error) {
	unlock, err := b.lockUser(ctx, acc.SiloUserID)
	if err != nil {
		return record{}, acc, err
	}
	defer unlock()
	if rec, ok := b.stored(acc.SiloUserID); ok {
		return rec, acc, nil
	}
	if err := b.refreshIfOlder(ctx, missEvery); err != nil {
		return record{}, acc, err
	}
	fresh, _, err := b.lookup(discordID)
	if err != nil {
		return record{}, acc, err
	}
	if fresh.SiloUserID != acc.SiloUserID {
		return record{}, acc, fmt.Errorf("the Discord member moved to another Silo account; try again: %w", core.ErrUnavailable)
	}
	if fresh.ProfileID == "" {
		return record{}, fresh, b.keyFailure(ctx, "make a key for "+fresh.Username, errors.New("the account has no primary profile"))
	}
	rec, err := b.mint(ctx, fresh)
	return rec, fresh, err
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

// reconcile deletes each stored key whose account is gone, is now an admin
// or no longer has a Discord connection. It acts only on a refresh that
// worked and is at most 30 s old: on failed reads it deletes nothing.
func (b *Book) reconcile(ctx context.Context) error {
	if err := b.load(ctx); err != nil {
		return err
	}
	if err := b.refreshIfOlder(ctx, missEvery); err != nil {
		return err
	}
	type doomed struct{ userID, keyID, reason string }
	var todo []doomed
	b.mu.Lock()
	linked := make(map[string]bool, len(b.links))
	for _, u := range b.links {
		linked[u] = true
	}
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
			todo = append(todo, doomed{userID, rec.KeyID, reason})
		}
	}
	b.mu.Unlock()
	sort.Slice(todo, func(i, j int) bool { return todo[i].userID < todo[j].userID })

	var errs []error
	for _, d := range todo {
		if err := b.drop(ctx, d.userID, d.keyID, d.reason); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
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
