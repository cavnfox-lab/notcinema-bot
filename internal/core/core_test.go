package core

import (
	"fmt"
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
