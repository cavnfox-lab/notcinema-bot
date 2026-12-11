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

`main` -> config -> store -> Discord gateway -> features -> `app.Run`. The runner opens Discord
(retrying with backoff), then runs each feature in its own goroutine, restarting one that fails
without touching the others. Features subscribe to the event bus in their constructors.

## Health

Parts write `<data dir>/health/<part>` (unix seconds). `-health` requires `gateway`, `silo` and
`authentik` to be under 5 minutes old. Only `gateway` is written so far.
