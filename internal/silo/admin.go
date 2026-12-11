package silo

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
)

type adminClient struct{ c *Client }

// Admin returns the part of the client that uses the admin key.
func (c *Client) Admin() core.SiloAdmin { return adminClient{c} }

// Accounts lists every Silo account with its NotCinema identity subject and primary profile.
func (a adminClient) Accounts(ctx context.Context) ([]core.Account, error) {
	var users []wireUser
	cursor := ""
	for {
		var w wireUsers
		q := url.Values{"limit": {"200"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		if _, err := a.c.admin(ctx, "list users", http.MethodGet, "/api/v2/admin/users", q, nil, &w); err != nil {
			return nil, err
		}
		users = append(users, w.Items...)
		if !w.Page.HasMore || w.Page.NextCursor == "" {
			break
		}
		cursor = w.Page.NextCursor
	}
	out := make([]core.Account, 0, len(users))
	for _, u := range users {
		acc := core.Account{SiloUserID: u.ID, Username: u.Username, Admin: u.Role == "admin", Enabled: u.Enabled}
		var ids wireIdentities
		base := "/api/v2/admin/users/" + url.PathEscape(u.ID)
		if _, err := a.c.admin(ctx, "user identities", http.MethodGet, base+"/identities", nil, nil, &ids); err != nil {
			return nil, err
		}
		for _, id := range ids.Items {
			if id.Issuer == issuer {
				acc.Subject = subjectOf(id.ExternalSubject)
				break
			}
		}
		var ps wireProfiles
		if _, err := a.c.admin(ctx, "user profiles", http.MethodGet, base+"/profiles", nil, nil, &ps); err != nil {
			return nil, err
		}
		for _, p := range ps.Items {
			if p.IsPrimary {
				acc.ProfileID = p.ID
				break
			}
		}
		out = append(out, acc)
	}
	return out, nil
}

// AllRequests returns up to 500 requests, newest first as Silo orders them.
func (a adminClient) AllRequests(ctx context.Context) ([]core.Request, error) {
	var out []core.Request
	cursor := ""
	for len(out) < maxAllReq {
		var w wireRequests
		q := url.Values{"limit": {"50"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		if _, err := a.c.admin(ctx, "all requests", http.MethodGet, "/api/v2/admin/requests", q, nil, &w); err != nil {
			return nil, err
		}
		out = append(out, requestsOf(w.Items)...)
		if !w.Page.HasMore || w.Page.NextCursor == "" {
			break
		}
		cursor = w.Page.NextCursor
	}
	if len(out) > maxAllReq {
		out = out[:maxAllReq]
	}
	return out, nil
}

// CreateRequestsKey makes the bot's requests-only key for one account. The
// secret is returned once and is not kept here.
func (a adminClient) CreateRequestsKey(ctx context.Context, userID string) (core.BotKey, string, error) {
	body := map[string]any{"user_id": userID, "label": botLabel, "scopes": []string{"requests"}}
	var w wireKey
	if _, err := a.c.admin(ctx, "create key", http.MethodPost, "/api/v2/admin/api-keys", nil, body, &w); err != nil {
		return core.BotKey{}, "", err
	}
	if w.ID == "" || w.Key == "" {
		return core.BotKey{}, "", fmt.Errorf("silo create key: incomplete answer: %w", core.ErrUnavailable)
	}
	return core.BotKey{ID: w.ID, UserID: userID, Label: botLabel}, w.Key, nil
}

// KeysOf lists the API keys of one account.
func (a adminClient) KeysOf(ctx context.Context, userID string) ([]core.BotKey, error) {
	var out []core.BotKey
	cursor := ""
	for range 20 {
		var w wireKeys
		q := url.Values{"limit": {"200"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		path := "/api/v2/admin/users/" + url.PathEscape(userID) + "/api-keys"
		if _, err := a.c.admin(ctx, "list keys", http.MethodGet, path, q, nil, &w); err != nil {
			return nil, err
		}
		for _, k := range w.Items {
			uid := k.UserID
			if uid == "" {
				uid = userID
			}
			out = append(out, core.BotKey{ID: k.ID, UserID: uid, Label: k.Label})
		}
		if !w.Page.HasMore || w.Page.NextCursor == "" {
			break
		}
		cursor = w.Page.NextCursor
	}
	return out, nil
}

// DeleteKey removes a key. A key that is already gone counts as done.
// Silo guards the delete with a precondition and answers 428 without
// If-Match; "*" deletes whatever revision the key is at. What may be deleted
// is decided before this call (label and owner checks in people).
func (a adminClient) DeleteKey(ctx context.Context, id string) error {
	hdr := http.Header{"If-Match": {"*"}}
	_, err := a.c.callH(ctx, "delete key", http.MethodDelete, "/api/v2/admin/api-keys/"+url.PathEscape(id), nil, a.c.adminKey, "", hdr, nil, nil)
	if errors.Is(err, core.ErrNotFound) {
		return nil
	}
	return err
}
