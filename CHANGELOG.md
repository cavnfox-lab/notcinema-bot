# Changelog

## 0.1.2

- Recently added and announcements show new seasons of shows already in the library; one post
  per season. Shows are read from episodes (`GET /api/v2/catalog?type=episode`, still scope
  `catalog:read`), because a show's own date is when it first reached the library.
- Recently added lists a show once, named by its newest season (`Severance · Season 2`); a
  show whose newest season is 1 shows just its title.
- Announcements: season 1 of a show the bot does not know is the new-title post; a later
  season posts `**{Show}** — Season {N} is on NotCinema`. Several seasons of one show at once
  make one post, weekly episodes of an announced season never post again, and specials are
  ignored. The first check after upgrading learns the seasons it lists without posting them.

## 0.1.1

Fixes found by checking the bot against the Silo the homelab runs.

- Image: carries the `org.opencontainers.image.source` label so GHCR links the package to
  this repository (0.1.0's push was refused without it; 0.1.0 was never published).
- Shows: Silo's media type is `series`, not `tv`. Shows can be searched and requested again;
  other media types are skipped, and a detail of another type than the one asked for is
  refused, so a show's Request button can no longer request an unrelated movie.
- Key deletes send `If-Match: *`, which Silo requires. Before this, reconcile, Forget me and
  the left-over sweep could not delete any key.
- Recently added and announcements read `GET /api/v2/catalog` (scope `catalog:read`). The bot
  key needs the scopes `requests` and `catalog:read`. A show counts as new once, when it first
  reaches the library. A season or episode is named by its show, never "Season N". Presigned
  poster URLs are fetched without a key.
- The image ships `/data` owned by uid 65532, so a new named volume is writable. Recreate a
  volume made from the 0.1.0 image.
- `/link`, `/alerts` and Forget me acknowledge Discord before slow work.
- `/status` shows where each request stands (Silo's state, the plugin's wording, the decline
  reason), and search results that cannot be requested say why.
- A member over their request quota sees Silo's own quota text instead of the generic failure,
  and the Request button is not offered once Silo says the title cannot be requested (quota,
  requests off, blocked), for shows as well as movies.
- A stored key that Silo no longer has is dropped at the next reconcile ("gone from Silo"), and
  the next command makes a fresh one.

## 0.1.0

- First release: `/link`, `/alerts`, `/privacy`, `/search`, `/request`, `/status`.
- DMs when a request is approved, declined or ready; a dashboard; new-title announcements.
- Per-person Silo requests keys made and removed from authentik Discord links.
- Heartbeat health check for the gateway, Silo and authentik.
