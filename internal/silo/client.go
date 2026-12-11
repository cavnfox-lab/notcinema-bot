// Package silo is the adapter for Silo's v2 HTTP API. It implements core.Silo
// (called with a person's Viewer) and core.SiloAdmin (called with the admin key).
package silo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
)

const (
	timeout   = 15 * time.Second
	maxBody   = 4 << 20
	maxImage  = 8 << 20
	issuer    = "https://account.notcinema.com/application/o/silo/"
	botLabel  = "NotCinema Discord bot"
	maxAllReq = 500
	// maxCatalogPage is the largest page GET /api/v2/catalog answers.
	maxCatalogPage = 200
)

// Client talks to one Silo server.
type Client struct {
	base     *url.URL
	adminKey string
	hc       *http.Client
	now      func() time.Time
}

// New returns a client for the Silo at baseURL. A nil hc gets a 15 s timeout;
// a given one is copied and capped at 15 s.
func New(baseURL, adminKey string, hc *http.Client) *Client {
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
	return &Client{base: u, adminKey: adminKey, hc: &c, now: time.Now}
}

type retryErr struct {
	error
	after time.Duration
}

func (r retryErr) Unwrap() error             { return r.error }
func (r retryErr) RetryAfter() time.Duration { return r.after }

// call performs one request. Errors name the operation, never a key.
func (c *Client) call(ctx context.Context, op, method, path string, q url.Values, key, profile string, body, out any) (int, error) {
	return c.callH(ctx, op, method, path, q, key, profile, nil, body, out)
}

// callH is call with extra request headers (for example If-Match).
func (c *Client) callH(ctx context.Context, op, method, path string, q url.Values, key, profile string, hdr http.Header, body, out any) (int, error) {
	u := *c.base
	u.Path = strings.TrimRight(u.Path, "/") + path
	u.RawQuery = q.Encode()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, fmt.Errorf("silo %s: %w", op, err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return 0, fmt.Errorf("silo %s: %w", op, core.ErrUnavailable)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if profile != "" {
		req.Header.Set("X-Profile-Id", profile)
	}
	for k, vs := range hdr {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		// The transport error can carry the URL but never headers; do not
		// wrap it anyway.
		return 0, fmt.Errorf("silo %s: %w", op, core.ErrUnavailable)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return resp.StatusCode, fmt.Errorf("silo %s: %w", op, core.ErrUnavailable)
	}
	if resp.StatusCode/100 != 2 {
		return resp.StatusCode, statusErr(op, resp, data)
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.StatusCode, fmt.Errorf("silo %s: bad answer: %w", op, core.ErrUnavailable)
		}
	}
	return resp.StatusCode, nil
}

// httpErr keeps the status and body of a refusal for callers that read them.
type httpErr struct {
	error
	code   int
	data   []byte
	header http.Header
}

func (h httpErr) Unwrap() error { return h.error }

func statusErr(op string, resp *http.Response, data []byte) error {
	err := statusErr1(op, resp)
	return httpErr{err, resp.StatusCode, data, resp.Header}
}

func statusErr1(op string, resp *http.Response) error {
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return fmt.Errorf("silo %s: %w", op, core.ErrNotFound)
	case resp.StatusCode == http.StatusTooManyRequests:
		secs, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		return retryErr{fmt.Errorf("silo %s: %w", op, core.ErrRateLimited), time.Duration(max(secs, 0)) * time.Second}
	case resp.StatusCode >= 500, resp.StatusCode == 401:
		return fmt.Errorf("silo %s: %w (status %d)", op, core.ErrUnavailable, resp.StatusCode)
	}
	return fmt.Errorf("silo %s: status %d", op, resp.StatusCode)
}

func problemText(data []byte) string {
	var p wireProblem
	_ = json.Unmarshal(data, &p)
	if p.Detail != "" {
		return p.Detail
	}
	return p.Title
}

func (c *Client) get(ctx context.Context, op, path string, q url.Values, v core.Viewer, out any) error {
	_, err := c.call(ctx, op, http.MethodGet, path, q, v.Key, v.ProfileID, nil, out)
	return err
}

func (c *Client) admin(ctx context.Context, op, method, path string, q url.Values, body, out any) (int, error) {
	return c.call(ctx, op, method, path, q, c.adminKey, "", body, out)
}

// Search finds titles by name.
func (c *Client) Search(ctx context.Context, v core.Viewer, q string) ([]core.SearchResult, error) {
	var w wireSearch
	if err := c.get(ctx, "search", "/api/v2/requests/search", url.Values{"q": {q}}, v, &w); err != nil {
		return nil, err
	}
	out := make([]core.SearchResult, 0, len(w.Results))
	for _, r := range w.Results {
		if _, ok := kindOf(r.MediaType); !ok {
			continue // not a movie or series: nothing the bot can offer
		}
		out = append(out, r.toCore())
	}
	return out, nil
}

// Detail returns one title and its seasons (specials dropped).
func (c *Client) Detail(ctx context.Context, v core.Viewer, k core.Kind, tmdbID int) (core.SearchResult, []core.Season, error) {
	var w wireDetail
	path := "/api/v2/requests/detail/" + wireType(k) + "/" + strconv.Itoa(tmdbID)
	if err := c.get(ctx, "detail", path, nil, v, &w); err != nil {
		return core.SearchResult{}, nil, err
	}
	// TMDB movie and series ids overlap: never pass on a title of another type.
	if got, ok := kindOf(w.MediaType); !ok || got != k {
		return core.SearchResult{}, nil, fmt.Errorf("silo detail: asked for %s, got %q: %w", wireType(k), w.MediaType, core.ErrUnavailable)
	}
	res := w.wireResult.toCore()
	var seasons []core.Season
	for _, s := range w.Seasons {
		if s.Number == 0 {
			continue
		}
		seasons = append(seasons, core.Season{Number: s.Number, Name: s.Name, Episodes: s.EpisodeCount, Availability: s.Availability, Requested: s.Requested})
	}
	return res, seasons, nil
}

// CreateRequest asks for a title. Refusals a person can act on come back as core.Refused.
func (c *Client) CreateRequest(ctx context.Context, v core.Viewer, r core.NewRequest) (core.Request, error) {
	body := map[string]any{
		"media_type": wireType(r.Kind), "tmdb_id": r.TMDBID, "title": r.Name,
		"year": r.Year, "poster_path": r.PosterPath,
	}
	if r.Kind == core.KindShow {
		body["seasons"] = r.Seasons
	}
	var w wireRequest
	_, err := c.call(ctx, "create request", http.MethodPost, "/api/v2/requests", nil, v.Key, v.ProfileID, body, &w)
	if err != nil {
		var h httpErr
		if errors.As(err, &h) && (h.code == 409 || h.code == 422 || h.code == 403) {
			msg := problemText(h.data)
			if msg == "" {
				msg = "Silo refused the request."
			}
			return core.Request{}, core.Refused{Message: msg}
		}
		// Over quota Silo answers 429 with its own text and no Retry-After;
		// its general rate limiter sends Retry-After and stays a rate limit.
		if errors.As(err, &h) && h.code == http.StatusTooManyRequests && h.header.Get("Retry-After") == "" {
			if msg := problemText(h.data); strings.HasPrefix(msg, "Request quota exceeded") {
				return core.Request{}, core.Refused{Message: msg}
			}
		}
		return core.Request{}, err
	}
	return w.toCore(), nil
}

// MyRequests lists the viewer's own requests.
func (c *Client) MyRequests(ctx context.Context, v core.Viewer, limit int) ([]core.Request, error) {
	var w wireRequests
	q := url.Values{"limit": {strconv.Itoa(min(max(limit, 1), 50))}}
	if err := c.get(ctx, "my requests", "/api/v2/requests/mine", q, v, &w); err != nil {
		return nil, err
	}
	return requestsOf(w.Items), nil
}

func requestsOf(in []wireRequest) []core.Request {
	out := make([]core.Request, 0, len(in))
	for _, r := range in {
		out = append(out, r.toCore())
	}
	return out
}

// RecentlyAdded lists the movies and shows added to the library in the last
// days, newest first, at most limit (Silo caps a page at 200). It reads the
// catalog browse, GET /api/v2/catalog, which a key scoped catalog:read may
// call; /recommendations/recently-added is refused for every scoped key and
// also hides what the bot's own profile has watched. A show's date is when it
// first reached the library (the catalog's added_at), so a show is new once.
func (c *Client) RecentlyAdded(ctx context.Context, v core.Viewer, days, limit int) ([]core.NewItem, error) {
	var w wireItems
	q := url.Values{
		"type": {"video"}, "sort": {"-added_at"}, "skip_total": {"true"},
		"limit": {strconv.Itoa(min(max(limit, 1), maxCatalogPage))},
	}
	if err := c.get(ctx, "recently added", "/api/v2/catalog", q, v, &w); err != nil {
		return nil, err
	}
	cutoff := c.now().Add(-time.Duration(max(days, 0)) * 24 * time.Hour)
	out := make([]core.NewItem, 0, len(w.Items))
	for _, it := range w.Items {
		// No date means the window cannot be applied: leave it out.
		if it.AddedAt.IsZero() || (days > 0 && it.AddedAt.Before(cutoff)) {
			continue
		}
		if item, ok := it.toCore(); ok {
			out = append(out, item)
		}
	}
	return out, nil
}

// Image fetches a poster. Only Silo's own host is fetched from, and only an
// unsigned URL gets the key; the answer is capped at 8 MiB (core.ErrTooLarge
// beyond that).
func (c *Client) Image(ctx context.Context, v core.Viewer, raw string) ([]byte, string, error) {
	ref, err := url.Parse(raw)
	if err != nil {
		return nil, "", fmt.Errorf("silo image: %w", core.ErrNotFound)
	}
	u := c.base.ResolveReference(ref)
	if u.Host != c.base.Host {
		return nil, "", fmt.Errorf("silo image: %w", core.ErrNotFound)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", fmt.Errorf("silo image: %w", core.ErrUnavailable)
	}
	// Silo's poster URLs are presigned (exp and sig) and served by a public
	// route that no key scope lists: send them no credentials at all.
	if u.Query().Get("sig") == "" {
		req.Header.Set("Authorization", "Bearer "+v.Key)
		if v.ProfileID != "" {
			req.Header.Set("X-Profile-Id", v.ProfileID)
		}
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("silo image: %w", core.ErrUnavailable)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, "", statusErr("image", resp, nil)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxImage+1))
	if err != nil {
		return nil, "", fmt.Errorf("silo image: %w", core.ErrUnavailable)
	}
	if len(data) > maxImage {
		return nil, "", fmt.Errorf("silo image: %w", core.ErrTooLarge)
	}
	return data, resp.Header.Get("Content-Type"), nil
}
