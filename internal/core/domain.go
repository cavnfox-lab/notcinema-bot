// Package core holds the domain types and the ports (interfaces) every other
// package is written against. It imports nothing outside the standard library.
//
// Dependency rule: features -> core <- adapters. Features never import the
// Discord library or know the Silo wire format; adapters never import
// features. Only main wires concrete types together.
package core

import (
	"log/slog"
	"time"
)

// ContentID is Silo's id for one title (a movie, or a show as a whole).
type ContentID string

// Kind is the sort of a title.
type Kind string

const (
	KindMovie Kind = "movie"
	KindShow  Kind = "show"
)

// Viewer is the credential a Silo call is made with: one person's key and
// primary profile. It never prints its fields.
type Viewer struct{ Key, ProfileID string }

// String hides the key in logs and errors.
func (Viewer) String() string { return "viewer(redacted)" }

// LogValue keeps slog handlers (JSON included) from printing the fields.
func (Viewer) LogValue() slog.Value { return slog.StringValue("viewer(redacted)") }

// GoString keeps %#v from printing the fields too.
func (Viewer) GoString() string { return "viewer(redacted)" }

// Account is one Silo account.
type Account struct {
	SiloUserID, Username, ProfileID, Subject string
	Admin, Enabled                           bool
}

// Person ties one Discord member to their authentik and Silo accounts.
type Person struct {
	DiscordID, AuthentikUUID, SiloUserID, SiloProfileID, Name string
}

// SearchResult is a title found by name.
type SearchResult struct {
	TMDBID       int
	Kind         Kind
	Name         string
	Year         int
	Overview     string
	PosterPath   string
	ContentID    ContentID // empty until the title is in Silo
	Availability string
	Requestable  bool
	StateLabel   string
	State        string // Silo's user-facing state of an active request, if any
	Reason       string // why it cannot be requested, as Silo names it
}

// Season is one season of a show, with what the person can do about it.
type Season struct {
	Number       int
	Name         string
	Episodes     int
	Availability string
	Requested    bool
}

// RequestStatus is how far a request has got.
type RequestStatus string

const (
	StatusPending     RequestStatus = "pending"
	StatusApproved    RequestStatus = "approved"
	StatusQueued      RequestStatus = "queued"
	StatusDownloading RequestStatus = "downloading"
	StatusCompleted   RequestStatus = "completed"
)

// RequestOutcome is how a request ended, or active while it has not.
type RequestOutcome string

const (
	OutcomeActive    RequestOutcome = "active"
	OutcomeDeclined  RequestOutcome = "declined"
	OutcomeCancelled RequestOutcome = "cancelled"
	OutcomeFailed    RequestOutcome = "failed"
)

// Request is one request as Silo reports it.
type Request struct {
	ID, UserID string
	TMDBID     int
	Kind       Kind
	Name       string
	Year       int
	Seasons    []int
	Status     RequestStatus
	Outcome    RequestOutcome
	// State is Silo's one state to show a user: pending, approved,
	// processing, partially_available, available, declined, cancelled or
	// failed. More may be added.
	State         string
	OutcomeReason string
	Label, Detail string
	ContentID     ContentID
	UpdatedAt     time.Time
}

// NewRequest is what a person asks for.
type NewRequest struct {
	Kind       Kind
	TMDBID     int
	Name       string
	Year       int
	PosterPath string
	Seasons    []int
}

// NewItem is a movie, or one season of a show, that just reached the
// library. A show item means "this season of this show got episodes": its
// ContentID is the show's, Name the show's name, and AddedAt its newest
// episode's. Seasons start at 1; specials are never an item.
type NewItem struct {
	ContentID, SeriesID ContentID
	Kind                Kind
	Name                string
	Year                int
	Season              int // shows only; 0 for a movie
	PosterURL           string
	AddedAt             time.Time
}

// CalendarItem is one upcoming release.
type CalendarItem struct {
	Name      string
	Year      int
	Kind      Kind
	Label     string // for example "S02E05"; empty for movies
	Date      time.Time
	PosterRef string // opaque; hand it to Calendar.Image
}

// BotKey is one Silo API key the bot made for a person.
type BotKey struct{ ID, UserID, Label string }

// EventType names the events features react to.
type EventType string

const (
	EventRequestApproved EventType = "request.approved"
	EventRequestDeclined EventType = "request.declined"
	EventRequestReady    EventType = "request.ready"
)

// Event is something that happened to a request.
type Event struct {
	Type    EventType
	Request Request
	At      time.Time
}

// Config is everything the owner sets, read once at start.
type Config struct {
	BotToken, GuildID                               string
	DashboardChannel, AnnounceChannel, StaffChannel string
	SiloURL, SiloAdminKey, SiloBotKey               string
	SiloBotProfileID                                string // not a secret
	AuthentikURL, AuthentikToken                    string
	HolyArrsURL, HolyArrsKey                        string
	DataDir                                         string
}
