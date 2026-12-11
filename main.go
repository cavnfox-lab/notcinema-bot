// Command notcinema-bot is the NotCinema Discord bot: one process that dials
// out to Discord, Silo, authentik and HolyArrs and never listens on a port.
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/cavnfox-lab/notcinema-bot/internal/app"
	"github.com/cavnfox-lab/notcinema-bot/internal/config"
	"github.com/cavnfox-lab/notcinema-bot/internal/core"
	"github.com/cavnfox-lab/notcinema-bot/internal/discordgw"
	"github.com/cavnfox-lab/notcinema-bot/internal/health"
	"github.com/cavnfox-lab/notcinema-bot/internal/store"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	healthCheck := flag.Bool("health", false, "check the heartbeat files and exit 0 (healthy) or 1")
	flag.Parse()
	if *healthCheck {
		if err := health.Check(dataDir(), time.Now()); err != nil {
			os.Stderr.WriteString(err.Error() + "\n")
			os.Exit(1)
		}
		return
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(log); err != nil {
		log.Error("stopped", "err", err)
		os.Exit(1)
	}
}

func dataDir() string {
	if d := os.Getenv("NOTCINEMA_DATA_DIR"); d != "" {
		return d
	}
	return "/data"
}

func run(log *slog.Logger) error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	log.Info("starting", "version", version, "config", config.Redacted(cfg))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()

	st, err := store.New(cfg.DataDir)
	if err != nil {
		return err
	}
	dc, err := discordgw.New(cfg.BotToken, cfg.GuildID, "", log)
	if err != nil {
		return err
	}
	bus := app.NewBus(log)
	deps := core.Deps{
		Cfg:    cfg,
		DC:     dc,
		Store:  st,
		Events: bus,
		Log:    log,
		Now:    time.Now,
	}
	// Adding a feature is one line here.
	features := []core.Feature{
		gatewayBeat{deps},
	}
	return app.Run(ctx, deps, bus, features)
}

// gatewayBeat records the "gateway" heartbeat. The app starts features only
// after Discord has opened, so the beat means the gateway is connected.
type gatewayBeat struct{ deps core.Deps }

func (gatewayBeat) Name() string             { return "gatewaybeat" }
func (gatewayBeat) Commands() []core.Command { return nil }
func (g gatewayBeat) Run(ctx context.Context) error {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		if err := health.Beat(g.deps.Cfg.DataDir, "gateway", g.deps.Now()); err != nil {
			g.deps.Log.Warn("heartbeat failed", "part", "gateway", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}
