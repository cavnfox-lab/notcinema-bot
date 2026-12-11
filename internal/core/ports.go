package core

import (
	"context"
	"log/slog"
	"time"
)

// Identity reads who is linked to whom in authentik.
type Identity interface {
	// DiscordLinks maps Discord id to authentik user uuid (lowercase).
	DiscordLinks(ctx context.Context) (map[string]string, error)
}

// SiloAdmin is the part of Silo only the admin key may call.
type SiloAdmin interface {
	Accounts(ctx context.Context) ([]Account, error)
	AllRequests(ctx context.Context) ([]Request, error)
	CreateRequestsKey(ctx context.Context, userID string) (BotKey, string, error)
	KeysOf(ctx context.Context, userID string) ([]BotKey, error)
	DeleteKey(ctx context.Context, id string) error
}

// Silo is what a person can do, called with their own Viewer.
type Silo interface {
	Search(ctx context.Context, v Viewer, q string) ([]SearchResult, error)
	Detail(ctx context.Context, v Viewer, k Kind, tmdbID int) (SearchResult, []Season, error)
	CreateRequest(ctx context.Context, v Viewer, r NewRequest) (Request, error)
	MyRequests(ctx context.Context, v Viewer, limit int) ([]Request, error)
	RecentlyAdded(ctx context.Context, v Viewer, days, limit int) ([]NewItem, error)
	Image(ctx context.Context, v Viewer, url string) ([]byte, string, error)
}

// Calendar lists upcoming releases.
type Calendar interface {
	Upcoming(ctx context.Context, days int) ([]CalendarItem, error)
	Image(ctx context.Context, ref string) ([]byte, string, error)
}

// People resolves a Discord member to their accounts.
type People interface {
	Resolve(ctx context.Context, discordID string) (Person, Viewer, error)
	ByUser(siloUserID string) (Person, bool)
	Forget(ctx context.Context, discordID string) error
}

// Prefs holds each person's choices.
type Prefs interface {
	AlertsOff(discordID string) bool
	SetAlerts(discordID string, on bool) error
	Remove(discordID string) error
}

// Staff reaches the people who run the server.
type Staff interface {
	Post(ctx context.Context, text string)
	Problem(ctx context.Context, source string, err error)
}

// Discord is the port to Discord. Implemented by internal/discordgw.
// All ids are Discord snowflakes as text.
type Discord interface {
	// Open connects to the gateway, registers commands in the guild and
	// starts routing interactions to the router. Close disconnects.
	Open(ctx context.Context, cmds []Command, router InteractionHandler) error
	Close() error

	Send(ctx context.Context, channelID string, m Message) (messageID string, err error)
	Edit(ctx context.Context, channelID, messageID string, m Message) error
	Delete(ctx context.Context, channelID, messageID string) error
	Pin(ctx context.Context, channelID, messageID string) error
	// DM sends a private message. Returns ErrForbidden when the member has
	// DMs closed.
	DM(ctx context.Context, userID string, m Message) error

	AddRole(ctx context.Context, userID, roleID string) error
	RemoveRole(ctx context.Context, userID, roleID string) error

	// Respond answers an interaction within 3 seconds. Defer buys 15 minutes;
	// then use FollowUp. Update edits the message a button sits on.
	Respond(ctx context.Context, in *Interaction, m Message, ephemeral bool) error
	Defer(ctx context.Context, in *Interaction, ephemeral bool) error
	FollowUp(ctx context.Context, in *Interaction, m Message, ephemeral bool) error
	Update(ctx context.Context, in *Interaction, m Message) error
	// DeferUpdate acknowledges a button or menu press within 3 seconds; the
	// next Update on the same interaction edits the message the press came
	// from. Likewise, Respond after Defer fills in the deferred reply.
	DeferUpdate(ctx context.Context, in *Interaction) error
}

// Message is a Discord message in the bot's own terms.
type Message struct {
	Content string
	Embeds  []Embed
	Rows    [][]Button // up to 5 rows of up to 5 buttons
	Select  *Select    // an optional menu, shown above the button rows
	Files   []File
}

// Select is a menu of choices. A press delivers the chosen Values.
type Select struct {
	CustomID    string // "<feature>:<action>[:<arg>]", at most 100 characters
	Placeholder string
	Options     []SelectOption // at most 25
	Max         int            // most choices at once; 0 means 1
}

// SelectOption is one choice in a Select. Value is at most 100 characters.
type SelectOption struct{ Label, Value string }

type Embed struct {
	Title       string
	Description string
	URL         string
	Color       int
	Fields      []Field
	Thumbnail   string // https URL or "attachment://name"
	Image       string
	Footer      string
	Time        time.Time
}

type Field struct {
	Name   string
	Value  string
	Inline bool
}

type ButtonStyle int

const (
	ButtonPrimary ButtonStyle = iota
	ButtonSecondary
	ButtonSuccess
	ButtonDanger
	ButtonLink // uses URL, no CustomID
)

type Button struct {
	Label    string
	CustomID string // "<feature>:<action>[:<arg>]", at most 100 characters
	URL      string
	Style    ButtonStyle
	Disabled bool
}

type File struct {
	Name        string
	ContentType string
	Data        []byte
}

// OptionType is the type of a slash command option.
type OptionType int

const (
	OptString OptionType = iota
	OptInt
	OptBool
	OptUser
)

type Option struct {
	Name        string
	Description string
	Type        OptionType
	Required    bool
	Choices     []string
}

// Command is one slash command (or one sub-command when Sub is set on the
// parent). Handlers must answer through the Discord port.
type Command struct {
	Name        string
	Description string
	Options     []Option
	Sub         []Command // sub-commands; when set, Options and Handle are unused
	AdminOnly   bool
	Handle      func(ctx context.Context, in *Interaction) error
}

// Interaction is a slash command call or a button press.
type Interaction struct {
	ID        string
	Token     string
	GuildID   string
	ChannelID string
	MessageID string // set for button presses
	UserID    string // Discord id of the caller
	UserName  string
	IsAdmin   bool // has the admin role or the Manage Server permission

	Command  string            // "request", or "purge-vote start" for a sub-command
	Options  map[string]string // values as text
	CustomID string            // set for button and menu presses
	Values   []string          // the choices made in a menu
}

// InteractionHandler receives every interaction the adapter cannot route to a
// Command by name, that is, button presses.
type InteractionHandler func(ctx context.Context, in *Interaction) error

// Store persists small JSON documents in the data folder.
type Store interface {
	// Load fills v from <name>.json. A missing file leaves v as it is.
	Load(name string, v any) error
	// Save writes v to <name>.json atomically.
	Save(name string, v any) error
}

// Events hands each subscriber its own buffered channel of events. A slow
// subscriber drops events instead of blocking the others.
type Events interface {
	Subscribe(name string) <-chan Event
}

// Deps is what every feature receives. Bot is the viewer the bot itself uses
// for calls that belong to no one (the calendar, the dashboard).
type Deps struct {
	Cfg    Config
	Silo   Silo
	Bot    Viewer
	Cal    Calendar
	People People
	Prefs  Prefs
	Staff  Staff
	DC     Discord
	Store  Store
	Events Events
	Log    *slog.Logger
	Now    func() time.Time
}

// Feature is one self-contained slice of the bot. Adding a feature means
// adding a package and one line in main; nothing else changes.
type Feature interface {
	Name() string
	// Commands returns the slash commands this feature owns.
	Commands() []Command
	// Run does the feature's background work and returns when ctx ends.
	// Features with no background work block on ctx.Done.
	Run(ctx context.Context) error
}

// ComponentFeature is implemented by features that own buttons. The app
// routes a press to the feature whose Name is the CustomID prefix before ":".
type ComponentFeature interface {
	Feature
	HandleComponent(ctx context.Context, in *Interaction) error
}
