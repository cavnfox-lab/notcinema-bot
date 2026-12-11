package core

import (
	"errors"
	"strings"
)

const (
	siteURL    = "https://notcinema.com"
	accountURL = siteURL + "/account"
	// GenericFailure is what a person sees for any error they cannot act on.
	GenericFailure = "Something went wrong. cavnfox has been told."
)

func linkRow(label, url string) [][]Button {
	return [][]Button{{{Label: label, URL: url, Style: ButtonLink}}}
}

// ReplyFor turns an error from a feature's work into what the person sees.
// A Refused message is shown only when it names neither HolyArrs nor an
// internal .lan host; anything else becomes the generic failure copy.
func ReplyFor(err error) Message {
	var ref Refused
	switch {
	case errors.Is(err, ErrNotLinked):
		return Message{Content: "Connect Discord to your NotCinema account first. You only do this once.", Rows: linkRow("Connect Discord", accountURL)}
	case errors.Is(err, ErrNoSiloAccount):
		return Message{Content: "Sign in at notcinema.com once, then try again.", Rows: linkRow("Open NotCinema", siteURL)}
	case errors.Is(err, ErrAdminAccount):
		return Message{Content: "Admin accounts make requests on notcinema.com.", Rows: linkRow("Open NotCinema", siteURL)}
	case errors.As(err, &ref):
		low := strings.ToLower(ref.Message)
		if strings.TrimSpace(ref.Message) != "" && !strings.Contains(low, "holyarrs") && !strings.Contains(low, ".lan") {
			return Message{Content: ref.Message}
		}
	}
	return Message{Content: GenericFailure}
}
