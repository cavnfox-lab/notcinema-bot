package config

import (
	"strings"
	"testing"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func required() map[string]string {
	return map[string]string{
		"NOTCINEMA_DISCORD_TOKEN":       "tok-discord",
		"NOTCINEMA_GUILD_ID":            "100000000000000001",
		"NOTCINEMA_SILO_ADMIN_KEY":      "key-admin",
		"NOTCINEMA_SILO_BOT_KEY":        "key-bot",
		"NOTCINEMA_AUTHENTIK_TOKEN":     "tok-authentik",
		"NOTCINEMA_SILO_BOT_PROFILE_ID": "prof-bot",
		"NOTCINEMA_HOLYARRS_KEY":        "key-holyarrs",
	}
}

func TestLoad_Defaults(t *testing.T) {
	cfg, err := Load(env(required()))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SiloURL != "http://silo:8080" || cfg.AuthentikURL != "http://authentik-server:9000" ||
		cfg.HolyArrsURL != "http://holyarrs:6262" || cfg.DataDir != "/data" {
		t.Fatalf("defaults: %+v", Redacted(cfg))
	}
	if cfg.BotToken != "tok-discord" || cfg.GuildID != "100000000000000001" || cfg.SiloAdminKey != "key-admin" ||
		cfg.SiloBotKey != "key-bot" || cfg.AuthentikToken != "tok-authentik" {
		t.Fatal("required values not read")
	}
}

func TestLoad_Overrides(t *testing.T) {
	m := required()
	m["NOTCINEMA_SILO_URL"] = "http://s:1"
	m["NOTCINEMA_DATA_DIR"] = "/x"
	m["NOTCINEMA_DASHBOARD_CHANNEL_ID"] = "1"
	m["NOTCINEMA_ANNOUNCE_CHANNEL_ID"] = "2"
	m["NOTCINEMA_STAFF_CHANNEL_ID"] = "3"
	m["NOTCINEMA_HOLYARRS_KEY"] = "ha"
	cfg, err := Load(env(m))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SiloURL != "http://s:1" || cfg.DataDir != "/x" || cfg.DashboardChannel != "1" ||
		cfg.AnnounceChannel != "2" || cfg.StaffChannel != "3" || cfg.HolyArrsKey != "ha" {
		t.Fatalf("overrides: %s", Redacted(cfg))
	}
}

func TestLoad_Missing(t *testing.T) {
	m := required()
	delete(m, "NOTCINEMA_DISCORD_TOKEN")
	_, err := Load(env(m))
	if err == nil || !strings.Contains(err.Error(), "NOTCINEMA_DISCORD_TOKEN") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "NOTCINEMA_SILO_BOT_KEY") {
		t.Fatalf("names a variable that is set: %v", err)
	}
}

func TestRedacted_HidesSecrets(t *testing.T) {
	cfg := core.Config{
		BotToken: "s1-discord", SiloAdminKey: "s2-admin", SiloBotKey: "s3-bot",
		AuthentikToken: "s4-authentik", HolyArrsKey: "s5-holyarrs", GuildID: "100", DataDir: "/data",
	}
	out := Redacted(cfg)
	for _, s := range []string{"s1-discord", "s2-admin", "s3-bot", "s4-authentik", "s5-holyarrs"} {
		if strings.Contains(out, s) {
			t.Fatalf("Redacted leaks %q: %s", s, out)
		}
	}
	if !strings.Contains(out, "/data") {
		t.Fatalf("Redacted dropped the data dir: %s", out)
	}
}

func TestLoad_BotProfileAndHolyArrsKeyRequired(t *testing.T) {
	for _, name := range []string{"NOTCINEMA_SILO_BOT_PROFILE_ID", "NOTCINEMA_HOLYARRS_KEY"} {
		m := required()
		delete(m, name)
		if _, err := Load(env(m)); err == nil || !strings.Contains(err.Error(), name) {
			t.Fatalf("missing %s: err = %v", name, err)
		}
	}
	cfg, err := Load(env(required()))
	if err != nil || cfg.SiloBotProfileID != "prof-bot" {
		t.Fatalf("profile id = %q, err %v", cfg.SiloBotProfileID, err)
	}
}
