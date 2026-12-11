package core

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestReplyFor_Copy(t *testing.T) {
	link := func(label, url string) [][]Button {
		return [][]Button{{{Label: label, URL: url, Style: ButtonLink}}}
	}
	const generic = "Something went wrong. cavnfox has been told."
	tests := []struct {
		name string
		err  error
		want Message
	}{
		{"not linked", ErrNotLinked, Message{Content: "Connect Discord to your NotCinema account first. You only do this once.", Rows: link("Connect Discord", "https://notcinema.com/account")}},
		{"wrapped not linked", fmt.Errorf("x: %w", ErrNotLinked), Message{Content: "Connect Discord to your NotCinema account first. You only do this once.", Rows: link("Connect Discord", "https://notcinema.com/account")}},
		{"no silo", ErrNoSiloAccount, Message{Content: "Sign in at notcinema.com once, then try again.", Rows: link("Open NotCinema", "https://notcinema.com")}},
		{"admin", ErrAdminAccount, Message{Content: "Admin accounts make requests on notcinema.com.", Rows: link("Open NotCinema", "https://notcinema.com")}},
		{"refused", Refused{Message: "You have reached your limit."}, Message{Content: "You have reached your limit."}},
		{"refused wrapped", fmt.Errorf("x: %w", Refused{Message: "Already requested."}), Message{Content: "Already requested."}},
		{"refused holyarrs", Refused{Message: "HolyArrs said no"}, Message{Content: generic}},
		{"refused holyarrs lower", Refused{Message: "see holyarrs"}, Message{Content: generic}},
		{"refused lan", Refused{Message: "tried http://silo.lan/x"}, Message{Content: generic}},
		{"refused empty", Refused{}, Message{Content: generic}},
		{"unavailable", ErrUnavailable, Message{Content: generic}},
		{"canceled", errors.New("context canceled"), Message{Content: generic}},
		{"nil", nil, Message{Content: generic}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ReplyFor(tc.err)
			if got.Content != tc.want.Content || fmt.Sprint(got.Rows) != fmt.Sprint(tc.want.Rows) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
			if strings.Contains(strings.ToLower(got.Content), "holyarrs") || strings.Contains(got.Content, ".lan") {
				t.Fatalf("leaked internal name: %q", got.Content)
			}
		})
	}
}

func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"Downloading": "Downloading", "": "",
		"HolyArrs answered HTTP 500": "", "see x.lan": "", "HOLYARRS": "",
	} {
		if got := Clean(in); got != want {
			t.Errorf("Clean(%q)=%q", in, got)
		}
	}
}
