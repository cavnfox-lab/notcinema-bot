package core

import (
	"errors"
	"time"
)

// Errors adapters return so features can react without knowing the transport.
var (
	ErrNotLinked     = errors.New("not linked")      // the Discord member has no NotCinema link
	ErrNoSiloAccount = errors.New("no silo account") // linked, but never signed in to Silo
	ErrAdminAccount  = errors.New("admin account")   // admins request on the website
	ErrNotFound      = errors.New("not found")
	ErrUnavailable   = errors.New("service unavailable") // a dependency is down or refused the bot's key
	ErrForbidden     = errors.New("not permitted")       // for example a member has DMs closed
	ErrRateLimited   = errors.New("rate limited")
	ErrTooLarge      = errors.New("larger than the size cap") // an answer over the bytes the caller allows
)

// Refused is a Silo refusal a person can act on (limit reached, already
// requested). Message is safe to show.
type Refused struct{ Message string }

func (r Refused) Error() string { return r.Message }

// RetryAfter is how long a service asked to wait before the call that failed
// with err is worth trying again. It is 0 when it did not say.
func RetryAfter(err error) time.Duration {
	var r interface{ RetryAfter() time.Duration }
	if errors.As(err, &r) {
		return max(r.RetryAfter(), 0)
	}
	return 0
}
