package prefs

import (
	"testing"

	"github.com/cavnfox-lab/notcinema-bot/internal/coretest"
)

func TestPrefs_DefaultOn(t *testing.T) {
	p := New(coretest.NewFakeStore())
	if p.AlertsOff("1") {
		t.Fatal("alerts should default on")
	}
}

func TestPrefs_SetAndPersist(t *testing.T) {
	st := coretest.NewFakeStore()
	p := New(st)
	if err := p.SetAlerts("1", false); err != nil {
		t.Fatal(err)
	}
	if !p.AlertsOff("1") || p.AlertsOff("2") {
		t.Fatal("wrong state")
	}
	if !New(st).AlertsOff("1") {
		t.Fatal("not persisted")
	}
	if err := p.SetAlerts("1", true); err != nil {
		t.Fatal(err)
	}
	if New(st).AlertsOff("1") {
		t.Fatal("on not persisted")
	}
}

func TestPrefs_Remove(t *testing.T) {
	st := coretest.NewFakeStore()
	p := New(st)
	_ = p.SetAlerts("1", false)
	if err := p.Remove("1"); err != nil {
		t.Fatal(err)
	}
	if New(st).AlertsOff("1") {
		t.Fatal("still off after remove")
	}
	if err := p.Remove("nobody"); err != nil {
		t.Fatal(err)
	}
}
