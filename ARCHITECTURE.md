# Architecture

One pure-Go binary (`CGO_ENABLED=0`) in a distroless container. It never listens on a port: it
dials out to the Discord gateway, Silo, authentik and HolyArrs.

## Shape: ports and adapters

```text
              +------------------- features -------------------+
              | (added one package at a time under internal/features/) |
              +----------------------+--------------------------+
                                     | depends only on
                           +---------v---------+
                           |   internal/core   |  domain types + ports
                           +---^-------^-------+
                    implements |       | implements
              +----------------+       +--------------------+
              | adapters (Silo, authentik, HolyArrs, ...)   | internal/discordgw
              +---------------------------------------------+
                internal/postergrid (pure: posters in, one JPEG out)
                internal/store (JSON files)  internal/config (env)
                internal/health (heartbeat files)  internal/app (bus, router, runner)
                                 main.go wires it all
```

Rules:
- `internal/core` imports only the standard library. Everything else imports `core`.
- Features import `core` only: never `discordgo`, never a wire format, never each other.
- Adapters translate wire shapes to `core` types and wire errors to `core.Err*` or `core.Refused`.
- Only `main.go` names concrete types. Only `internal/discordgw` imports `discordgo` or
  `gorilla/websocket`. Only `internal/postergrid` imports `golang.org/x/image`.
- Nothing a non-staff person sees may contain the media manager's name or a `.lan` address.
- `internal/coretest` holds in-memory fakes of the ports for tests.

## Runtime

`main` -> config -> store -> Discord gateway -> Silo, authentik and HolyArrs clients -> staff, people and watch -> features -> `app.Run`. Features are built first (so `notify` is subscribed before anything publishes). `people.Run` and `watch.Run` run in their own goroutines on the same context, and the watch starts only after the first good people refresh (`Book.Ready`); on SIGINT or SIGTERM main waits up to 10 s for them. The runner opens Discord
(retrying with backoff), then runs each feature in its own goroutine, restarting one that fails
without touching the others. Features subscribe to the event bus in their constructors.

## Health

Parts write `<data dir>/health/<part>` (unix seconds). `-health` requires `gateway`, `silo` and
`authentik` to be fresh: under 5 minutes for `gateway` and `silo`, under 11 for `authentik` (one missed 5-minute refresh). `gateway` beats every minute from the first successful Open until shutdown; `silo` after each successful request poll; `authentik` after each successful read of the Discord links (both through small wrappers in `main.go`).

## Packages

| Package | Role |
| --- | --- |
| `internal/core` | Domain types and ports; standard library only |
| `internal/config` | Reads `NOTCINEMA_` variables; `Redacted` for logs |
| `internal/store` | Atomic JSON files in the data folder |
| `internal/health` | Heartbeat files and the `-health` check |
| `internal/silo` | Silo client (per-person calls) and the admin adapter |
| `internal/authentik` | Discord links from authentik |
| `internal/holyarrs` | Upcoming-release calendar and artwork |
| `internal/people` | Discord to authentik to Silo mapping, key reconcile, staff channel posts |
| `internal/watch` | Polls requests every 60 s and publishes events |
| `internal/prefs` | Each person's alert choice |
| `internal/postergrid` | Posters in, one JPEG out |
| `internal/discordgw` | The only package that uses discordgo |
| `internal/app` | Event bus, interaction router, feature runner |
| `internal/features/account` | `/link`, `/alerts`, `/privacy` |
| `internal/features/requests` | `/search`, `/request`, `/status` |
| `internal/features/notify` | DMs on approved, declined and ready |
| `internal/features/dashboard` | The dashboard message, every 15 min |
| `internal/features/announce` | New-title and new-season announcements, every 5 min |
| `internal/coretest` | In-memory fakes for tests |
