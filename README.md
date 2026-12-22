# trakt-plugin

```
████████╗██████╗  █████╗ ██╗  ██╗████████╗     ██████╗██╗     ██╗
╚══██╔══╝██╔══██╗██╔══██╗██║ ██╔╝╚══██╔══╝    ██╔════╝██║     ██║
   ██║   ██████╔╝███████║█████╔╝    ██║       ██║     ██║     ██║
   ██║   ██╔══██╗██╔══██║██╔═██╗    ██║       ██║     ██║     ██║
   ██║   ██║  ██║██║  ██║██║  ██╗   ██║       ╚██████╗███████╗██║
   ╚═╝   ╚═╝  ╚═╝╚═╝  ╚═╝╚═╝  ╚═╝   ╚═╝        ╚═════╝╚══════╝╚═╝
```

A CLI and AI agent plugin for [Trakt.tv](https://trakt.tv) using the [Trakt API](https://trakt.docs.apiary.io/). Search movies and shows, view and manage your watchlist (add/remove), view and edit watch history (add/remove), track show progress, check the upcoming-episodes calendar, and mark items as watched.

Ships as both a standalone Go CLI and as plugins for [OpenClaw](https://docs.openclaw.ai/) and [Claude Code](https://claude.ai/claude-code).

## Installation

### Go CLI

```bash
go install github.com/omarshahine/trakt-plugin@latest
```

Or grab a binary from the [releases](https://github.com/omarshahine/trakt-plugin/releases).

### OpenClaw Plugin

```bash
openclaw plugins install trakt-tools
```

### Claude Code Plugin

```bash
claude --plugin-dir /path/to/trakt-plugin
```

### From Source

```bash
git clone https://github.com/omarshahine/trakt-plugin
cd trakt-plugin
go build -o trakt-cli .
```

## Authentication

```
trakt-cli auth
Please go to https://trakt.tv/activate and enter the following code: XXXXXXXX
Successfully authenticated, creds written to ~/.trakt.yaml
```

The CLI ships with built-in OAuth credentials. To use your own Trakt API app, set `TRAKT_CLIENT_ID` and `TRAKT_CLIENT_SECRET` in the child process environment. The existing flags remain supported for interactive use; environment variables keep secrets out of command-line arguments.

For tools and scripts, `trakt-cli auth --json` returns verification instructions immediately. Show the returned `verification_url` and `user_code` to the user, retain the opaque `session`, and wait at least `interval` seconds before calling `trakt-cli auth --json --session SESSION_FROM_START`. Replace `SESSION_FROM_START` with the returned handle. Each poll makes at most one token request; a `pending` response includes the next interval, and `authenticated` means credentials were saved successfully.

Pending sessions expire and are stored in the owner-private `~/.config/trakt-cli/auth-sessions/` directory. Device codes, client secrets and tokens are never part of the JSON response. Machine sessions require private POSIX storage; Windows users should run the interactive `trakt-cli auth` command locally. The CLI rejects symlinked or non-file credential destinations and reports persistence failures instead of claiming success.

## Commands

All commands support `--json` for machine-readable output.

### search

Search for movies and TV shows.

```bash
trakt-cli search "Severance"
trakt-cli search "Inception" --type movie --json
```

| Flag | Values | Default |
|------|--------|---------|
| `--type` | `movie`, `show`, `movie,show` | `movie,show` |

### history

View watch history.

```bash
trakt-cli history --json
trakt-cli history --type shows --limit 20
trakt-cli history --type movies --json
```

| Flag | Description | Default |
|------|-------------|---------|
| `--type` | `movies` or `shows` | all |
| `--limit` | Items per page | 10 |
| `--page` | Page number | 1 |

### history add

Mark movies or shows as watched. Searches by title and prefers exact matches.

For shows, only episodes that have aired **and** are not already in your watch history are added — catching up on a partially watched show never creates duplicate plays, and a fully caught-up show adds nothing. Season 0 (specials) is never marked watched, matching what `progress` reports. Movies are always added as a new watch.

To deliberately record a rewatch, pass `--rewatch`: it adds a play for every aired episode, including ones you have already seen. Without it, a show you have finished is a no-op.

```bash
trakt-cli history add "Severance" --json
trakt-cli history add "The Sopranos" "The Wire" --json
trakt-cli history add --type movie "The Godfather" --json
trakt-cli history add --watched-at 2025-06-15 "Dark" --json
trakt-cli history add --rewatch "Severance" --json
```

| Flag | Description | Default |
|------|-------------|---------|
| `--type` | `show` or `movie` | `show` |
| `--watched-at` | YYYY-MM-DD or RFC3339 | now |
| `--rewatch` | Add a play for every aired episode, including watched ones | `false` |

JSON output includes a `queries` array with per-query detail for every requested title, show or movie alike (`query`, `type`, `matched`; shows also `new_episodes`, `already_watched_episodes`; a `--rewatch` entry carries `rewatch: true` instead of the episode counters). A title that matches nothing has no `matched` field; a title whose Trakt search failed carries `search_error` instead.

### history remove

Legacy manual CLI command. Agent tools do not expose this bulk deletion path;
use preview-first `trakt_history_remove_event` to remove one dated watch.

Undo a mark-as-watched. Removing a show wipes ALL its episode plays; removing a movie wipes all its watches. This legacy command removes all plays by media ID. For one dated watch, use
`history remove-event` with the exact history-event ID and matching guards.

```bash
trakt-cli history remove "Severance" --json
trakt-cli history remove --type movie "The Godfather" --json
```

| Flag | Description | Default |
|------|-------------|---------|
| `--type` | `show` or `movie` | `show` |

### Custom lists (read-only)

```bash
trakt-cli lists --limit 100 --page 1 --json
trakt-cli lists items --list 12345 --limit 100 --page 1 --json
trakt-cli lists items --list weekend-films --json
```

Uses your existing login and reads your own lists, including private lists your
account can access. Use a Trakt ID or slug from `lists`, not a display name.
`--page` must be positive; `--limit` is 1-1000 (default 10).

JSON output is `{ "items": [...], "page", "limit", "page_count", "item_count" }`.
Records preserve **all fields returned by the API**, including list metadata,
item IDs, ranks, timestamps, notes and mixed movie/show/season/episode/person
records. Fields present in the website export but omitted by the API cannot be
reconstructed by these commands. Pagination values come from response headers;
missing headers are empty strings, not an assertion that the data is complete.
Follow `page_count` where provided. No automatic all-pages export is performed.
These commands never create, edit, reorder or delete lists and are not a full
account backup or restore feature. API failures exit nonzero.

OpenClaw exposes `trakt_lists` and `trakt_list_items` with the same pagination
parameters (`trakt_list_items` also requires `list`). Both the plugin and the
companion CLI must include this feature; an older CLI will reject `lists`.

### watchlist

View your watchlist.

```bash
trakt-cli watchlist --json
trakt-cli watchlist --type shows --limit 100
trakt-cli watchlist --type movies --json
```

| Flag | Description | Default |
|------|-------------|---------|
| `--type` | `movies` or `shows` | all |
| `--limit` | Items per page | 10 |
| `--page` | Page number | 1 |

### watchlist add

Add movies or shows to your watchlist. Searches by title and prefers exact matches. Items already on the list are reported under `existing_*` counts (not an error).

```bash
trakt-cli watchlist add "Severance" --json
trakt-cli watchlist add "The Bear" "Shrinking" --json
trakt-cli watchlist add --type movie "Oppenheimer" --json
```

| Flag | Description | Default |
|------|-------------|---------|
| `--type` | `show` or `movie` | `show` |

### watchlist remove

Remove movies or shows from your watchlist. Searches by title. Items that were not on the list are silent no-ops (`deleted_*=0`, not an error).

```bash
trakt-cli watchlist remove "Severance" --json
trakt-cli watchlist remove --type movie "Oppenheimer" --json
```

| Flag | Description | Default |
|------|-------------|---------|
| `--type` | `show` or `movie` | `show` |

### calendar

Show upcoming episodes of shows you watch. This is the only read command that returns **forward-looking** data — ideal for proactive "what airs next?" workflows.

```bash
trakt-cli calendar --json
trakt-cli calendar --days 14 --json
trakt-cli calendar --start 2026-04-10 --days 7 --json
trakt-cli calendar --new --days 30 --json  # series premieres only
```

| Flag | Description | Default |
|------|-------------|---------|
| `--days` | Number of days to look ahead | 7 |
| `--start` | Start date (YYYY-MM-DD) | today |
| `--new` | Only series premieres (S01E01 airings) | off |

### progress

Show watch progress for watchlist TV shows.

```bash
trakt-cli progress --json
trakt-cli progress --all --json
```

| Flag | Description | Default |
|------|-------------|---------|
| `--all` | Include not_started and completed | in-progress only |

### sync (opt-in)

Imports what you watched on streaming services into your Trakt history, using your own signed-in browser sessions. **Off by default**: it does nothing until you create a config file, so existing installs are unaffected.

```bash
trakt-cli sync --dry-run          # preview
trakt-cli sync                    # write
trakt-cli sync approve "Title"    # allow a held title
trakt-cli sync deny "Title"       # never sync a title
```

Sources:

| Source | What it reads |
|--------|---------------|
| `upnext` | Apple TV app Up Next via tv.apple.com. Covers apps that report to the TV app (Apple TV+, iTunes, Paramount+, Hulu, HBO Max, Peacock, Prime Video) on all your Apple devices. "Next episode" at E*n* confirms E*n*−1, even if E*n* is upcoming, and "Next season" can confirm the end of the previous one. Other earlier episodes are only implied (see Catch-up below). If a show disappears from Up Next after its latest episode, the shelf provides no watch to import. |
| `netflix` | Viewing Activity for one profile (accounts are shared, so set `profile`) |
| `hbomax` | Per-episode completion for shows seen in Up Next or HBO Max's Continue Watching; verifies the session is on `profile` |
| `paramount` | Keep Watching row; an episode at or past `min_progress` percent counts as watched; verifies the session is on `profile` |

Safety rules, in order: titles on `deny` are dropped; items older than `since` are dropped; items already in your history are skipped. Confirmed watches of shows you already have plays for sync automatically. **Any other show, every movie, and any implied episode outside the catch-up rule below is held for review** (listed as "Needs your review", nothing written) until you `approve` it, so someone else using your account never lands in your history.

**Catch-up.** Up Next gives one position per show, so the episodes before it are only implied. For a show already in your history, they are added without approval when they form an unbroken run in one season: from the episode after the highest one you have logged in that season, up to the one before the position. With E2 logged and "Continue" at E6, sync adds E3 to E5, never E6. These stay held:

- episodes below the highest logged one (you may have skipped them)
- a season with no logged episode, and any season earlier than one you have logged (a rewatch)
- a run of more than 10 episodes
- a show with two different positions in Up Next, specials included, even under two titles that `overrides` maps to one Trakt show
- a run with an episode that had not aired at the position's time
- a position Trakt does not list, or lists with a clearly different episode title, which means the service numbers the show differently
- every run, when Up Next could not be read completely or a Trakt title lookup failed, because a second position could be missing

A missing or generic title ("Episode 5") neither proves nor contradicts anything, and neither does a matching title that the show uses more than once. Specials (season 0) are never inferred.

**Finished seasons.** "Next season" at S*n*+1 E1 means you finished season *n*, but services can split one Trakt season in two. So sync compares episode titles first. Two different positions, or an implied episode that had not aired at the position's time, hold the last episode too. Otherwise:

- Same title at the position as Trakt's S*n*+1 E1: sync adds the last episode of season *n*, and the catch-up rule covers the ones before it.
- Missing or generic title, or the same title when the show repeats it: sync adds only the last episode, and only if the one before it is already in your history.
- Different title: everything is held.

Seasons the position jumped over are not claimed. If Trakt does not list both seasons, or the last listed episode has not aired yet, the season is reported under `unresolved` and nothing is guessed.

**Before you approve.** Approving a show adds everything its position implies, now and in later runs. If the service splits one Trakt season in two, that includes the half you have not watched. Leave such a show unapproved and log the episodes by hand on trakt.tv. (`trakt-cli history add` is no help here: it adds every aired episode of a show.)

**Dates.** All episodes implied by one position share its time, because the real times are unknown. The last one gets that time and each earlier one is a second earlier, so your history sorts in episode order. If that would move an episode to the previous local day, outside `since` or before its air date, the whole run gets the position's time. For an approved show that time can itself be before an air date; it is used as is.

**Finding new holds.** With `--json`, every `pending_review` entry has `hold_keys`: `show:<trakt id>:s<season>` for each held season, or `movie:<trakt id>`. The CLI keeps no state. Save the keys after you act on them, and any key you have not saved is a new hold. More episodes held in the same season keep the same key.

```bash
trakt-cli sync --json > sync.json; status=$?
jq -r '.pending_review[].hold_keys[]' sync.json | sort -u
```

Always add new keys to the saved ones, and never replace the saved set: a run can leave out holds, for example after a temporary error.

Config (`~/.config/trakt-cli/sync.yaml`, or `TRAKT_SYNC_CONFIG`):

```yaml
enabled: true
# Prints cookies for a domain. JSON [{name,value}] or a "a=b; c=d" header.
cookie_command: "my-cookie-tool --json --domain {domain}"
since: 30d
deny: []      # other household members' shows
allow: []     # titles you approved (managed by `sync approve`)
sources:
  upnext:    { enabled: true }
  netflix:   { enabled: true, profile: "Your Profile" }
  hbomax:    { enabled: true, profile: "Your Profile" }
  paramount: { enabled: true, profile: "Your Profile", min_progress: 80 }
```

| Flag | Description | Default |
|------|-------------|---------|
| `--dry-run` | Preview without writing | off |
| `--source` | Only run these sources | all enabled |
| `--config` | Config path | `~/.config/trakt-cli/sync.yaml` |
| `--max-new-show-episodes` | Skip an approved never-logged show if more episodes than this would be added | 25 |

Exit status is non-zero when any source fails (other sources still sync), which suits a scheduled job. A live sync takes an exclusive lock for the current home directory before fetching sources. A second live sync exits with status 1 and reports `another sync is already running`. The lock is released when the first process exits. `--dry-run` skips the lock.

Same-title matches (remakes, reboots) are left unresolved rather than guessed; pin them with `overrides: {"Title": <trakt id>}`.

## AI Agent Plugins

### OpenClaw

The `openclaw/` directory contains a native OpenClaw plugin that registers typed tools: `trakt_search`, `trakt_history`, `trakt_history_add`, `trakt_history_remove_event`, `trakt_watchlist`, `trakt_watchlist_add`, `trakt_watchlist_remove`, `trakt_calendar`, `trakt_progress`, and `trakt_auth`. The opt-in `trakt_sync` tool is registered only when `syncEnabled` is true.

Install from ClawHub:
```bash
openclaw plugins install trakt-tools
```

Or locally:
```bash
openclaw plugins install -l ./openclaw
```

Configuration (via OpenClaw settings):
- `cliPath`: Path to trakt-cli binary (auto-detected on PATH)
- `clientId`: Trakt API client ID
- `clientSecret`: Trakt API client secret
- `syncEnabled`: register the opt-in `trakt_sync` tool (default `false`; also needs the sync config above)

### Claude Code

The `.claude-plugin/` and `skills/` directories provide a Claude Code plugin with a skill that teaches Claude how to use the CLI.

```bash
claude --plugin-dir /path/to/trakt-plugin
```

## Credits

Originally forked from [angristan/trakt-cli](https://github.com/angristan/trakt-cli). Extended with watchlist, progress, history add commands, `--json` output, and AI agent plugin packaging.

### Custom-list management (preview first)

```bash
# All commands below are OFFLINE previews; no login or requests are performed.
trakt-cli lists create --name "Weekend films" --privacy private --json
trakt-cli lists add --list 12345 --type movie --ids 55,56 --json
trakt-cli lists remove --list 12345 --type episode --ids 123 --json
trakt-cli lists notes --list 12345 --item 900 --notes "Watch together" --json
trakt-cli lists notes --list 12345 --item 900 --notes="" --json
trakt-cli lists reorder --list 12345 --rank 901,900,902 --json
```

Add **`--apply`** only when you intend to execute that write. The CLI resolves the
token's current account through settings rather than trusting a cached account
slug. It operates on that account's owned lists, not another owner's collaborative
lists. Preview `me` is a placeholder resolved only when applying. New lists default
to private; `link`, `friends` and `public` require explicit selection. Existing
`lists` and `lists items` reads remain read-only. Whole-list deletion is not added.

Membership uses canonical positive **Trakt media IDs**; supported types are
movie, show, season and episode. Notes/reordering instead use **list-entry IDs**
from `lists items`. IDs are strings at the CLI/plugin boundary and exact integer
JSON values on the wire, preserving large IDs. Duplicates and invalid IDs fail
before requests. Notes are limited to 500 Unicode code points; explicitly empty
notes clear them. **Notes require VIP**: apply checks the account first and refuses
to write for non-VIP accounts rather than reporting an ignored edit as success.
Free-account list/item limits can still reject creation/addition with HTTP 420.

Reorder requires a complete permutation of every current list-entry ID. Applying
reads all pages, checks IDs/counts and compares list metadata before/after reading;
missing headers, missing IDs, duplicates, stale ranks or detected changes abort
before writing. There is no transactional lock between preflight and POST. Manual
rank changes may not be visible while the list is displayed with another sort;
the command does not change the list's display-sort setting.

Mutations are never automatically replayed, including after 401, rate limits or
uncertain network outcomes. Inspect the list before a manual retry. Partial or
malformed success responses exit nonzero; structured CLI stdout and plugin error
results preserve available mutation outcomes, counts and `not_found`/`skipped_ids`.
An uncertain response does not prove nothing changed. Previews/results can contain
private list names/notes; do not publish them.

OpenClaw tools: `trakt_list_create`, `trakt_list_add`, `trakt_list_remove`,
`trakt_list_notes`, `trakt_list_reorder`. Each defaults to offline preview;
`apply: true` explicitly writes and requires login. Preview and obtain the user's
authorization before applying. No automatic fallback writes are performed.

Contract reference: [Trakt's published list routes](https://github.com/trakt/trakt-api/blob/master/projects/api/src/contracts/users/subroutes/userLists.ts).
Tests use synthetic local HTTP servers, not real Trakt writes. End-to-end server
acceptance and free-account limits need a separate test account; VIP-only notes
cannot be fully live-verified with a non-VIP account.

### Ratings and favorites (preview-first management)

```bash
# Read one page; follow page_count for full coverage.
trakt-cli ratings --type movie --page 1 --limit 100 --json
trakt-cli ratings --type season --json
trakt-cli favorites --type all --json

# Offline previews: no credential loading or Trakt requests.
trakt-cli ratings set --type movie --ids 55 --rating 8 --rated-at 2026-01-01T00:00:00Z --json
trakt-cli ratings remove --type episode --ids 123 --json
trakt-cli favorites add --type show --ids 55,56 --json
trakt-cli favorites remove --type movie --ids 55 --json
```

Ratings support movies, shows, seasons and episodes, using their own Trakt media
IDs rather than parent-show IDs. `set` adds or changes a rating, restricted to
integers 1-10. Optional `--rated-at` must be ISO8601 and is normalized to UTC;
omitting it uses server time. Favorites support movies/shows only. Input IDs are
canonical positive integer strings, preserve precision above 2^53 and must be
unique. Reads retain raw returned fields and pagination; missing pagination does
not assert completeness. Unknown media types and invalid arguments fail before
requests. No title-search guessing or nested show-to-episode expansion is done.

Writes require **both `--apply` and `--expect-user <account-slug>`**. The account is
resolved freshly from `/users/settings`; a mismatch aborts before the sync write.
`--expect-user` is a safety check, **not an account selector**. The CLI/plugin still
use the single `~/.trakt.yaml` login; separate named credential profiles are not
implemented. Do not replace a production login to run test-account experiments.
No token refresh/replay is attempted for the mutation itself. After 401, 420,
rate limits or uncertain network results, inspect account state before retrying.
HTTP 420 can indicate an account limit. Partial/unconfirmed counts, `not_found`
items and malformed responses exit nonzero, preserving available structured
outcomes/counts instead of reporting every requested change as successful.

OpenClaw tools: `trakt_ratings`, `trakt_rating_set`, `trakt_rating_remove`,
`trakt_favorites`, `trakt_favorite_add`, `trakt_favorite_remove`. Write tools
default to offline preview; explicit `apply: true` and matching `expect_user`
are required. Preview and obtain user authorization before applying. These tools
do not change watch history or custom lists. Favorite notes/reordering are not
included in this contribution.

Contracts: [Trakt sync routes](https://github.com/trakt/trakt-api/blob/master/projects/api/src/contracts/sync/index.ts),
[rating reads](https://github.com/trakt/trakt-api/blob/master/projects/api/src/contracts/users/subroutes/ratings.ts),
[favorite reads](https://github.com/trakt/trakt-api/blob/master/projects/api/src/contracts/users/subroutes/favorites.ts).
Tests use synthetic local HTTP servers; real service acceptance remains untested.
Live write verification requires an isolated test-account credential setup first.

## License

MIT

### Scoped raw backup (read-only Trakt access)

```bash
trakt-cli backup --output ./trakt-backup.zip --json
```

Creates a **new** ZIP with every page of history, watchlist, custom-list metadata,
each owned custom list's contents, movie/show/season/episode ratings,
movie/show/episode collections, and mixed movie/show favorites.
Also includes playback progress, watched movie/show summaries, hidden calendar/
progress/reset/recommendation items, comments including replies, all eight
website note categories, follow requests/followers/following/friends, liked
comments/lists, saved filters, and collaborated-list metadata.
Collections request `extended=metadata` and retain returned collection timestamps,
technical metadata, and nested season/episode data. Reuses the current login; does not change
Trakt or include OAuth credentials. Existing output files are never overwritten.
Keep the ZIP private. It contains your account data.

`manifest.json` records the explicit scope/exclusions, start/end times, per-resource
expected/actual counts, page counts, per-file SHA-256 checksums and `complete`.
Records retain API fields, item ordering and individual history event IDs (including
rewatches). Only list inventory and seen IDs, not all history pages, are held in memory.

Completeness requires valid stable page counts and page sizes, exact collected
counts, unique record IDs, matching list metadata counts, and an unchanged
`/sync/last_activities` marker. History totals on earlier pages can be stale:
the collected history count must match the terminal page's reported total.
Trakt does not provide a transactional snapshot: an unchanged activity marker is a
consistency check, not an absolute snapshot guarantee. A changed marker fails the export.

Defaults: `--limit 1000`, `--delay-ms 1000`, `--max-pages 10000` per resource,
and `--timeout-seconds 600`. Increase the time budget for large or slow exports
(up to 86400 seconds), for example `trakt-cli backup --output ./large.zip
--timeout-seconds 7200 --json`. The deadline cancels request spacing and in-flight
HTTP reads, then writes the incomplete manifest and closes the ZIP before exiting
nonzero. Ctrl-C and SIGTERM use the same cooperative cancellation path.
OpenClaw passes the same budget and reserves another 30 seconds for finalization,
then forcibly terminates a hung process. Storage failure or forced termination
can still prevent a usable ZIP; validate the manifest before using an archive.
An older CLI that lacks the deadline flag refuses the plugin request before
creating a backup. Update the CLI alongside the plugin.
Backup reads request HTTP cache revalidation; this does not guarantee the service
honors it. Missing pagination, an API error, changed page counts or page sizes,
unreconciled item counts, duplicate IDs, or the page cap
stops the export. No automatic retry is made after a rate limit. Failed exports
exit nonzero and retain available pages with `complete: false` and errors in the
manifest when storage permits. Do not treat a partial ZIP as a complete backup.

For a brand-new account, Trakt can return HTTP 204 for the statistics snapshot.
This is recorded as `user/stats.json: null` with `http_status: 204` in that file's
manifest entry, not fabricated zero totals or an unmarked empty object. One
snapshot observation is counted. Other missing/empty account documents still
fail, and native comparison requires the explicit no-content marker for null
statistics. Historical watchlist dates and repeated watches are not guaranteed
by merely accepting a sync/import request; verify the read-back records.

Ratings and collections are identified by the corresponding media's Trakt ID,
not its parent show's ID. Their pagination totals remain strict; history's
terminal-count reconciliation does not silently relax other categories.

Raw account settings (including browsing/sharing), the full/VIP profile, statistics
and the initial activity snapshot are stored as JSON objects under `user/`.
Other resources remain raw paginated arrays. Follow requests are the sole
explicitly unpaginated array endpoint; unexpected pagination there fails safely.
Missing headers on other array resources still fail rather than imply completeness.

This targets the categories in a website account export, but does **not** promise
byte-identical files, future website categories, or fields the API does not return.
Only collaborated-list metadata is included, not contents owned by other users.
There is no general full-account restore; reviewed ratings and favorites-membership
executors have separate, limited scopes. `complete` means the declared API scope passed all
checks, not a guarantee of website-field parity or a transactional snapshot.
For example, third-party API responses can omit the account email, date of birth,
and numeric user Trakt ID even when the website export contains them. These fields
are not fabricated or recovered from an older export. Likewise, playback entries
no longer returned by the live API are not resurrected from earlier snapshots.

#### Optional website-only account fields

```bash
trakt-cli backup import-supplement --website-export ./official.zip --output ./account-supplement.json
trakt-cli backup --output ./supplemented.zip --website-supplement ./account-supplement.json --json
```

Import saves only the account email, date of birth and numeric user ID, with
account slug/UUID and the official ZIP's SHA-256. The import source is unchanged;
existing supplement/output files are never overwritten. The supplement contains
private account data and should stay private. Import output does not print its values.

Opt-in exports bind the supplement to the live settings UUID and account slug.
The profile must match that slug and any UUID/numeric ID it returns. Only absent
keys are filled: an explicit null or value from the current API is retained.
The original API settings/profile remain under `raw-api/user/`; supplemented
versions are under `user/`, with checksums for both.

The manifest's `mode` is `api_only` by default or `website_supplemented` when
enabled. Its `supplement` section records the source checksum, import timestamp,
applied field paths and raw API paths, and marks values as historical and not
revalidated. The website snapshot time is explicitly unknown, not inferred from
the import time. Import a new supplement after account details change; the
exporter does not fetch or refresh these saved values automatically.

This closes known missing account-field paths, not a promise that a newer backup
equals an older website snapshot or that future website fields are covered.

#### Restore planning and website import JSON (preview only)

For precisely undoing a single dated watch, see
[history-event removal](docs/history-event-removal.md). This is separate from
backup restoration: it does not import archives or remove every play of a title.

For explicit execution of a reviewed missing-ratings batch, see the
[ratings-only restore executor](docs/ratings-restore.md). It has an offline
archive-bound review, fresh UUID/conflict checks, and value/date readback; it
does not execute the history/watchlist candidates described below.

For adding only missing movie/show favorites, see
[favorites membership restoration](docs/favorites-restore.md). This uses the
same archive/account review gates but intentionally excludes ranks, notes and
timestamps; it is not a full favorites-metadata restore.

```bash
# Offline: supply a freshly created current-account backup.
trakt-cli backup plan-restore --source ./desired.zip --current ./current.zip --json
# Or fetch a fresh API snapshot to a NEW ZIP, then plan.
trakt-cli backup plan-restore --source ./desired.zip --live-current ./new-current.zip --import-json ./review-import.json --json
```

The plan reports `history_policy` from the **current** snapshot's
`browsing.watch_only_once`. If enabled or unverified, repeat-watch candidates
are withheld as conflicts: an import can update an existing watch's date rather
than add a play. Other eligible additions remain available. Verify **Disable
Multiple Plays** in the official Trakt settings and take a fresh snapshot before
planning rewatches. The command never changes that preference, and a saved
`false` value does not prove live/import fidelity or replace post-import readback.

Both archives use the comparison reader's integrity checks; partial native
backups are refused. Matching account identities are required. Website-layout
ZIPs still have unknown completeness. The current archive is a snapshot, not a
lock: refresh it immediately before reviewing any eventual manual import.

Plans contain additions only: missing movie/episode watches, watchlist entries,
and ratings. Watches are matched by media ID plus normalized timestamp, rather
than watch-event ID alone; repeated watches at different times remain eligible
only when the current snapshot explicitly permits multiple plays.
Ambiguous identical-time repeats, unknown-date ambiguity, invalid dates/ratings,
and changed ratings are conflicts, not automatic changes. No timestamps are
fabricated. Explicit `watched_at: "unknown"` is preserved; a missing/null watch
timestamp is not silently treated as unknown. Missing coverage is not deletion.
Custom-list gaps are reported separately: the website importer has no target-list
field. Other categories are explicitly unsupported; notes, rank, supplemental
account fields and history-event IDs are not restored.

Optional `--import-json` creates a **new** local array containing conflict-free
candidate rows using `trakt_id` (string), `type`, and the appropriate `watched_at`,
`watchlisted_at`, or `rating`/`rated_at` fields from Trakt's JSON guidelines. It
does **not** upload or import this file. Each row contains one action; no unrelated
actions are combined. Media without a usable Trakt ID are withheld. Missing rating
timestamps are omitted, as allowed by the format. Actual website import acceptance
and duplicate-watch behavior have not been live-tested; review before use.
Plans and import files contain private IDs/dates/ratings. Input ZIPs are unchanged.

OpenClaw exposes `trakt_backup_plan_restore` with `source`, `current`, and optional
`import_json`. This plugin tool is offline and needs no Trakt authentication;
use `trakt_backup` first for fresh account state. No restore API calls or deletions
are implemented. No backup or report should be committed to the repository.

#### Read-only archive comparison

```bash
trakt-cli backup compare --before ./earlier.zip --after ./later.zip --json
```

This command only reads the two local ZIPs. It does not load Trakt credentials,
contact the API, modify archives, or restore anything. OpenClaw exposes
`trakt_backup_compare` with `before`, `after` and optional `sample_limit`.

Native backups must have a supported, complete manifest. Comparison verifies
ZIP reads/CRC, each listed SHA-256 and count, resource totals, contiguous page
names, unique record identities, and absence of unlisted files. Partial or
corrupt native backups are refused. The flat filename layout of official
website ZIPs is also recognized; CRC/JSON/identity checks cannot establish their
account-wide completeness or authenticity, so completeness is reported unknown.
Unrecognized files and detectable intermediate page gaps fail explicitly.

Known account identities must not conflict. When the two archives lack enough
identity information to match accounts, the report says `unverified`.
Resources covered on only one side are coverage differences, not inferred
additions or deletions. Shared resources report added/removed IDs and changed
records, separating media-metadata-only changes, record-data changes and account
snapshots. These are archive differences, not proof of account actions.

JSON object-key order and whitespace do not cause changes; array order remains
significant. IDs retain integer precision. Samples show only IDs and changed
field paths, never before/after values. `--sample-limit` defaults to 10 per change
type/resource (0 disables samples; maximum 100). Each changed sample includes at
most 20 field paths. Raw API snapshots are validated but excluded from logical
change totals. Historical supplement provenance and freshness-review warnings
remain visible, including when both archives reuse the same saved source.

Comparison refuses archives with over 10,000 ZIP members, an expanded member
over 16 MiB or a total expanded size over 512 MiB.
OpenClaw exposes `trakt_backup` with `output`, `limit`, `delay_ms`, `max_pages`,
`website_supplement` and `timeout_seconds`.
The development CLI and plugin must both include this feature. Large histories can
take several minutes; use the CLI directly if the plugin timeout is insufficient.

Collection restore planning (offline only): [contract and live evidence](docs/collection-restore-planner.md).

Missing-only collection restore executor: [contract and live acceptance](docs/collection-restore.md).

Discovery: trending/popular movies and shows, related titles and account recommendations are available through `discover`. See [commands and limits](docs/discovery.md).

Title details and season/episode browsing: [commands and date semantics](docs/title-browsing.md).

List renaming, description and privacy updates: [explicit-field previews and verified application](docs/list-metadata-update.md).

Verified selected-membership list copy/move: [preview, verification and limits](docs/list-transfers.md).

Discovery now supports explicit page-local genre/year/runtime/rating/vote criteria and current genre lookup. See [filter scope and missing-data policy](docs/discovery.md).

Bounded watch-tonight shortlists: [multi-page collection, factual fit and stop reasons](docs/watch-tonight.md).

Episode-aware continuations: see [next episodes for tonight](docs/episode-tonight.md) for bounded, read-only suggestions from started shows.

Explainable preference-seeded discovery: see [seeded related titles](docs/seeded-related.md).

[List comparison and reconciliation previews](docs/list-comparison.md) report typed differences without writes.
