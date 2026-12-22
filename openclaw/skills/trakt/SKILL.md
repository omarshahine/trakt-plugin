---
name: trakt
description: |
  Search movies/shows, view watch history, check watchlist, track progress, and mark items as watched on Trakt.tv.
  Use when the user asks what they've been watching, what's on their watchlist, what's in progress,
  wants to find a movie or show, mark something as watched, or asks about their Trakt activity.
license: MIT
metadata:
  author: Omar Shahine
  version: 2.0.0
  openclaw:
    requires:
      bins: [trakt-cli]
---

# Trakt Skill

View watch history, watchlist, progress, search, and mark items as watched on Trakt.tv.

All commands support `--json` for machine-readable output. **Always use `--json` for data processing.**

## Authentication through the tool

Call `trakt_auth` with `action: "start"` for initial setup. Present the returned
verification URL and user code immediately so the user can approve. Then call
`trakt_auth` with `action: "poll"` and the exact returned session handle. Wait at
least the returned interval before each subsequent poll. Stop on authenticated
status, expiry or an error; do not start repeated new sessions while approval is
pending. On Windows, ask the user to complete initial authentication with
`trakt-cli auth` locally. On POSIX systems, the matching CLI must support
`auth --session`; update an older CLI or use local interactive authentication.

## Commands

### Progress (In-Progress Shows)

Shows which watchlist shows are started but not finished, not started, or completed.

```bash
trakt-cli progress --json
trakt-cli progress --all --json
```

- Default: shows only in-progress items + summary counts
- `--all`: includes not_started and completed lists
- JSON output: `{ "in_progress": [...], "summary": { "in_progress": N, "not_started": N, "completed": N } }`
- Each item: `{ "title", "year", "trakt_id", "aired", "watched", "remaining", "percent", "status", "next_episode" }`

### Watchlist

```bash
trakt-cli watchlist --json
trakt-cli watchlist --type shows --limit 100 --json
trakt-cli watchlist --type movies --json
```

- JSON output: `{ "items": [{ "type", "title", "year", "trakt_id", "added_at" }], "page", "page_count", "item_count" }`
- `--type`: filter by `movies` or `shows`
- `--limit`: items per page (default 10)
- `--page`: page number

### Watch History

```bash
trakt-cli history --json
trakt-cli history --type shows --limit 20 --json
trakt-cli history --type movies --json
```

- JSON output: `{ "items": [{ "type", "title", "year", "watched_at", "season", "episode", "show_title" }], ... }`
- Episodes include `show_title`, `season`, `episode` fields

### Mark as Watched

```bash
trakt-cli history add "Pluribus" --json
trakt-cli history add "The Sopranos" "The Wire" --json
trakt-cli history add --type movie "The Godfather" --json
trakt-cli history add --watched-at 2025-06-15 "Dark" --json
trakt-cli history add --rewatch "Severance" --json
```

- Searches by name, prefers exact title matches
- For shows, only episodes that have aired **and** are not yet in your
  history are added: catching up on a partially watched show never creates
  duplicate plays, and a fully caught-up show adds nothing
- Season 0 (specials) is never marked watched, so this agrees with what
  `progress` reports
- `--rewatch` deliberately records another play for every aired episode,
  including ones already watched. Use it only when the user actually means
  a rewatch; without it a finished show is a no-op
- Repeated titles (or aliases resolving to the same show) are handled once
  per call — later matches add nothing and come back with a
  `duplicate_of` field in `queries` (text output: `duplicate of "<query>"`)
- Every requested title gets a `queries` entry in JSON output, show or
  movie alike (`query`, `type`): matched titles carry `matched` (shows
  also `new_episodes` / `already_watched_episodes`), titles that match
  nothing have no `matched` field, and a title whose Trakt search failed
  carries `search_error` — so a failed lookup is distinguishable from
  "not found"
- `--type show` (default) or `--type movie`
- `--watched-at`: RFC3339 or YYYY-MM-DD (defaults to now)
- Accepts multiple titles in one call
- JSON output: `{ "added_episodes": N, "added_movies": N, "not_found_movies": N, "not_found_shows": N, "not_found_seasons": N, "not_found_episodes": N, "queries": [{ "query", "type", "matched", "new_episodes", "already_watched_episodes", "duplicate_of", "search_error" }] }`
- A show whose pending-episode lookup fails is skipped and reported in an
  additive `skipped_shows` array; if every lookup fails, nothing is written
  and the command exits 1 with `{"error": "pending episode lookup failed", "skipped_shows": [...]}`
- On a Trakt rate limit (429) the command stops immediately, syncs nothing,
  and exits 1 with `{"error": ..., "retry_after": N}` (marker also on
  stderr) — wait out `retry_after` before calling any trakt tool again

### Remove One Watch

Use `trakt_history_remove_event` with the exact string history-event ID,
movie/episode media ID and full timestamp from history. Preview first; apply
only with explicit user authorization and a matching `expect_user`. Never
replay an uncertain deletion. The legacy title-based bulk deletion tool has
been removed. Do not fall back to CLI `history remove`, which erases every
watch of a matched title.

### Streaming Sync (opt-in)

Only if the user has set up `~/.config/trakt-cli/sync.yaml` (otherwise `sync` reports `"enabled": false` and does nothing).

```bash
trakt-cli sync --dry-run --json
trakt-cli sync --json
trakt-cli sync approve "Title"
trakt-cli sync deny "Title"
```

- JSON output: `{ "enabled", "sources": {name: {items, error}}, "planned", "pending_review", "skipped_denied", "skipped_old", "already_watched", "unresolved", "added" }`
- Confirmed episodes of shows already in history sync automatically; so does a short unbroken run of episodes between the highest logged one in a season and the Up Next position (`"inferred": true`). New shows, all movies, and other implied episodes (e.g. skipped ones, a season with nothing logged, or a show the service numbers differently from Trakt) land in `pending_review` and are NOT written. Ask the user before running `sync approve` for any title; never approve on their behalf
- Approving a show also adds the unwatched half when the service splits one Trakt season in two. If the held episodes run past what the user watched, do not suggest approval; the user should log the watched ones by hand on trakt.tv (`history add` adds every aired episode)
- Each `pending_review` entry has `hold_keys` (`show:<trakt id>:s<season>` or `movie:<trakt id>`), stable across runs. A key not seen in earlier runs is a new hold
- `unresolved` also lists seasons Up Next reports as finished whose last episode Trakt could not confirm; nothing is written for them
- Use `sync deny` for titles the user says belong to someone else

### Search

```bash
trakt-cli search "Shogun" --json
trakt-cli search "Inception" --type movie --json
```

- JSON output: `{ "items": [{ "type", "title", "year", "trakt_id", "imdb" }] }`
- `--type`: `movie`, `show`, or `movie,show` (default)

## Notes

- Always use `--json` flag — raw table output is for human use only
- No shell constructs (pipes, redirects, chaining)
- Auth stored in `~/.trakt.yaml` (OAuth device flow)

## Changelog

- **v2.3.0** — Add opt-in `sync` (`trakt_sync` tool, only when `syncEnabled`): imports watched items from Apple TV Up Next, Netflix, HBO Max and Paramount+ with a deny list, profile checks, and a `pending_review` queue (`sync approve` / `sync deny`) for new shows, movies and implied episodes
- **v2.0.0** — Add `progress` command, `--json` flag for all commands (agent-friendly output)
- **v1.1.0** — Add `watchlist` command, `--type` filter for `history`, `history add` with `--watched-at`
- **v1.0.0** — Initial skill (upstream `history` and `search` only)
