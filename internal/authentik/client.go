// Package authentik is the adapter for authentik's v3 API. It implements
// core.Identity: which Discord account belongs to which authentik user.
package authentik

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
)

const (
	timeout  = 15 * time.Second
	maxBody  = 4 << 20
	maxPages = 20
	pageSize = "100"
)

// Client talks to one authentik server.
type Client struct {
	base  *url.URL
	token string
	hc    *http.Client
}

// New returns a client for the authentik at baseURL. A nil hc gets a 15 s
// timeout; a given one is copied and capped at 15 s.
func New(baseURL, token string, hc *http.Client) *Client {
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
	return &Client{base: u, token: token, hc: &c}
}

type page struct {
	Pagination struct {
		Next int `json:"next"`
	} `json:"pagination"`
	Results []json.RawMessage `json:"results"`
}

// each walks every page of a list, following pagination.next, at most
// maxPages pages. Errors name the operation, never the token.
func (c *Client) each(ctx context.Context, op, path string, q url.Values, fn func(json.RawMessage) error) error {
	next := 1
	for n := 0; next != 0; n++ {
		if n >= maxPages {
			return fmt.Errorf("authentik %s: too many pages: %w", op, core.ErrUnavailable)
		}
		u := *c.base
		u.Path = strings.TrimRight(u.Path, "/") + path
		qq := url.Values{"page_size": {pageSize}, "page": {strconv.Itoa(next)}}
		for k, v := range q {
			qq[k] = v
		}
		u.RawQuery = qq.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return fmt.Errorf("authentik %s: %w", op, core.ErrUnavailable)
		}
		req.Header.Set("Authorization", "Bearer "+c.token)
		req.Header.Set("Accept", "application/json")
		resp, err := c.hc.Do(req)
		if err != nil {
			return fmt.Errorf("authentik %s: %w", op, core.ErrUnavailable)
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
		resp.Body.Close()
		if err != nil {
			return fmt.Errorf("authentik %s: %w", op, core.ErrUnavailable)
		}
		if resp.StatusCode/100 != 2 {
			return fmt.Errorf("authentik %s: %w (status %d)", op, core.ErrUnavailable, resp.StatusCode)
		}
		var p page
		if err := json.Unmarshal(data, &p); err != nil {
			return fmt.Errorf("authentik %s: bad answer: %w", op, core.ErrUnavailable)
		}
		for _, r := range p.Results {
			if err := fn(r); err != nil {
				return fmt.Errorf("authentik %s: bad answer: %w", op, core.ErrUnavailable)
			}
		}
		next = p.Pagination.Next
	}
	return nil
}

// DiscordLinks maps Discord user id to the lowercased uuid of the active
// authentik user who linked it.
func (c *Client) DiscordLinks(ctx context.Context) (map[string]string, error) {
	type conn struct {
		User       int    `json:"user"`
		Identifier string `json:"identifier"`
	}
	var conns []conn
	err := c.each(ctx, "discord connections", "/api/v3/sources/user_connections/oauth/",
		url.Values{"source__slug": {"discord"}}, func(r json.RawMessage) error {
			var x conn
			if err := json.Unmarshal(r, &x); err != nil {
				return err
			}
			conns = append(conns, x)
			return nil
		})
	if err != nil {
		return nil, err
	}
	uuids := map[int]string{}
	err = c.each(ctx, "users", "/api/v3/core/users/", nil, func(r json.RawMessage) error {
		var u struct {
			PK     int    `json:"pk"`
			UUID   string `json:"uuid"`
			Active bool   `json:"is_active"`
		}
		if err := json.Unmarshal(r, &u); err != nil {
			return err
		}
		if u.Active && u.UUID != "" {
			uuids[u.PK] = strings.ToLower(u.UUID)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	dup := map[string]bool{}
	for _, x := range conns {
		id, ok := uuids[x.User]
		if !ok || x.Identifier == "" || dup[x.Identifier] {
			continue
		}
		if prev, seen := out[x.Identifier]; seen && prev != id {
			delete(out, x.Identifier)
			dup[x.Identifier] = true
			slog.Warn("authentik: Discord id linked to two users, ignoring it", "discord_id", x.Identifier)
			continue
		}
		out[x.Identifier] = id
	}
	return out, nil
}

var _ core.Identity = (*Client)(nil)
