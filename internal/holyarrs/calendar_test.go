package holyarrs

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
)

const key = "HOLYARRS-KEY-SECRET"

func newTest(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	c := New(s.URL, key, nil)
	c.now = func() time.Time { return time.Date(2026, 11, 25, 15, 4, 5, 0, time.UTC) }
	return c
}

func TestUpcoming_Maps(t *testing.T) {
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+key || r.Method != http.MethodGet {
			t.Errorf("auth/method %q %s", r.Header.Get("Authorization"), r.Method)
		}
		_, _ = w.Write([]byte(`{"dates":[
			{"title_id":2,"name":"Dune","year":2021,"kind":"digital","date":"2026-11-30T00:00:00Z","timed":false,"poster":"/api/v1/artwork/d.jpg"},
			{"title_id":9,"name":"Dark","kind":"episode","date":"2026-11-26T20:00:00Z","season":2,"episode":5,"episode_name":"The Bridge","timed":true},
			{"title_id":9,"name":"Dark","kind":"episode","date":"2026-11-27T20:00:00Z","season":2,"episode":6,"poster":"https://image.tmdb.org/t/p/w500/dark.jpg"},
			{"title_id":4,"name":"Low","kind":"album","date":"2026-11-28T00:00:00Z","album":"Hey What"}]}`))
	})
	items, err := c.Upcoming(context.Background(), 7)
	if err != nil || len(items) != 3 {
		t.Fatalf("%v %v", items, err)
	}
	if items[0].Name != "Dark" || items[0].Label != "S02E05 · The Bridge" || items[0].Kind != core.KindShow ||
		!items[0].Date.Equal(time.Date(2026, 11, 26, 20, 0, 0, 0, time.UTC)) || items[0].PosterRef != "" {
		t.Errorf("episode %+v", items[0])
	}
	if items[1].Label != "S02E06" || items[1].PosterRef != "/api/v1/artwork/tmdb/w500/dark.jpg" {
		t.Errorf("TMDB poster %+v", items[1])
	}
	if items[2].Name != "Dune" || items[2].Label != "" || items[2].Kind != core.KindMovie ||
		items[2].PosterRef != "/api/v1/artwork/d.jpg" || items[2].Year != 2021 {
		t.Errorf("movie %+v", items[2])
	}
}

func TestUpcoming_Range(t *testing.T) {
	var got string
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/api/v1/calendar" || q.Get("from") != "2026-11-25" || q.Get("to") != "2026-12-02" || q.Get("titles") != "all" {
			t.Errorf("calendar %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		got = r.URL.RawQuery
		_, _ = w.Write([]byte(`{"dates":[]}`))
	})
	items, err := c.Upcoming(context.Background(), 7)
	if err != nil || len(items) != 0 || got == "" {
		t.Fatalf("%v %v %q", items, err, got)
	}
}

func TestUpcoming_Errors(t *testing.T) {
	for code, want := range map[int]error{401: core.ErrUnavailable, 403: core.ErrUnavailable, 500: core.ErrUnavailable, 404: core.ErrNotFound} {
		c := newTest(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) })
		_, err := c.Upcoming(context.Background(), 7)
		if !errors.Is(err, want) || strings.Contains(err.Error(), key) {
			t.Errorf("%d: %v", code, err)
		}
	}
	s := httptest.NewServer(http.NotFoundHandler())
	url := s.URL
	s.Close()
	_, err := New(url, key, nil).Upcoming(context.Background(), 7)
	if !errors.Is(err, core.ErrUnavailable) || strings.Contains(err.Error(), key) {
		t.Errorf("transport: %v", err)
	}
}

func TestImage(t *testing.T) {
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/artwork/d.jpg" || r.Header.Get("Authorization") != "Bearer "+key {
			t.Errorf("%s %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("JPEGDATA"))
	})
	b, ct, err := c.Image(context.Background(), "/api/v1/artwork/d.jpg")
	if err != nil || string(b) != "JPEGDATA" || ct != "image/jpeg" {
		t.Fatalf("%q %q %v", b, ct, err)
	}
	for _, ref := range []string{"", "/api/v1/titles/1", "/api/v1/artwork/../x", "https://evil/x.jpg", "/api/v1/artwork/a?b=c"} {
		if _, _, err := c.Image(context.Background(), ref); !errors.Is(err, core.ErrNotFound) {
			t.Errorf("ref %q: %v", ref, err)
		}
	}
}

func TestImage_TooLarge(t *testing.T) {
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(make([]byte, maxImage+10))
	})
	if _, _, err := c.Image(context.Background(), "/api/v1/artwork/big.jpg"); !errors.Is(err, core.ErrTooLarge) {
		t.Errorf("%v", err)
	}
}

func TestImage_404(t *testing.T) {
	c := newTest(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(404) })
	if _, _, err := c.Image(context.Background(), "/api/v1/artwork/x.jpg"); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("%v", err)
	}
}
