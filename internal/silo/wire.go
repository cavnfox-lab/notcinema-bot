package silo

import (
	"strings"
	"time"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
)

type wireWording struct {
	Detail string `json:"detail"`
	Label  string `json:"label"`
}

type wireState struct {
	Requestable bool        `json:"requestable"`
	State       string      `json:"state"`
	Reason      string      `json:"reason"`
	Wording     wireWording `json:"wording"`
}

type wireResult struct {
	TMDBID           int       `json:"tmdb_id"`
	MediaType        string    `json:"media_type"`
	Title            string    `json:"title"`
	Year             int       `json:"year"`
	Overview         string    `json:"overview"`
	PosterPath       string    `json:"poster_path"`
	LibraryContentID string    `json:"library_content_id"`
	Availability     string    `json:"availability"`
	Request          wireState `json:"request"`
}

type wireSearch struct {
	Results []wireResult `json:"results"`
}

type wireSeason struct {
	Number       int    `json:"season_number"`
	Name         string `json:"name"`
	EpisodeCount int    `json:"episode_count"`
	Availability string `json:"availability"`
	Requested    bool   `json:"requested"`
}

type wireDetail struct {
	wireResult
	Seasons []wireSeason `json:"seasons"`
}

type wireRequest struct {
	ID               string      `json:"id"`
	UserID           string      `json:"requested_by_user_id"`
	TMDBID           int         `json:"tmdb_id"`
	MediaType        string      `json:"media_type"`
	Title            string      `json:"title"`
	Year             int         `json:"year"`
	Seasons          []int       `json:"seasons"`
	Status           string      `json:"status"`
	Outcome          string      `json:"outcome"`
	State            string      `json:"state"`
	OutcomeReason    string      `json:"outcome_reason"`
	LibraryContentID string      `json:"library_content_id"`
	UpdatedAt        time.Time   `json:"updated_at"`
	Wording          wireWording `json:"wording"`
}

type wirePage struct {
	HasMore    bool   `json:"has_more"`
	NextCursor string `json:"next_cursor"`
}

type wireRequests struct {
	Items []wireRequest `json:"items"`
	Page  wirePage      `json:"page"`
}

type wireItem struct {
	ContentID       string    `json:"content_id"`
	SeriesID        string    `json:"series_id"`
	Type            string    `json:"type"`
	Title           string    `json:"title"`
	SeriesTitle     string    `json:"series_title"`
	Year            int       `json:"year"`
	PosterURL       string    `json:"poster_url"`
	SeriesPosterURL string    `json:"series_poster_url"`
	AddedAt         time.Time `json:"added_at"`
}

type wireItems struct {
	Items []wireItem `json:"items"`
}

type wireUser struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role"`
	Enabled  bool   `json:"enabled"`
}

type wireUsers struct {
	Items []wireUser `json:"items"`
	Page  wirePage   `json:"page"`
}

type wireIdentity struct {
	Issuer          string `json:"issuer"`
	ExternalSubject string `json:"external_subject"`
}

type wireIdentities struct {
	Items []wireIdentity `json:"items"`
}

type wireProfile struct {
	ID        string `json:"id"`
	IsPrimary bool   `json:"is_primary"`
}

type wireProfiles struct {
	Items []wireProfile `json:"items"`
}

type wireKey struct {
	ID     string `json:"id"`
	UserID string `json:"user_id"`
	Label  string `json:"label"`
	Key    string `json:"key"`
}

type wireKeys struct {
	Items []wireKey `json:"items"`
	Page  wirePage  `json:"page"`
}

type wireProblem struct {
	Title  string `json:"title"`
	Detail string `json:"detail"`
}

// Silo's request media types (requests.go: "movie or series").
const (
	wireMovie  = "movie"
	wireSeries = "series"
)

// kindOf maps Silo's media type; ok is false for anything but movie or series.
func kindOf(mediaType string) (core.Kind, bool) {
	switch mediaType {
	case wireMovie:
		return core.KindMovie, true
	case wireSeries:
		return core.KindShow, true
	}
	return "", false
}

func wireType(k core.Kind) string {
	if k == core.KindShow {
		return wireSeries
	}
	return wireMovie
}

func (w wireResult) toCore() core.SearchResult {
	k, _ := kindOf(w.MediaType)
	return core.SearchResult{
		TMDBID: w.TMDBID, Kind: k, Name: w.Title, Year: w.Year,
		Overview: w.Overview, PosterPath: w.PosterPath,
		ContentID: core.ContentID(w.LibraryContentID), Availability: w.Availability,
		Requestable: w.Request.Requestable, StateLabel: w.Request.Wording.Label,
		State: w.Request.State, Reason: w.Request.Reason,
	}
}

func (w wireRequest) toCore() core.Request {
	out := w.Outcome
	if out == "" {
		out = string(core.OutcomeActive)
	}
	// A request of a type the bot does not know keeps an empty Kind; it is
	// still the person's request, so it is not dropped.
	k, _ := kindOf(w.MediaType)
	return core.Request{
		ID: w.ID, UserID: w.UserID, TMDBID: w.TMDBID, Kind: k,
		Name: w.Title, Year: w.Year, Seasons: w.Seasons,
		Status: core.RequestStatus(w.Status), Outcome: core.RequestOutcome(out),
		State: w.State, OutcomeReason: w.OutcomeReason, Label: w.Wording.Label, Detail: w.Wording.Detail,
		ContentID: core.ContentID(w.LibraryContentID), UpdatedAt: w.UpdatedAt,
	}
}

// toCore maps a catalog card; ok is false for types the bot does not show.
// A season or episode card stands for its show: it takes the show's id, name
// and poster, and is left out when the card does not name its show, so a line
// never reads "Season 2" or an episode title (ruling R23).
func (w wireItem) toCore() (core.NewItem, bool) {
	it := core.NewItem{
		ContentID: core.ContentID(w.ContentID), SeriesID: core.ContentID(w.SeriesID),
		Name: w.Title, Year: w.Year, PosterURL: w.PosterURL, AddedAt: w.AddedAt,
	}
	switch w.Type {
	case "movie":
		it.Kind = core.KindMovie
	case "series":
		it.Kind = core.KindShow
	case "season", "episode":
		if w.SeriesID == "" || strings.TrimSpace(w.SeriesTitle) == "" {
			return core.NewItem{}, false
		}
		it.Kind = core.KindShow
		it.Name = w.SeriesTitle
		if w.SeriesPosterURL != "" {
			it.PosterURL = w.SeriesPosterURL
		}
	default:
		return core.NewItem{}, false
	}
	return it, true
}

// subjectOf is the part of "issuer|uuid" after the last bar, lowercased.
func subjectOf(external string) string {
	if i := strings.LastIndex(external, "|"); i >= 0 {
		external = external[i+1:]
	}
	return strings.ToLower(external)
}
