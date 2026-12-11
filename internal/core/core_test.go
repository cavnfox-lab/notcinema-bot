package core

import (
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

func TestViewer_String(t *testing.T) {
	v := Viewer{Key: "k", ProfileID: "p"}
	for _, s := range []string{fmt.Sprint(v), fmt.Sprintf("%v", v), fmt.Sprintf("%+v", v), fmt.Sprintf("%#v", v), fmt.Sprint(&v)} {
		if strings.Contains(s, "k") || strings.Contains(s, "p") {
			t.Fatalf("viewer leaks its fields: %q", s)
		}
	}
	if got := v.String(); got != "viewer(redacted)" {
		t.Fatalf("String() = %q", got)
	}
}

func TestRefused_Error(t *testing.T) {
	var err error = Refused{Message: "limit reached"}
	if err.Error() != "limit reached" {
		t.Fatalf("Error() = %q", err.Error())
	}
}

func TestViewer_LogValueRedacted(t *testing.T) {
	var b strings.Builder
	for _, h := range []slog.Handler{slog.NewJSONHandler(&b, nil), slog.NewTextHandler(&b, nil)} {
		slog.New(h).Info("x", "v", Viewer{Key: "sekret-key", ProfileID: "p1"})
	}
	if strings.Contains(b.String(), "sekret-key") || strings.Contains(b.String(), "p1") {
		t.Fatalf("viewer leaked: %s", b.String())
	}
}
