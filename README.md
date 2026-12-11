# notcinema-bot

The NotCinema Discord bot. One Go binary that dials out to Discord, Silo, authentik and
HolyArrs and never listens on a port.

It lets members of the Discord server search and request movies and shows, tells them by DM
when a request is approved, declined or ready to watch, keeps a dashboard of what was added
and what is coming, and announces new titles and each new season of a show. Each person's Discord account is matched to
their NotCinema account through authentik; the bot makes a limited requests key for them and
removes it when they unlink Discord.

## Commands

| Command | What it does |
| --- | --- |
| `/link` | Shows which NotCinema account your Discord is linked to |
| `/alerts on\|off` | Turns DMs about your requests on or off |
| `/privacy` | Says what the bot keeps about you |
| `/search query` | Finds a movie or show |
| `/request title` | Asks for a movie or show |
| `/status` | Lists your requests |

## Run

```text
docker run --rm \
  -e NOTCINEMA_DISCORD_TOKEN=... -e NOTCINEMA_GUILD_ID=... \
  -e NOTCINEMA_SILO_ADMIN_KEY=... -e NOTCINEMA_SILO_BOT_KEY=... -e NOTCINEMA_SILO_BOT_PROFILE_ID=... \
  -e NOTCINEMA_AUTHENTIK_TOKEN=... -e NOTCINEMA_HOLYARRS_KEY=... \
  -v notcinema-bot:/data ghcr.io/cavnfox-lab/notcinema-bot:<version>
```

| Variable (all `NOTCINEMA_`) | Needed | Default |
| --- | --- | --- |
| `DISCORD_TOKEN`, `GUILD_ID` | yes | |
| `SILO_ADMIN_KEY`, `SILO_BOT_KEY`, `AUTHENTIK_TOKEN`, `HOLYARRS_KEY` | yes | |
| `SILO_BOT_PROFILE_ID` (the profile the bot key acts as; not a secret) | yes | |
| `DASHBOARD_CHANNEL_ID`, `ANNOUNCE_CHANNEL_ID`, `STAFF_CHANNEL_ID` | no | |
| `SILO_URL` | no | `http://silo:8080` |
| `AUTHENTIK_URL` | no | `http://authentik-server:9000` |
| `HOLYARRS_URL` | no | `http://holyarrs:6262` |
| `DATA_DIR` | no | `/data` |

Required means the bot will not start without it. The dashboard, announcements and staff
posts are skipped when their channel is not set.

Silo keys:

- `SILO_ADMIN_KEY`: an unscoped key on an admin account. The bot lists accounts, their
  identities, profiles and keys, reads all requests, and makes and deletes the per-person
  keys labelled `NotCinema Discord bot` (scope `requests`).
- `SILO_BOT_KEY`: a key on an ordinary, non-admin account (`notcinema-bot`) with the scopes
  `requests` and `catalog:read`, used as the profile `SILO_BOT_PROFILE_ID`. `requests` serves `/search`
  for people who are not linked; `catalog:read` serves Recently added and the announcements
  (`GET /api/v2/catalog`: movies, and episodes folded into seasons). Posters are presigned URLs fetched without a key.

Health check: `/notcinema-bot -health` exits 0 when the `gateway`, `silo` and `authentik`
heartbeats in `<data dir>/health/` are fresh, else 1: under 5 minutes old for `gateway` and
`silo`, under 11 for `authentik` (it beats on the 5-minute people refresh).

## Develop

```text
go vet ./... && go test -race ./...
```

See [ARCHITECTURE.md](ARCHITECTURE.md). Security reports: [SECURITY.md](SECURITY.md). MIT licence.
