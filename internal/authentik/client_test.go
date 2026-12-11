package authentik

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
)

const token = "AK-TOKEN-SECRET"

func serve(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return New(s.URL, token, nil)
}

func jsonOut(w http.ResponseWriter, s string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(s))
}

func TestDiscordLinks_Joins(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			t.Errorf("bad auth")
		}
		switch r.URL.Path {
		case "/api/v3/sources/user_connections/oauth/":
			if r.URL.Query().Get("source__slug") != "discord" {
				t.Errorf("bad query %s", r.URL)
			}
			jsonOut(w, `{"pagination":{"next":0},"results":[
{"pk":1,"user":7,"identifier":"1111"},{"pk":2,"user":8,"identifier":"2222"},{"pk":3,"user":99,"identifier":"3333"}]}`)
		case "/api/v3/core/users/":
			jsonOut(w, `{"pagination":{"next":0},"results":[
{"pk":7,"uuid":"ABCDEF-1","username":"a","is_active":true},
{"pk":8,"uuid":"abcdef-2","username":"b","is_active":false}]}`)
		default:
			t.Errorf("unexpected %s", r.URL)
		}
	})
	got, err := c.DiscordLinks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["1111"] != "abcdef-1" {
		t.Fatalf("got %v", got)
	}
}

func TestDiscordLinks_Pages(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Query().Get("page")
		switch r.URL.Path {
		case "/api/v3/sources/user_connections/oauth/":
			if p == "2" {
				jsonOut(w, `{"pagination":{"next":0},"results":[{"user":2,"identifier":"b"}]}`)
				return
			}
			jsonOut(w, `{"pagination":{"next":2},"results":[{"user":1,"identifier":"a"}]}`)
		case "/api/v3/core/users/":
			if p == "2" {
				jsonOut(w, `{"pagination":{"next":0},"results":[{"pk":2,"uuid":"U2","is_active":true}]}`)
				return
			}
			jsonOut(w, `{"pagination":{"next":2},"results":[{"pk":1,"uuid":"U1","is_active":true}]}`)
		}
	})
	got, err := c.DiscordLinks(context.Background())
	if err != nil || len(got) != 2 || got["a"] != "u1" || got["b"] != "u2" {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestDiscordLinks_PageLoopBounded(t *testing.T) {
	n := 0
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		n++
		jsonOut(w, fmt.Sprintf(`{"pagination":{"next":%d},"results":[]}`, n+1))
	})
	if _, err := c.DiscordLinks(context.Background()); !errors.Is(err, core.ErrUnavailable) {
		t.Fatalf("err %v", err)
	}
	if n > 25 {
		t.Fatalf("too many calls: %d", n)
	}
}

func TestDiscordLinks_Unauthorized(t *testing.T) {
	for _, code := range []int{401, 403, 500} {
		c := serve(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) })
		_, err := c.DiscordLinks(context.Background())
		if !errors.Is(err, core.ErrUnavailable) {
			t.Fatalf("%d: err %v", code, err)
		}
		if strings.Contains(err.Error(), token) {
			t.Fatalf("token in message")
		}
	}
}

func TestDiscordLinks_Transport(t *testing.T) {
	s := httptest.NewServer(http.NotFoundHandler())
	url := s.URL
	s.Close()
	_, err := New(url, token, nil).DiscordLinks(context.Background())
	if !errors.Is(err, core.ErrUnavailable) || strings.Contains(err.Error(), token) {
		t.Fatalf("err %v", err)
	}
}
