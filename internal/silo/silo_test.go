package silo

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
)

const (
	adminKey = "ADMIN-KEY-SECRET"
	userKey  = "USER-KEY-SECRET"
)

var viewer = core.Viewer{Key: userKey, ProfileID: "p1"}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func serve(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return New(s.URL, adminKey, nil)
}

func reply(t *testing.T, w http.ResponseWriter, name string) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(fixture(t, name))
}

func TestSearch_MapsResults(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/requests/search" || r.URL.Query().Get("q") != "breaking" {
			t.Errorf("bad request %s", r.URL)
		}
		if r.Header.Get("Authorization") != "Bearer "+userKey || r.Header.Get("X-Profile-Id") != "p1" {
			t.Errorf("bad auth headers")
		}
		reply(t, w, "search.json")
	})
	got, err := c.Search(context.Background(), viewer, "breaking")
	// Silo's media types are movie and series; anything else is skipped.
	if err != nil || len(got) != 2 {
		t.Fatalf("got %v, %v", got, err)
	}
	if got[0].Kind != core.KindShow || got[0].ContentID != "abc" || got[0].TMDBID != 1396 || got[0].Requestable {
		t.Fatalf("show = %+v", got[0])
	}
	if got[1].Kind != core.KindMovie || got[1].ContentID != "" || !got[1].Requestable {
		t.Fatalf("movie = %+v", got[1])
	}
}

func TestDetail_DropsSpecials(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/requests/detail/series/1396" {
			t.Errorf("path %s", r.URL.Path)
		}
		reply(t, w, "detail.json")
	})
	res, seasons, err := c.Detail(context.Background(), viewer, core.KindShow, 1396)
	if err != nil {
		t.Fatal(err)
	}
	if res.Kind != core.KindShow || len(seasons) != 2 || seasons[0].Number != 1 || seasons[1].Number != 2 || !seasons[1].Requested || seasons[0].Episodes != 7 {
		t.Fatalf("res %+v seasons %+v", res, seasons)
	}
}

func TestCreateRequest_ShowSendsSeasons(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		if r.Method != "POST" || m["media_type"] != "series" || !strings.Contains(string(b), `"seasons":[2]`) || m["tmdb_id"] != float64(1396) {
			t.Errorf("body %s", b)
		}
		if r.Header.Get("X-Profile-Id") != "p1" {
			t.Errorf("profile header %q", r.Header.Get("X-Profile-Id"))
		}
		w.WriteHeader(201)
		reply(t, w, "request_created.json")
	})
	got, err := c.CreateRequest(context.Background(), viewer, core.NewRequest{Kind: core.KindShow, TMDBID: 1396, Name: "Breaking Bad", Year: 2008, Seasons: []int{2}})
	if err != nil || got.ID != "r1" || got.Status != core.StatusPending || got.Outcome != core.OutcomeActive || got.Kind != core.KindShow {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestDetail_MovieKind(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/requests/detail/movie/603" {
			t.Errorf("path %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"media_type":"movie","tmdb_id":603,"title":"The Matrix","availability":"missing","request":{"requestable":true},"seasons":[]}`))
	})
	res, _, err := c.Detail(context.Background(), viewer, core.KindMovie, 603)
	if err != nil || res.Kind != core.KindMovie || res.Name != "The Matrix" {
		t.Fatalf("%+v %v", res, err)
	}
}

// A detail whose media type is not the one asked for is never passed on: a
// show's TMDB id can name an unrelated movie.
func TestDetail_MediaTypeMismatch(t *testing.T) {
	for _, tc := range []struct {
		asked core.Kind
		body  string
	}{
		{core.KindShow, `{"media_type":"movie","tmdb_id":1396,"title":"Some Movie","availability":"missing","request":{"requestable":true},"seasons":[]}`},
		{core.KindMovie, `{"media_type":"series","tmdb_id":603,"title":"Some Show","availability":"missing","request":{"requestable":true},"seasons":[]}`},
		{core.KindMovie, `{"media_type":"tv","tmdb_id":603,"title":"Odd","availability":"missing","request":{"requestable":true},"seasons":[]}`},
	} {
		c := serve(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(tc.body)) })
		if res, _, err := c.Detail(context.Background(), viewer, tc.asked, 1); err == nil {
			t.Fatalf("asked %s, got %+v and no error", tc.asked, res)
		}
	}
}

func TestSearch_SkipsUnknownTypes(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"media_type":"tv","tmdb_id":1,"title":"A"},{"media_type":"","tmdb_id":2,"title":"B"},{"media_type":"series","tmdb_id":3,"title":"C"}]}`))
	})
	got, err := c.Search(context.Background(), viewer, "x")
	if err != nil || len(got) != 1 || got[0].TMDBID != 3 || got[0].Kind != core.KindShow {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestCreateRequest_MovieOmitsSeasons(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "seasons") || !strings.Contains(string(b), `"media_type":"movie"`) {
			t.Errorf("body %s", b)
		}
		w.WriteHeader(201)
		reply(t, w, "request_created.json")
	})
	if _, err := c.CreateRequest(context.Background(), viewer, core.NewRequest{Kind: core.KindMovie, TMDBID: 603, Name: "The Matrix"}); err != nil {
		t.Fatal(err)
	}
}

func TestCreateRequest_Refused(t *testing.T) {
	for _, code := range []int{409, 422, 403} {
		c := serve(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(code)
			reply(t, w, "problem_limit.json")
		})
		_, err := c.CreateRequest(context.Background(), viewer, core.NewRequest{Kind: core.KindMovie, TMDBID: 1})
		var ref core.Refused
		if !errors.As(err, &ref) || ref.Message != "You have reached your request limit." {
			t.Fatalf("%d: err = %v", code, err)
		}
	}
}

func TestAccounts_SubjectFromIssuer(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+adminKey || r.Header.Get("X-Profile-Id") != "" {
			t.Errorf("admin headers wrong on %s", r.URL.Path)
		}
		switch r.URL.Path {
		case "/api/v2/admin/users":
			if r.URL.Query().Get("cursor") == "c2" {
				reply(t, w, "users_2.json")
			} else {
				reply(t, w, "users_1.json")
			}
		case "/api/v2/admin/users/u1/identities":
			reply(t, w, "identities_u1.json")
		case "/api/v2/admin/users/u2/identities":
			reply(t, w, "identities_u2.json")
		case "/api/v2/admin/users/u1/profiles", "/api/v2/admin/users/u2/profiles":
			reply(t, w, "profiles.json")
		default:
			t.Errorf("unexpected %s", r.URL.Path)
			w.WriteHeader(404)
		}
	})
	got, err := c.Admin().Accounts(context.Background())
	if err != nil || len(got) != 2 {
		t.Fatalf("got %v, %v", got, err)
	}
	if a := got[0]; a.SiloUserID != "u1" || a.Subject != "abc-1" || a.ProfileID != "p1" || a.Admin || !a.Enabled || a.Username != "ann" {
		t.Fatalf("ann = %+v", a)
	}
	if a := got[1]; !a.Admin || a.Subject != "" {
		t.Fatalf("root = %+v", a)
	}
}

func TestAllRequests_FollowsCursor(t *testing.T) {
	calls := 0
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/api/v2/admin/requests" || r.URL.Query().Get("limit") != "50" {
			t.Errorf("bad %s", r.URL)
		}
		if r.URL.Query().Get("cursor") == "next1" {
			reply(t, w, "requests_2.json")
		} else {
			reply(t, w, "requests_1.json")
		}
	})
	got, err := c.Admin().AllRequests(context.Background())
	if err != nil || len(got) != 2 || calls != 2 {
		t.Fatalf("got %v, %v, calls %d", got, err, calls)
	}
	if got[1].Outcome != core.OutcomeDeclined || got[1].OutcomeReason != "No." || got[1].Kind != core.KindShow || got[1].Seasons[0] != 1 {
		t.Fatalf("second = %+v", got[1])
	}
}

func TestAllRequests_StopsAt500(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		items := make([]map[string]any, 200)
		for i := range items {
			items[i] = map[string]any{"id": "x", "media_type": "movie"}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items, "page": map[string]any{"has_more": true, "next_cursor": "n"}})
	})
	got, err := c.Admin().AllRequests(context.Background())
	if err != nil || len(got) != 500 {
		t.Fatalf("len %d, %v", len(got), err)
	}
}

func TestMyRequests_ClampsLimit(t *testing.T) {
	var got []string
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.Query().Get("limit"))
		reply(t, w, "requests_2.json")
	})
	for _, l := range []int{500, 20, 0} {
		if _, err := c.MyRequests(context.Background(), viewer, l); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Join(got, ",") != "50,20,1" {
		t.Fatalf("limits %v", got)
	}
}

// RecentlyAdded reads the catalog browse, a route Silo's catalog:read scope
// admits (/recommendations/recently-added is refused for scoped keys).
func TestRecentlyAdded_CatalogBrowse(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != "GET" || r.URL.Path != "/api/v2/catalog" || q.Get("type") != "video" || q.Get("sort") != "-added_at" || q.Get("limit") != "20" {
			t.Errorf("request %s %s", r.Method, r.URL)
		}
		if r.Header.Get("Authorization") != "Bearer "+userKey || r.Header.Get("X-Profile-Id") != "p1" {
			t.Errorf("bad auth headers")
		}
		reply(t, w, "recent.json")
	})
	c.now = func() time.Time { return time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC) }
	got, err := c.RecentlyAdded(context.Background(), viewer, 7, 20)
	if err != nil || len(got) != 3 {
		t.Fatalf("%+v %v", got, err)
	}
	if m := got[0]; m.Kind != core.KindMovie || m.ContentID != "movie:the-matrix-1999" || m.Name != "The Matrix" || !strings.Contains(m.PosterURL, "sig=abc") || m.AddedAt.IsZero() {
		t.Fatalf("movie %+v", m)
	}
	if s := got[1]; s.Kind != core.KindShow || s.ContentID != "series:breaking-bad-2008" || s.Name != "Breaking Bad" {
		t.Fatalf("series %+v", s)
	}
	// A season row is named by its show and points at it: never "Season N".
	if s := got[2]; s.Kind != core.KindShow || s.SeriesID != "series:breaking-bad-2008" || s.Name != "Breaking Bad" {
		t.Fatalf("season %+v", s)
	}
}

func TestRecentlyAdded_LimitBounds(t *testing.T) {
	var got []string
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.Query().Get("limit"))
		_, _ = w.Write([]byte(`{"items":[]}`))
	})
	for _, l := range []int{500, 50, 0} {
		if _, err := c.RecentlyAdded(context.Background(), viewer, 2, l); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Join(got, ",") != "200,50,1" {
		t.Fatalf("limits %v", got)
	}
}

func TestWireItem_EpisodeUsesShow(t *testing.T) {
	it, ok := wireItem{ContentID: "e1", Type: "episode", Title: "Pilot", SeriesID: "s1", SeriesTitle: "Breaking Bad", PosterURL: "/still", SeriesPosterURL: "/show", AddedAt: time.Now()}.toCore()
	if !ok || it.Name != "Breaking Bad" || it.SeriesID != "s1" || it.PosterURL != "/show" {
		t.Fatalf("%+v %v", it, ok)
	}
	if _, ok := (wireItem{ContentID: "e2", Type: "episode", Title: "Pilot", AddedAt: time.Now()}).toCore(); ok {
		t.Fatal("an episode without its show must be skipped")
	}
}

// Silo leaves wording out unless a request is queued or downloading; state
// and outcome_reason are what says where the rest stand.
func TestMyRequests_StateAndReason(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/requests/mine" {
			t.Errorf("path %s", r.URL.Path)
		}
		reply(t, w, "requests_mine.json")
	})
	got, err := c.MyRequests(context.Background(), viewer, 10)
	if err != nil || len(got) != 4 {
		t.Fatalf("%+v %v", got, err)
	}
	if r := got[0]; r.State != "processing" || r.Label != "Searching" || r.Detail != "Looking for a release" {
		t.Fatalf("processing %+v", r)
	}
	if r := got[1]; r.State != "pending" || r.Label != "" || r.Kind != core.KindShow {
		t.Fatalf("pending %+v", r)
	}
	if r := got[2]; r.State != "declined" || r.Outcome != core.OutcomeDeclined || r.OutcomeReason != "Not on any service yet." {
		t.Fatalf("declined %+v", r)
	}
	if r := got[3]; r.State != "available" || r.ContentID != "movie:pulp-fiction-1994" {
		t.Fatalf("available %+v", r)
	}
}

func TestSearch_StateAndReason(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"media_type":"movie","tmdb_id":1,"title":"A","availability":"missing","request":{"status":"pending","state":"pending","requestable":false,"reason":"already_requested","request_id":"9"}}]}`))
	})
	got, err := c.Search(context.Background(), viewer, "a")
	if err != nil || len(got) != 1 || got[0].State != "pending" || got[0].Reason != "already_requested" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestKeys_CreateAndList(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/v2/admin/api-keys":
			b, _ := io.ReadAll(r.Body)
			var m struct {
				UserID string   `json:"user_id"`
				Label  string   `json:"label"`
				Scopes []string `json:"scopes"`
			}
			_ = json.Unmarshal(b, &m)
			if m.UserID != "u1" || m.Label != "NotCinema Discord bot" || len(m.Scopes) != 1 || m.Scopes[0] != "requests" {
				t.Errorf("body %s", b)
			}
			w.WriteHeader(201)
			reply(t, w, "key_created.json")
		case r.URL.Path == "/api/v2/admin/users/u1/api-keys":
			reply(t, w, "keys.json")
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	})
	k, secret, err := c.Admin().CreateRequestsKey(context.Background(), "u1")
	if err != nil || k.ID != "k1" || secret != "fixture-new-secret" || k.Label != "NotCinema Discord bot" {
		t.Fatalf("%+v %q %v", k, secret, err)
	}
	keys, err := c.Admin().KeysOf(context.Background(), "u1")
	if err != nil || len(keys) != 2 || keys[1].Label != "Other" {
		t.Fatalf("%v %v", keys, err)
	}
}

func TestDeleteKey_404IsDone(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "DELETE" || r.URL.Path != "/api/v2/admin/api-keys/k1" {
			t.Errorf("%s %s", r.Method, r.URL)
		}
		w.WriteHeader(404)
	})
	if err := c.Admin().DeleteKey(context.Background(), "k1"); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteKey_204(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	if err := c.Admin().DeleteKey(context.Background(), "k1"); err != nil {
		t.Fatal(err)
	}
}

// Silo's delete runs a guarded precondition: no If-Match is a 428.
func TestDeleteKey_SendsIfMatchStar(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "DELETE" || r.URL.Path != "/api/v2/admin/api-keys/k1" {
			t.Errorf("%s %s", r.Method, r.URL)
		}
		if r.Header.Get("Authorization") != "Bearer "+adminKey {
			t.Errorf("not the admin key")
		}
		if r.Header.Get("If-Match") != "*" {
			w.WriteHeader(428)
			return
		}
		w.WriteHeader(204)
	})
	if err := c.Admin().DeleteKey(context.Background(), "k1"); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteKey_PreconditionIsFailure(t *testing.T) {
	for _, code := range []int{412, 428} {
		c := serve(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) })
		if err := c.Admin().DeleteKey(context.Background(), "k1"); err == nil {
			t.Fatalf("%d: no error", code)
		}
	}
}

// Only the delete carries If-Match; other admin calls do not.
func TestIfMatch_OnlyOnDelete(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-Match") != "" {
			t.Errorf("If-Match on %s %s", r.Method, r.URL.Path)
		}
		reply(t, w, "keys.json")
	})
	if _, err := c.Admin().KeysOf(context.Background(), "u1"); err != nil {
		t.Fatal(err)
	}
}

func TestErrors_Mapping(t *testing.T) {
	status := 404
	c := serve(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) })
	if _, err := c.Search(context.Background(), viewer, "x"); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("404: %v", err)
	}
	for _, s := range []int{500, 503, 401} {
		status = s
		if _, err := c.Search(context.Background(), viewer, "x"); !errors.Is(err, core.ErrUnavailable) {
			t.Fatalf("%d: %v", s, err)
		}
	}
}

func TestErrors_ConnectionRefused(t *testing.T) {
	s := httptest.NewServer(http.NotFoundHandler())
	url := s.URL
	s.Close()
	c := New(url, adminKey, nil)
	_, err := c.Admin().Accounts(context.Background())
	if !errors.Is(err, core.ErrUnavailable) || strings.Contains(err.Error(), adminKey) {
		t.Fatalf("%v", err)
	}
}

func TestErrors_NoKeyInMessage(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		_, _ = w.Write([]byte("boom " + r.Header.Get("Authorization")))
	})
	_, err1 := c.Search(context.Background(), viewer, "x")
	_, err2 := c.Admin().Accounts(context.Background())
	_, err3 := c.CreateRequest(context.Background(), viewer, core.NewRequest{Kind: core.KindMovie})
	for _, err := range []error{err1, err2, err3} {
		if err == nil || !errors.Is(err, core.ErrUnavailable) {
			t.Fatalf("err = %v", err)
		}
		if s := err.Error(); strings.Contains(s, userKey) || strings.Contains(s, adminKey) || strings.Contains(s, "boom") {
			t.Fatalf("message leaks: %q", s)
		}
	}
}

func TestRateLimited_RetryAfter(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(429)
	})
	_, err := c.Search(context.Background(), viewer, "x")
	if !errors.Is(err, core.ErrRateLimited) || core.RetryAfter(err).Seconds() != 7 {
		t.Fatalf("%v %v", err, core.RetryAfter(err))
	}
}

func TestImage(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/big" {
			_, _ = w.Write(make([]byte, maxImage+10))
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+userKey {
			t.Errorf("no auth")
		}
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("jpegbytes"))
	})
	b, ct, err := c.Image(context.Background(), viewer, "/img/m1.jpg")
	if err != nil || string(b) != "jpegbytes" || ct != "image/jpeg" {
		t.Fatalf("%q %q %v", b, ct, err)
	}
	if _, _, err := c.Image(context.Background(), viewer, "/big"); !errors.Is(err, core.ErrTooLarge) {
		t.Fatalf("big: %v", err)
	}
	if _, _, err := c.Image(context.Background(), viewer, "https://elsewhere.example/x.jpg"); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("foreign host: %v", err)
	}
}

// Silo's poster URLs are presigned (exp and sig in the query) and served by a
// public route no scope lists: they are fetched with no key or profile.
func TestImage_SignedURLSendsNoKey(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/artwork/posters/m1.webp" || r.URL.Query().Get("sig") != "abc" {
			t.Errorf("url %s", r.URL)
		}
		if r.Header.Get("Authorization") != "" || r.Header.Get("X-Profile-Id") != "" {
			w.WriteHeader(403)
			return
		}
		w.Header().Set("Content-Type", "image/webp")
		_, _ = w.Write([]byte("webp"))
	})
	b, ct, err := c.Image(context.Background(), viewer, "/api/v2/artwork/posters%2Fm1.webp?exp=1765400000&sig=abc")
	if err != nil || string(b) != "webp" || ct != "image/webp" {
		t.Fatalf("%q %q %v", b, ct, err)
	}
}

func TestTimeoutIsCapped(t *testing.T) {
	c := New("http://x", "k", &http.Client{Timeout: time.Hour})
	if c.hc.Timeout != 15*time.Second {
		t.Fatalf("timeout %v", c.hc.Timeout)
	}
	if New("http://x", "k", nil).hc.Timeout != 15*time.Second {
		t.Fatal("default timeout")
	}
}

var (
	_ core.Silo      = (*Client)(nil)
	_ core.SiloAdmin = adminClient{}
)

func TestCreateRequest_QuotaExceeded(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(429)
		_, _ = w.Write([]byte(`{"type":"https://siloserver.org/docs/api/v2/problems/rate_limited","title":"Rate limited","status":429,"detail":"Request quota exceeded: 5 of 5 requests used in the last 7 days."}`))
	})
	_, err := c.CreateRequest(context.Background(), viewer, core.NewRequest{Kind: core.KindMovie, TMDBID: 1})
	var ref core.Refused
	if !errors.As(err, &ref) || ref.Message != "Request quota exceeded: 5 of 5 requests used in the last 7 days." {
		t.Fatalf("err = %v", err)
	}
	if errors.Is(err, core.ErrRateLimited) {
		t.Fatal("quota is not a rate limit")
	}
}

func TestCreateRequest_RateLimitedStays(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "3")
		w.WriteHeader(429)
		_, _ = w.Write([]byte(`{"type":"https://siloserver.org/docs/api/v2/problems/rate_limited","title":"Rate limited","status":429,"detail":"Request quota exceeded: 5 of 5 requests used in the last 7 days."}`))
	})
	_, err := c.CreateRequest(context.Background(), viewer, core.NewRequest{Kind: core.KindMovie, TMDBID: 1})
	if !errors.Is(err, core.ErrRateLimited) {
		t.Fatalf("err = %v", err)
	}
	c = serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(429)
		_, _ = w.Write([]byte(`{"title":"Rate limited","status":429,"detail":"Too many requests; slow down."}`))
	})
	_, err = c.CreateRequest(context.Background(), viewer, core.NewRequest{Kind: core.KindMovie, TMDBID: 1})
	if !errors.Is(err, core.ErrRateLimited) {
		t.Fatalf("err = %v", err)
	}
}
