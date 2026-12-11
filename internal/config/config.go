// Package config reads the bot's settings from the environment.
package config

import (
	"fmt"
	"strings"

	"github.com/cavnfox-lab/notcinema-bot/internal/core"
)

const prefix = "NOTCINEMA_"

// Load reads the settings through getenv (os.Getenv in main). Every missing
// required variable is named in the error.
func Load(getenv func(string) string) (core.Config, error) {
	get := func(name string) string { return strings.TrimSpace(getenv(prefix + name)) }
	or := func(name, def string) string {
		if v := get(name); v != "" {
			return v
		}
		return def
	}
	cfg := core.Config{
		BotToken:         get("DISCORD_TOKEN"),
		GuildID:          get("GUILD_ID"),
		DashboardChannel: get("DASHBOARD_CHANNEL_ID"),
		AnnounceChannel:  get("ANNOUNCE_CHANNEL_ID"),
		StaffChannel:     get("STAFF_CHANNEL_ID"),
		SiloURL:          or("SILO_URL", "http://silo:8080"),
		SiloAdminKey:     get("SILO_ADMIN_KEY"),
		SiloBotKey:       get("SILO_BOT_KEY"),
		SiloBotProfileID: get("SILO_BOT_PROFILE_ID"),
		AuthentikURL:     or("AUTHENTIK_URL", "http://authentik-server:9000"),
		AuthentikToken:   get("AUTHENTIK_TOKEN"),
		HolyArrsURL:      or("HOLYARRS_URL", "http://holyarrs:6262"),
		HolyArrsKey:      get("HOLYARRS_KEY"),
		DataDir:          or("DATA_DIR", "/data"),
	}
	var missing []string
	for _, r := range []struct{ name, val string }{
		{"DISCORD_TOKEN", cfg.BotToken},
		{"GUILD_ID", cfg.GuildID},
		{"SILO_ADMIN_KEY", cfg.SiloAdminKey},
		{"SILO_BOT_KEY", cfg.SiloBotKey},
		{"SILO_BOT_PROFILE_ID", cfg.SiloBotProfileID},
		{"AUTHENTIK_TOKEN", cfg.AuthentikToken},
		{"HOLYARRS_KEY", cfg.HolyArrsKey},
	} {
		if r.val == "" {
			missing = append(missing, prefix+r.name)
		}
	}
	if len(missing) > 0 {
		return core.Config{}, fmt.Errorf("config: set %s", strings.Join(missing, ", "))
	}
	return cfg, nil
}

// Redacted describes cfg for the log without any secret: a secret shows only
// whether it is set. Log this instead of the Config itself.
func Redacted(cfg core.Config) string {
	return fmt.Sprintf("discord_token=%s guild_set=%t dashboard_channel_set=%t announce_channel_set=%t staff_channel_set=%t "+
		"silo_url=%s silo_admin_key=%s silo_bot_key=%s silo_bot_profile_set=%t authentik_url=%s authentik_token=%s holyarrs_url=%s holyarrs_key=%s data_dir=%s",
		secret(cfg.BotToken), cfg.GuildID != "", cfg.DashboardChannel != "", cfg.AnnounceChannel != "", cfg.StaffChannel != "",
		cfg.SiloURL, secret(cfg.SiloAdminKey), secret(cfg.SiloBotKey), cfg.SiloBotProfileID != "", cfg.AuthentikURL, secret(cfg.AuthentikToken),
		cfg.HolyArrsURL, secret(cfg.HolyArrsKey), cfg.DataDir)
}

func secret(v string) string {
	if v == "" {
		return "[unset]"
	}
	return "[redacted]"
}
