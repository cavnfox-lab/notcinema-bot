package requests

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
)

const (
	siteURL     = "https://notcinema.com"
	posterBase  = "https://image.tmdb.org/t/p/w342"
	maxResults  = 5
	maxSeasons  = 25
	maxQuery    = 100
	maxLabel    = 80
	maxContent  = 2000
	maxTMDB     = 2147483647
	prefix      = "requests:"
	badQueryMsg = "Type a movie or show name (up to 100 characters)."
)

// watchButton and the Request button name their title, so a button never
// reads as belonging to another result. Labels stop at Discord's 80.
func watchButton(verb string, id core.ContentID, title string) core.Button {
	return core.Button{Label: truncate(strings.TrimSpace(verb+" "+title), maxLabel), URL: siteURL + "/item/" + string(id), Style: core.ButtonLink}
}

func requestsButton() core.Button {
	return core.Button{Label: "Your requests", URL: siteURL + "/requests", Style: core.ButtonLink}
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// cleanQuery applies the query rule: trimmed, 1 to 100 characters.
func cleanQuery(q string) (string, bool) {
	q = strings.TrimSpace(q)
	n := len([]rune(q))
	return q, n >= 1 && n <= maxQuery
}

func pickID(k core.Kind, tmdb int) string { return fmt.Sprintf("%spick:%s:%d", prefix, k, tmdb) }
func goID(tmdb int) string                { return fmt.Sprintf("%sgo:movie:%d", prefix, tmdb) }
func seasonsID(tmdb int) string           { return fmt.Sprintf("%sseasons:%d", prefix, tmdb) }

// parseKind accepts only the two known kinds.
func parseKind(s string) (core.Kind, bool) {
	switch core.Kind(s) {
	case core.KindMovie, core.KindShow:
		return core.Kind(s), true
	}
	return "", false
}

// parseTMDB accepts a positive decimal id and nothing else.
func parseTMDB(s string) (int, bool) {
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 || n > maxTMDB || strconv.Itoa(n) != s {
		return 0, false
	}
	return n, true
}

func titleOf(r core.SearchResult) string {
	if r.Year > 0 {
		return fmt.Sprintf("%s (%d)", r.Name, r.Year)
	}
	return r.Name
}

// resultsMessage shows up to five titles, one button row each in the same
// order as the embeds.
func resultsMessage(rs []core.SearchResult) core.Message {
	if len(rs) == 0 {
		return core.Message{Content: "No matches. Try another title."}
	}
	rs = rs[:min(len(rs), maxResults)]
	var m core.Message
	for _, r := range rs {
		e := core.Embed{Title: truncate(titleOf(r), 256), Description: truncate(r.Overview, 250), Footer: searchFooter(r)}
		if r.PosterPath != "" {
			e.Thumbnail = posterBase + r.PosterPath
		}
		m.Embeds = append(m.Embeds, e)
		var row []core.Button
		if r.ContentID != "" {
			row = append(row, watchButton("Watch", r.ContentID, titleOf(r)))
		}
		if r.Requestable {
			if _, ok := parseKind(string(r.Kind)); ok && r.TMDBID > 0 {
				row = append(row, core.Button{Label: truncate("Request "+titleOf(r), maxLabel), CustomID: pickID(r.Kind, r.TMDBID), Style: core.ButtonPrimary})
			}
		}
		m.Rows = append(m.Rows, row)
	}
	return m
}

// missingSeasons are the seasons a person can still ask for.
func missingSeasons(ss []core.Season) []core.Season {
	var out []core.Season
	seen := map[int]bool{}
	for _, s := range ss {
		if s.Availability != "available" && !s.Requested && !seen[s.Number] {
			seen[s.Number] = true
			out = append(out, s)
		}
	}
	return out
}

func seasonMenu(r core.SearchResult, missing []core.Season) core.Message {
	missing = missing[:min(len(missing), maxSeasons)]
	sel := &core.Select{CustomID: seasonsID(r.TMDBID), Placeholder: "Pick seasons", Max: len(missing)}
	for _, s := range missing {
		label := s.Name
		if label == "" {
			label = fmt.Sprintf("Season %d", s.Number)
		}
		if s.Episodes > 0 {
			label += fmt.Sprintf(" · %d episodes", s.Episodes)
		}
		sel.Options = append(sel.Options, core.SelectOption{Label: truncate(label, 100), Value: strconv.Itoa(s.Number)})
	}
	return core.Message{Content: "Which seasons of **" + r.Name + "** do you want?", Select: sel}
}

// clipLines joins lines with newlines, dropping whole trailing lines that
// would pass max characters.
func clipLines(lines []string, max int) string {
	var b strings.Builder
	for i, l := range lines {
		add := l
		if i > 0 {
			add = "\n" + l
		}
		if utf8.RuneCountInString(b.String())+utf8.RuneCountInString(add) > max {
			break
		}
		b.WriteString(add)
	}
	if b.Len() == 0 && len(lines) > 0 {
		return truncate(lines[0], max)
	}
	return b.String()
}

// statusParts is what /status shows after a request's title: the plugin's
// own wording while Silo sends it (it replaces the generic processing state),
// otherwise Silo's state in a few words, then the reason a request was
// declined or withdrawn. Callers run each part through core.Clean.
func statusParts(r core.Request) []string {
	var parts []string
	if r.Label != "" {
		parts = append(parts, r.Label, r.Detail)
	} else {
		parts = append(parts, stateText(requestState(r)))
	}
	if r.Outcome == core.OutcomeDeclined || r.Outcome == core.OutcomeCancelled {
		parts = append(parts, r.OutcomeReason)
	}
	return parts
}

// requestState is Silo's state, worked out from outcome and status when an
// older Silo leaves it out.
func requestState(r core.Request) string {
	switch {
	case r.State != "":
		return r.State
	case r.Outcome != "" && r.Outcome != core.OutcomeActive:
		return string(r.Outcome)
	}
	switch r.Status {
	case core.StatusQueued, core.StatusDownloading:
		return "processing"
	case core.StatusCompleted:
		return "available"
	}
	return string(r.Status)
}

// stateText puts one of Silo's request states in a member's words.
func stateText(state string) string {
	switch state {
	case "pending":
		return "Waiting for approval"
	case "approved":
		return "Approved"
	case "processing":
		return "Being added"
	case "partially_available":
		return "Partly on NotCinema"
	case "available":
		return "On NotCinema"
	case "declined":
		return "Declined"
	case "cancelled":
		return "Cancelled"
	case "failed":
		return "Could not be added"
	}
	return humanize(state)
}

// reasonText puts Silo's reason a title cannot be requested in a member's words.
func reasonText(reason string) string {
	switch reason {
	case "already_available":
		return "On NotCinema"
	case "already_requested":
		return "Already requested"
	}
	return humanize(reason)
}

// humanize turns an unknown code such as "quota_exceeded" into "Quota exceeded".
func humanize(code string) string {
	code = strings.TrimSpace(strings.ReplaceAll(code, "_", " "))
	if code == "" {
		return ""
	}
	r := []rune(code)
	return strings.ToUpper(string(r[0])) + string(r[1:])
}

// searchFooter is the line under a search result: the plugin's wording when
// sent, else the request's state, else why it cannot be requested.
func searchFooter(r core.SearchResult) string {
	switch {
	case r.StateLabel != "":
		return core.Clean(r.StateLabel)
	case r.State != "":
		return core.Clean(stateText(r.State))
	case !r.Requestable && r.Reason != "":
		return core.Clean(reasonText(r.Reason))
	}
	return ""
}
