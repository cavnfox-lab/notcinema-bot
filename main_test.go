package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
	"github.com/cavnfox-lab/notcinema-bot/internal/coretest"
)

func TestMain_Wiring(t *testing.T) {
	d, _ := coretest.NewDeps(t)
	d.Prefs = stubPrefs{}
	fs := features(d)
	var got []string
	seen := map[string]bool{}
	for _, f := range fs {
		if seen[f.Name()] {
			t.Errorf("duplicate feature %q", f.Name())
		}
		seen[f.Name()] = true
		for _, c := range f.Commands() {
			got = append(got, c.Name)
		}
	}
	sort.Strings(got)
	want := []string{"alerts", "link", "privacy", "request", "search", "status"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("commands = %v, want %v", got, want)
	}
	dup := map[string]bool{}
	for _, c := range got {
		if dup[c] {
			t.Errorf("duplicate command %q", c)
		}
		dup[c] = true
	}
}

type stubPrefs struct{}

func (stubPrefs) AlertsOff(string) bool        { return false }
func (stubPrefs) SetAlerts(string, bool) error { return nil }
func (stubPrefs) Remove(string) error          { return nil }

type okIdentity struct{ err error }

func (o okIdentity) DiscordLinks(context.Context) (map[string]string, error) { return nil, o.err }

func beatFile(dir, part string) bool {
	_, err := os.Stat(filepath.Join(dir, "health", part))
	return err == nil
}

func TestBeatingIdentity_BeatsOnlyOnSuccess(t *testing.T) {
	dir := t.TempDir()
	now := func() time.Time { return time.Unix(1000, 0) }
	bad := beatingIdentity{okIdentity{errors.New("down")}, dir, now}
	if _, err := bad.DiscordLinks(context.Background()); err == nil {
		t.Fatal("want error")
	}
	if beatFile(dir, "authentik") {
		t.Fatal("beat on failure")
	}
	good := beatingIdentity{okIdentity{}, dir, now}
	if _, err := good.DiscordLinks(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !beatFile(dir, "authentik") {
		t.Fatal("no beat on success")
	}
}

func TestBeatingSilo_BeatsOnlyOnSuccess(t *testing.T) {
	dir := t.TempDir()
	now := func() time.Time { return time.Unix(1000, 0) }
	fake := coretest.NewFakeSiloAdmin()
	fake.SetErr("AllRequests", errors.New("down"))
	s := beatingSilo{fake, dir, now}
	if _, err := s.AllRequests(context.Background()); err == nil {
		t.Fatal("want error")
	}
	if beatFile(dir, "silo") {
		t.Fatal("beat on failure")
	}
	fake.SetErr("AllRequests", nil)
	if _, err := s.AllRequests(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !beatFile(dir, "silo") {
		t.Fatal("no beat on success")
	}
	var _ core.SiloAdmin = s
}
