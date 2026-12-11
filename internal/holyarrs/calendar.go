// Package holyarrs is the read-only adapter for HolyArrs's calendar. It
// implements core.Calendar and makes no other call.
package holyarrs

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
)

const (
	timeout       = 15 * time.Second
	maxBody       = 4 << 20
	maxImage      = 8 << 20
	artworkPrefix = "/api/v1/artwork/"
	tmdbImages    = "https://image.tmdb.org/t/p/"
	tmdbArtwork   = artworkPrefix + "tmdb/"
	tmdbPoster    = "w500"
)

// Client talks to one HolyArrs server.
type Client struct {
	base *url.URL
	key  string
	hc   *http.Client
	now  func() time.Time
}

// New returns a client for the HolyArrs at baseURL. A nil hc gets a 15 s
// timeout; a given one is copied and capped at 15 s.
func New(baseURL, key string, hc *http.Client) *Client {
	var c http.Client
	if hc != nil {
		c = *hc
	}
	if c.Timeout == 0 || c.Timeout > timeout {
		c.Timeout = timeout
	}
	u, _ := url.Parse(strings.TrimRight(baseURL, "/"))
	if u == nil {
		u = &url.URL{}
	}
	return &Client{base: u, key: key, hc: &c, now: time.Now}
}

// get performs one GET. Errors name the operation, never the key.
func (c *Client) get(ctx context.Context, op, path string, q url.Values, limit int64) ([]byte, http.Header, error) {
	u := *c.base
	u.Path = strings.TrimRight(u.Path, "/") + path
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, nil, fmt.Errorf("holyarrs %s: %w", op, core.ErrUnavailable)
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	resp, err := c.hc.Do(req)
	if err != nil {
		// Not wrapped: the transport error carries the URL.
		return nil, nil, fmt.Errorf("holyarrs %s: %w", op, core.ErrUnavailable)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, nil, fmt.Errorf("holyarrs %s: %w", op, core.ErrNotFound)
	case resp.StatusCode == http.StatusTooManyRequests:
		return nil, nil, fmt.Errorf("holyarrs %s: %w", op, core.ErrRateLimited)
	case resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode >= 500:
		return nil, nil, fmt.Errorf("holyarrs %s: %w (status %d)", op, core.ErrUnavailable, resp.StatusCode)
	case resp.StatusCode/100 != 2:
		return nil, nil, fmt.Errorf("holyarrs %s: status %d", op, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, nil, fmt.Errorf("holyarrs %s: %w", op, core.ErrUnavailable)
	}
	if int64(len(b)) > limit {
		return nil, nil, fmt.Errorf("holyarrs %s: %w", op, core.ErrTooLarge)
	}
	return b, resp.Header, nil
}

// Upcoming lists movies and episodes released from today (UTC) for days days,
// soonest first. Albums are dropped.
func (c *Client) Upcoming(ctx context.Context, days int) ([]core.CalendarItem, error) {
	days = min(max(days, 1), 366)
	from := c.now().UTC().Truncate(24 * time.Hour)
	q := url.Values{"from": {from.Format("2006-01-02")}, "to": {from.AddDate(0, 0, days).Format("2006-01-02")}, "titles": {"all"}}
	data, _, err := c.get(ctx, "calendar", "/api/v1/calendar", q, maxBody)
	if err != nil {
		return nil, err
	}
	var out struct {
		Dates []struct {
			Name        string   `json:"name"`
			Year        flexInt  `json:"year"`
			Kind        string   `json:"kind"`
			Date        flexTime `json:"date"`
			Season      *flexInt `json:"season"`
			Episode     *flexInt `json:"episode"`
			EpisodeName string   `json:"episode_name"`
			Poster      string   `json:"poster"`
		} `json:"dates"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("holyarrs calendar: bad answer: %w", core.ErrUnavailable)
	}
	items := make([]core.CalendarItem, 0, len(out.Dates))
	for _, d := range out.Dates {
		it := core.CalendarItem{Name: d.Name, Year: int(d.Year), Kind: core.KindMovie, Date: d.Date.Time, PosterRef: posterRef(d.Poster)}
		switch d.Kind {
		case "episode":
			it.Kind = core.KindShow
			if d.Season != nil && d.Episode != nil {
				it.Label = fmt.Sprintf("S%02dE%02d", int64(*d.Season), int64(*d.Episode))
			}
			if d.EpisodeName != "" {
				if it.Label != "" {
					it.Label += " · "
				}
				it.Label += d.EpisodeName
			}
		case "cinema", "digital", "physical":
		default:
			continue
		}
		items = append(items, it)
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Date.Before(items[j].Date) })
	return items, nil
}

// Image returns the picture a CalendarItem.PosterRef names, at most 8 MB.
// Anything that is not one of HolyArrs's artwork paths gives core.ErrNotFound
// without a call.
func (c *Client) Image(ctx context.Context, ref string) ([]byte, string, error) {
	if storedArtwork(ref) == "" {
		return nil, "", fmt.Errorf("holyarrs image: %w", core.ErrNotFound)
	}
	b, h, err := c.get(ctx, "image", ref, nil, maxImage)
	if err != nil {
		return nil, "", err
	}
	ct := h.Get("Content-Type")
	if ct == "" {
		ct = http.DetectContentType(b)
	}
	return b, ct, nil
}

// storedArtwork keeps s only when it is a plain /api/v1/artwork/<name> path.
func storedArtwork(s string) string {
	if !strings.HasPrefix(s, artworkPrefix) || len(s) == len(artworkPrefix) || len(s) > 300 ||
		strings.ContainsAny(s, "?#\\ ") || strings.Contains(s, "..") {
		return ""
	}
	return s
}

// posterRef is a stored picture path, or a TMDB link read through HolyArrs's
// own TMDB route. "" for anything else.
func posterRef(s string) string {
	if a := storedArtwork(s); a != "" {
		return a
	}
	rest, ok := strings.CutPrefix(s, tmdbImages)
	if !ok {
		return ""
	}
	size, file, ok := strings.Cut(rest, "/")
	if !ok || !tmdbSizes[size] || !tmdbFile(file) {
		return ""
	}
	if size == "original" {
		size = tmdbPoster
	}
	return tmdbArtwork + size + "/" + file
}

var tmdbSizes = map[string]bool{"w92": true, "w154": true, "w185": true, "w300": true, "w342": true,
	"w500": true, "w780": true, "w1280": true, "h632": true, "original": true}

func tmdbFile(f string) bool {
	if len(f) < 5 || len(f) > 80 {
		return false
	}
	stem, ext, ok := strings.Cut(f, ".")
	if !ok || stem == "" || (ext != "jpg" && ext != "png" && ext != "webp") {
		return false
	}
	for _, r := range stem {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// flexInt is a whole number sent as a number or as text; anything else is 0.
type flexInt int64

func (f *flexInt) UnmarshalJSON(b []byte) error {
	*f = 0
	s := strings.Trim(strings.TrimSpace(string(b)), `"`)
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		*f = flexInt(n)
	} else if x, err := strconv.ParseFloat(s, 64); err == nil && x > -1e18 && x < 1e18 {
		*f = flexInt(x)
	}
	return nil
}

// flexTime is an RFC 3339 time or a plain day; anything else is the zero time.
type flexTime struct{ time.Time }

func (f *flexTime) UnmarshalJSON(b []byte) error {
	s := strings.Trim(strings.TrimSpace(string(b)), `"`)
	f.Time = time.Time{}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			f.Time = t.UTC()
			break
		}
	}
	return nil
}

var _ core.Calendar = (*Client)(nil)
