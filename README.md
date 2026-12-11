# notcinema-bot

The NotCinema Discord bot. One Go binary that dials out to Discord, Silo, authentik and
HolyArrs and never listens on a port. It is built in tasks: this is the skeleton (core types
and ports, config, health check, the Discord gateway and CI). Features land on top of it.

## Run

```text
docker run --rm \
  -e NOTCINEMA_DISCORD_TOKEN=... -e NOTCINEMA_GUILD_ID=... \
  -e NOTCINEMA_SILO_ADMIN_KEY=... -e NOTCINEMA_SILO_BOT_KEY=... -e NOTCINEMA_AUTHENTIK_TOKEN=... \
  -v notcinema-bot:/data ghcr.io/cavnfox-lab/notcinema-bot:<version>
```

| Variable (all `NOTCINEMA_`) | Needed | Default |
| --- | --- | --- |
| `DISCORD_TOKEN`, `GUILD_ID` | yes | |
| `SILO_ADMIN_KEY`, `SILO_BOT_KEY`, `AUTHENTIK_TOKEN` | yes | |
| `DASHBOARD_CHANNEL_ID`, `ANNOUNCE_CHANNEL_ID`, `STAFF_CHANNEL_ID` | no | |
| `HOLYARRS_KEY` | no | |
| `SILO_URL` | no | `http://silo:8080` |
| `AUTHENTIK_URL` | no | `http://authentik-server:9000` |
| `HOLYARRS_URL` | no | `http://holyarrs:6262` |
| `DATA_DIR` | no | `/data` |

Health check: `/notcinema-bot -health` exits 0 when the `gateway`, `silo` and `authentik`
heartbeats in `<data dir>/health/` are under 5 minutes old, else 1.

## Develop

```text
go vet ./... && go test ./...
```

See [ARCHITECTURE.md](ARCHITECTURE.md). Security reports: [SECURITY.md](SECURITY.md). MIT licence.
