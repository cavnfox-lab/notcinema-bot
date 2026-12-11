package health

import (
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

func beatAll(t *testing.T, dir string, at time.Time) {
	t.Helper()
	for _, p := range []string{"gateway", "silo", "authentik"} {
		if err := Beat(dir, p, at); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCheck_Fresh(t *testing.T) {
	dir := t.TempDir()
	beatAll(t, dir, t0)
	if err := Check(dir, t0.Add(4*time.Minute)); err != nil {
		t.Fatal(err)
	}
}

func TestCheck_Stale(t *testing.T) {
	dir := t.TempDir()
	beatAll(t, dir, t0)
	if err := Beat(dir, "silo", t0.Add(-6*time.Minute)); err != nil {
		t.Fatal(err)
	}
	err := Check(dir, t0)
	if err == nil || !strings.Contains(err.Error(), "silo") {
		t.Fatalf("err = %v", err)
	}
}

func TestCheck_Missing(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{"gateway", "silo"} {
		if err := Beat(dir, p, t0); err != nil {
			t.Fatal(err)
		}
	}
	err := Check(dir, t0)
	if err == nil || !strings.Contains(err.Error(), "authentik") {
		t.Fatalf("err = %v", err)
	}
}

func TestCheck_AuthentikAllowsOneMissedRefresh(t *testing.T) {
	dir := t.TempDir()
	beatAll(t, dir, t0)
	if err := Check(dir, t0.Add(10*time.Minute)); err == nil || strings.Contains(err.Error(), "authentik") {
		// gateway and silo are stale at 10 min; only authentik may pass
		t.Fatalf("err = %v", err)
	}
	for _, p := range []string{"gateway", "silo"} {
		if err := Beat(dir, p, t0.Add(10*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if err := Check(dir, t0.Add(10*time.Minute)); err != nil {
		t.Fatalf("authentik at 10 min: %v", err)
	}
	err := Check(dir, t0.Add(12*time.Minute))
	if err == nil || !strings.Contains(err.Error(), "authentik") {
		t.Fatalf("authentik at 12 min: %v", err)
	}
}
