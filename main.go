// Command notcinema-bot is the NotCinema Discord bot: one process that dials
// out to Discord, Silo, authentik and HolyArrs and never listens on a port.
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/cavnfox-lab/notcinema-bot/internal/app"
	"github.com/cavnfox-lab/notcinema-bot/internal/authentik"
	"github.com/cavnfox-lab/notcinema-bot/internal/config"
	"github.com/cavnfox-lab/notcinema-bot/internal/core"
	"github.com/cavnfox-lab/notcinema-bot/internal/discordgw"
	"github.com/cavnfox-lab/notcinema-bot/internal/features/account"
	"github.com/cavnfox-lab/notcinema-bot/internal/features/announce"
	"github.com/cavnfox-lab/notcinema-bot/internal/features/dashboard"
	"github.com/cavnfox-lab/notcinema-bot/internal/features/notify"
	"github.com/cavnfox-lab/notcinema-bot/internal/features/requests"
	"github.com/cavnfox-lab/notcinema-bot/internal/health"
	"github.com/cavnfox-lab/notcinema-bot/internal/holyarrs"
	"github.com/cavnfox-lab/notcinema-bot/internal/people"
	"github.com/cavnfox-lab/notcinema-bot/internal/prefs"
	"github.com/cavnfox-lab/notcinema-bot/internal/silo"
	"github.com/cavnfox-lab/notcinema-bot/internal/store"
	"github.com/cavnfox-lab/notcinema-bot/internal/watch"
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
	slog.SetDefault(log)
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
	staff := people.NewStaff(dc, cfg.StaffChannel, time.Now)

	siloClient := silo.New(cfg.SiloURL, cfg.SiloAdminKey, nil)
	admin := beatingSilo{siloClient.Admin(), cfg.DataDir, time.Now}
	ident := beatingIdentity{authentik.New(cfg.AuthentikURL, cfg.AuthentikToken, nil), cfg.DataDir, time.Now}
	book := people.New(ident, admin, st, staff, log, time.Now)
	watcher := watch.New(admin, st, staff, bus.Publish, time.Now)

	deps := core.Deps{
		Cfg:    cfg,
		Silo:   siloClient,
		Bot:    core.Viewer{Key: cfg.SiloBotKey, ProfileID: cfg.SiloBotProfileID},
		Cal:    holyarrs.New(cfg.HolyArrsURL, cfg.HolyArrsKey, nil),
		People: book,
		Prefs:  prefs.New(st),
		Staff:  staff,
		DC:     dc,
		Store:  st,
		Events: bus,
		Log:    log,
		Now:    time.Now,
	}

	// Features subscribe to the bus in their constructors, so build them
	// before anything that publishes starts.
	fs := append(features(deps), gatewayBeat{deps})

	// Background work that is not a feature stops on ctx and is awaited.
	// The watch waits for the first people refresh so ByUser can answer.
	var wg sync.WaitGroup
	tasks := map[string]func(context.Context) error{
		"people": book.Run,
		"watch":  func(c context.Context) error { return runAfterReady(c, book.Ready(), watcher.Run) },
	}
	for name, fn := range tasks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := fn(ctx); err != nil && ctx.Err() == nil {
				log.Error("background task stopped", "task", name, "err", err)
			}
		}()
	}

	runErr := app.Run(ctx, deps, bus, fs)
	stop()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		log.Warn("background tasks did not stop in 10s")
	}
	return runErr
}

// runAfterReady waits for ready (or ctx), then runs fn.
func runAfterReady(ctx context.Context, ready <-chan struct{}, fn func(context.Context) error) error {
	select {
	case <-ready:
		return fn(ctx)
	case <-ctx.Done():
		return nil
	}
}

// features is the feature list. Adding a feature is one line here.
func features(d core.Deps) []core.Feature {
	return []core.Feature{
		account.New(d),
		requests.New(d),
		notify.New(d),
		dashboard.New(d),
		announce.New(d),
	}
}

// beatingIdentity records the "authentik" heartbeat after each successful read.
type beatingIdentity struct {
	core.Identity
	dir string
	now func() time.Time
}

func (b beatingIdentity) DiscordLinks(ctx context.Context) (map[string]string, error) {
	m, err := b.Identity.DiscordLinks(ctx)
	if err == nil {
		_ = health.Beat(b.dir, "authentik", b.now())
	}
	return m, err
}

// beatingSilo records the "silo" heartbeat after each successful request poll.
type beatingSilo struct {
	core.SiloAdmin
	dir string
	now func() time.Time
}

func (b beatingSilo) AllRequests(ctx context.Context) ([]core.Request, error) {
	r, err := b.SiloAdmin.AllRequests(ctx)
	if err == nil {
		_ = health.Beat(b.dir, "silo", b.now())
	}
	return r, err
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
