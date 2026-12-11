package requests

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
)

const (
	siteURL     = "https://notcinema.com"
	posterBase  = "https://image.tmdb.org/t/p/w342"
	maxResults  = 5
	maxSeasons  = 25
	maxQuery    = 100
	prefix      = "requests:"
	badQueryMsg = "Type a movie or show name (up to 100 characters)."
)

func watchButton(id core.ContentID) core.Button {
	return core.Button{Label: "Watch", URL: siteURL + "/item/" + string(id), Style: core.ButtonLink}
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
	if err != nil || n <= 0 || strconv.Itoa(n) != s {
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
		e := core.Embed{Title: truncate(titleOf(r), 256), Description: truncate(r.Overview, 250), Footer: r.StateLabel}
		if r.PosterPath != "" {
			e.Thumbnail = posterBase + r.PosterPath
		}
		m.Embeds = append(m.Embeds, e)
		var row []core.Button
		if r.ContentID != "" {
			row = append(row, watchButton(r.ContentID))
		}
		if r.Requestable {
			if _, ok := parseKind(string(r.Kind)); ok && r.TMDBID > 0 {
				row = append(row, core.Button{Label: "Request", CustomID: pickID(r.Kind, r.TMDBID), Style: core.ButtonPrimary})
			}
		}
		m.Rows = append(m.Rows, row)
	}
	return m
}

// missingSeasons are the seasons a person can still ask for.
func missingSeasons(ss []core.Season) []core.Season {
	var out []core.Season
	for _, s := range ss {
		if s.Availability != "available" && !s.Requested {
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
