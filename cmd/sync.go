package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jedib0t/go-pretty/v6/table"
	"github.com/omarshahine/trakt-plugin/api"
	"github.com/omarshahine/trakt-plugin/sources"
	"github.com/spf13/cobra"
)

// defaultMaxNewShowEpisodes guards against a single pointer importing a whole
// back catalog for an approved show the user has never logged. Override with
// --max-new-show-episodes.
const defaultMaxNewShowEpisodes = 25

var syncCmd = &cobra.Command{
	Use:   "sync",
	Short: "Import watched items from streaming services (opt-in)",
	Long: `Import what you watched on streaming services into your Trakt history.

Opt-in: does nothing until you create ` + "`~/.config/trakt-cli/sync.yaml`" + ` (or set
TRAKT_SYNC_CONFIG) with "enabled: true", at least one source, and a
cookie_command that prints your browser cookies for a domain.

Sources: upnext (Apple TV app Up Next via tv.apple.com), netflix, hbomax,
paramount. Items on the deny list, older than "since", or already in your
history are skipped. Confirmed watches of shows you already have plays for
sync automatically. Any other show, and every movie, is held for review until
you approve it with ` + "`trakt-cli sync approve <title>`" + `.

Up Next only gives a position per show, so earlier episodes are implied. They
are added automatically only as a short catch-up: an unbroken run in one
season, from the episode after the highest one in your history up to the
position. Episodes below that highest one, seasons you have not logged, runs
of more than 10 episodes, episodes that had not aired by then, and shows with
conflicting positions or different episode titles in Trakt are held. The last
episode of a finished season follows the same rule.

Approving a show adds everything its position implies. If the service splits
one Trakt season in two, that includes the half you have not watched: log the
episodes you did watch by hand on trakt.tv instead.

With --json, each pending_review entry has hold_keys. Keep the keys between
runs: a key you have not seen before is a new hold. Use --dry-run to preview.

Only one live sync can run at a time for the same home directory. A second run
reports "another sync is already running" and exits with status 1 before
fetching sources. Dry runs do not acquire the lock.`,
	RunE:         runSync,
	SilenceUsage: true,
}

func init() {
	rootCmd.AddCommand(syncCmd)
	syncCmd.PersistentFlags().String("config", "", "Path to sync config (default ~/.config/trakt-cli/sync.yaml)")
	syncCmd.Flags().Bool("dry-run", false, "Show what would be added without writing to Trakt")
	syncCmd.Flags().StringSlice("source", nil, "Only run these sources (default: all enabled in config)")
	syncCmd.Flags().Int("max-new-show-episodes", defaultMaxNewShowEpisodes, "Skip an approved never-logged show if more than this many episodes would be added")
}

type syncSourceReport struct {
	Items int    `json:"items"`
	Error string `json:"error,omitempty"`
}

type syncPlanned struct {
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	TraktID   int    `json:"trakt_id"`
	Season    int    `json:"season,omitempty"`
	Episode   int    `json:"episode,omitempty"`
	WatchedAt string `json:"watched_at"`
	Source    string `json:"source"`
	Inferred  bool   `json:"inferred,omitempty"`
	// NeedsReview: evidence too weak to write without approval.
	NeedsReview bool `json:"needs_review,omitempty"`

	at        time.Time // the source's time; WatchedAt may be spaced from it
	runEnd    int       // see sources.Watch.RunEnd
	seasonEnd bool      // implied by a finished season
}

type syncPending struct {
	Kind     string   `json:"kind"`
	Title    string   `json:"title"`
	Items    int      `json:"items"`
	LastSeen string   `json:"last_seen"`
	Sources  []string `json:"sources"`
	Episodes []string `json:"episodes,omitempty"`
	// HoldKeys identify this hold across runs: "show:<trakt id>:s<season>"
	// per held season, or "movie:<trakt id>". A key absent from the caller's
	// previous run is a new hold; more episodes in a held season keep the key.
	HoldKeys []string `json:"hold_keys"`
}

type syncReport struct {
	Enabled        bool                        `json:"enabled"`
	Reason         string                      `json:"reason,omitempty"`
	ConfigPath     string                      `json:"config_path"`
	DryRun         bool                        `json:"dry_run"`
	Sources        map[string]syncSourceReport `json:"sources,omitempty"`
	Planned        []syncPlanned               `json:"planned"`
	SkippedDenied  int                         `json:"skipped_denied"`
	SkippedOld     int                         `json:"skipped_old"`
	AlreadyWatched int                         `json:"already_watched"`
	Unresolved     []string                    `json:"unresolved,omitempty"`
	Capped         []string                    `json:"capped,omitempty"`
	// PendingReview holds items with too little evidence to write: titles not
	// in Trakt history, and implied episodes outside the catch-up rule. They
	// are not written until `trakt-cli sync approve <title>`.
	PendingReview []syncPending `json:"pending_review"`
	Added         *struct {
		Movies   int `json:"movies"`
		Episodes int `json:"episodes"`
	} `json:"added,omitempty"`
	NotFound int `json:"not_found,omitempty"`
}

func runSync(cmd *cobra.Command, _ []string) error {
	return runSyncWith(cmd, syncFromSources)
}

// runSyncWith validates the configuration and locks live syncs before work starts.
func runSyncWith(cmd *cobra.Command, run func(*syncReport, *sources.Config, []string, time.Duration, int) error) error {
	path, _ := cmd.Flags().GetString("config")
	explicit := path != ""
	if path == "" {
		path = sources.ConfigPath()
	}
	dryRun, _ := cmd.Flags().GetBool("dry-run")
	only, _ := cmd.Flags().GetStringSlice("source")
	maxNew, _ := cmd.Flags().GetInt("max-new-show-episodes")

	rep := &syncReport{ConfigPath: path, DryRun: dryRun, Planned: []syncPlanned{}, PendingReview: []syncPending{}}
	cfg, err := sources.LoadConfig(path)
	if err != nil {
		return err
	}
	if explicit && cfg == nil {
		return fmt.Errorf("no sync config at %s", path)
	}
	if ok, why := cfg.Active(); !ok {
		rep.Reason = why
		return emitSync(rep, "Sync is off: "+why+".\nSee `trakt-cli sync --help` to opt in.")
	}
	rep.Enabled = true
	since, err := cfg.SinceDuration()
	if err != nil {
		return err
	}

	if !dryRun {
		lock, err := acquireSyncLock()
		if err != nil {
			return err
		}
		defer lock.Close() // The OS also releases the lock if this process dies.
	}
	if err := run(rep, cfg, only, since, maxNew); err != nil {
		return err
	}

	if err := emitSync(rep, ""); err != nil {
		return err
	}
	for _, r := range rep.Sources {
		if r.Error != "" {
			return fmt.Errorf("one or more sources failed")
		}
	}
	return nil
}

func syncFromSources(rep *syncReport, cfg *sources.Config, only []string, since time.Duration, maxNew int) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	now := time.Now()
	cookies := sources.CommandCookieLoader(cfg.CookieCommand)
	want := map[string]bool{}
	for _, s := range cfg.EnabledSources() {
		if len(only) == 0 || contains(only, s) {
			want[s] = true
		}
	}

	// Collect. Up Next runs first so HBO Max can check the shows it saw.
	rep.Sources = map[string]syncSourceReport{}
	var watches []sources.Watch
	fetch := func(s sources.Source) {
		got, err := s.Fetch(ctx)
		r := syncSourceReport{Items: len(got)}
		if err != nil {
			r.Error = err.Error()
		}
		rep.Sources[s.Name()] = r
		watches = append(watches, got...)
	}
	upnext := &sources.UpNext{Cookies: cookies}
	if want["upnext"] {
		fetch(upnext)
	}
	if want["netflix"] {
		fetch(&sources.Netflix{Cookies: cookies, Profile: cfg.Sources.Netflix.Profile})
	}
	if want["hbomax"] {
		fetch(&sources.HBOMax{Cookies: cookies, Profile: cfg.Sources.HBOMax.Profile, Candidates: upnext.Unlabeled})
	}
	if want["paramount"] {
		fetch(&sources.Paramount{Cookies: cookies, MinProgress: cfg.Sources.Paramount.MinProgress, Profile: cfg.Sources.Paramount.Profile})
	}

	client := api.NewAPIClient()
	return syncHistory(rep, &client, cfg, watches, upnext.Pointers, syncPlanOpts{
		now: now, since: since, maxNew: maxNew, holdInferred: rep.Sources["upnext"].Error != "",
	})
}

// syncHistory plans and, for a live run, writes Trakt history.
func syncHistory(rep *syncReport, client *api.APIClient, cfg *sources.Config, watches []sources.Watch, pointers []sources.Pointer, opts syncPlanOpts) error {
	if err := planSync(rep, client, cfg, watches, pointers, opts); err != nil {
		return err
	}

	if !rep.DryRun && len(rep.Planned) > 0 {
		resp, err := client.SyncHistory(buildSyncReq(rep.Planned))
		if err != nil {
			return err
		}
		rep.Added = &struct {
			Movies   int `json:"movies"`
			Episodes int `json:"episodes"`
		}{resp.Added.Movies, resp.Added.Episodes}
		rep.NotFound = len(resp.NotFound.Movies) + len(resp.NotFound.Shows) + len(resp.NotFound.Seasons) + len(resp.NotFound.Episodes)
	}

	return nil
}

// syncPlanOpts are the run settings planSync needs.
type syncPlanOpts struct {
	now    time.Time
	since  time.Duration
	maxNew int
	// holdInferred is set when the Up Next list is incomplete, so a
	// conflicting position could be missing.
	holdInferred bool
}

// planSync decides what to write. It fills rep.Planned, rep.PendingReview and
// the skip counters, and only reads from Trakt.
func planSync(rep *syncReport, client *api.APIClient, cfg *sources.Config, watches []sources.Watch, pointers []sources.Pointer, opts syncPlanOpts) error {
	now, since, maxNew := opts.now, opts.since, opts.maxNew

	// Filter: deny list and age window. Unknown times become "now".
	var kept []sources.Watch
	for _, w := range watches {
		if cfg.Denied(w.Title()) {
			rep.SkippedDenied++
			continue
		}
		if w.WatchedAt.IsZero() {
			w.WatchedAt = now
		}
		if since > 0 && now.Sub(w.WatchedAt) > since {
			rep.SkippedOld++
			continue
		}
		kept = append(kept, w)
	}

	res := newResolver(client, cfg)
	defer res.save()

	type epKey struct{ show, season, episode int }
	episodes := map[epKey]syncPlanned{}
	movies := map[int]syncPlanned{}
	showTitles := map[int]string{}
	unresolved := map[string]bool{}

	// Resolve every current position to a show first: two titles can be the
	// same Trakt show, and a position that implies no watch still conflicts.
	positions := map[int]map[seasonEp][]string{} // values: the service's episode titles
	for _, p := range pointers {
		if p.When.IsZero() {
			p.When = now
		}
		if cfg.Denied(p.ShowTitle) || (since > 0 && now.Sub(p.When) > since) {
			continue
		}
		if id, _, ok := res.show(p.ShowTitle, 0); ok {
			if positions[id] == nil {
				positions[id] = map[seasonEp][]string{}
			}
			if sources.Normalize(p.EpisodeTitle) == sources.Normalize(p.ShowTitle) {
				p.EpisodeTitle = "" // says nothing about the episode
			}
			at := seasonEp{p.Season, p.Episode}
			positions[id][at] = append(positions[id][at], p.EpisodeTitle)
		}
	}

	for _, w := range kept {
		switch w.Kind {
		case sources.KindMovie:
			id, title, ok := res.movie(w.MovieTitle, w.Year)
			if !ok {
				unresolved["movie: "+w.MovieTitle] = true
				continue
			}
			p := syncPlanned{Kind: "movie", Title: title, TraktID: id, WatchedAt: w.WatchedAt.UTC().Format(time.RFC3339), Source: w.Source}
			if prev, dup := movies[id]; !dup || p.WatchedAt < prev.WatchedAt {
				movies[id] = p
			}
		case sources.KindEpisode:
			id, title, ok := res.show(w.ShowTitle, w.Year)
			if !ok {
				unresolved["show: "+w.ShowTitle] = true
				continue
			}
			var found []sources.Watch
			switch {
			case w.SeasonEnd:
				eps, ok := finishedSeason(res.seasons(id), w.Season, now)
				if !ok {
					unresolved[fmt.Sprintf("season: %s S%d finished, but its last episode is unknown", w.ShowTitle, w.Season)] = true
					continue
				}
				w.RunEnd, w.Inferred, w.NeedsReview = eps[len(eps)-1], true, true
				for _, w.Episode = range eps {
					found = append(found, w)
				}
			case w.Episode == 0:
				w.Episode = res.episodeByTitle(id, w.Season, w.EpisodeTitle)
				if w.Episode == 0 {
					unresolved[fmt.Sprintf("episode: %s S%d %q", w.ShowTitle, w.Season, w.EpisodeTitle)] = true
					continue
				}
				found = append(found, w)
			default:
				found = append(found, w)
			}
			showTitles[id] = title
			for _, w := range found {
				k := epKey{id, w.Season, w.Episode}
				p := syncPlanned{Kind: "episode", Title: title, TraktID: id, Season: w.Season, Episode: w.Episode,
					WatchedAt: w.WatchedAt.UTC().Format(time.RFC3339), Source: w.Source, Inferred: w.Inferred, NeedsReview: w.NeedsReview,
					at: w.WatchedAt, runEnd: w.RunEnd, seasonEnd: w.SeasonEnd}
				// Prefer stronger evidence (confirmed over needs-review, direct over
				// inferred), then the earliest time.
				if prev, dup := episodes[k]; !dup || evidenceRank(p) > evidenceRank(prev) || (evidenceRank(p) == evidenceRank(prev) && p.WatchedAt < prev.WatchedAt) {
					episodes[k] = p
				}
			}
		}
	}

	// Dedupe against Trakt history. Shows never logged need approval.
	byShow := map[int][]syncPlanned{}
	for _, p := range episodes {
		byShow[p.TraktID] = append(byShow[p.TraktID], p)
	}
	for id, eps := range byShow {
		watched, err := client.WatchedEpisodeSet(id)
		if err != nil {
			unresolved[fmt.Sprintf("history lookup failed for %s", showTitles[id])] = true
			continue
		}
		var fresh []syncPlanned
		for _, p := range eps {
			if watched[fmt.Sprintf("%d:%d", p.Season, p.Episode)] {
				rep.AlreadyWatched++
				continue
			}
			fresh = append(fresh, p)
		}
		if len(watched) == 0 && !cfg.Allowed(showTitles[id]) {
			if len(fresh) > 0 {
				rep.PendingReview = append(rep.PendingReview, pendingFrom("show", showTitles[id], fresh))
			}
			continue
		}
		seasons := func() []api.SeasonEpisodes { return res.seasons(id) }
		// Known show: inferredWrites decides which implied episodes need no
		// approval.
		if !cfg.Allowed(showTitles[id]) {
			var auto, weak []syncPlanned
			// A failed title lookup can hide a conflicting position too.
			var write map[seasonEp]bool
			if !opts.holdInferred && len(res.failedLookups) == 0 {
				write = inferredWrites(fresh, watched, positions[id], seasons)
			}
			for _, p := range fresh {
				if write[seasonEp{p.Season, p.Episode}] {
					p.NeedsReview = false
				}
				if p.NeedsReview {
					weak = append(weak, p)
				} else {
					auto = append(auto, p)
				}
			}
			if len(weak) > 0 {
				rep.PendingReview = append(rep.PendingReview, pendingFrom("show", showTitles[id], weak))
			}
			fresh = auto
		}
		if len(watched) == 0 && maxNew > 0 && len(fresh) > maxNew {
			rep.Capped = append(rep.Capped, fmt.Sprintf("%s (%d episodes; raise --max-new-show-episodes to import)", showTitles[id], len(fresh)))
			continue
		}
		spaceRuns(fresh, since, now, seasons)
		rep.Planned = append(rep.Planned, fresh...)
	}
	if len(movies) > 0 {
		seen, err := watchedMovieIDs(client)
		if err != nil {
			return fmt.Errorf("read movie history: %w", err)
		}
		for id, p := range movies {
			if seen[id] {
				rep.AlreadyWatched++
				continue
			}
			if !cfg.Allowed(p.Title) {
				rep.PendingReview = append(rep.PendingReview, pendingFrom("movie", p.Title, []syncPlanned{p}))
				continue
			}
			rep.Planned = append(rep.Planned, p)
		}
	}
	for title := range res.failedLookups {
		unresolved[title] = true
	}
	for u := range unresolved {
		rep.Unresolved = append(rep.Unresolved, u)
	}
	sort.Strings(rep.Unresolved)
	sort.Slice(rep.Planned, func(i, j int) bool {
		a, b := rep.Planned[i], rep.Planned[j]
		if a.Title != b.Title {
			return a.Title < b.Title
		}
		if a.Season != b.Season {
			return a.Season < b.Season
		}
		return a.Episode < b.Episode
	})
	sort.Strings(rep.Capped)
	sort.Slice(rep.PendingReview, func(i, j int) bool { return rep.PendingReview[i].LastSeen > rep.PendingReview[j].LastSeen })
	return nil
}

func evidenceRank(p syncPlanned) int {
	switch {
	case p.NeedsReview:
		return 0
	case p.Inferred:
		return 1
	}
	return 2
}

func pendingFrom(kind, title string, items []syncPlanned) syncPending {
	p := syncPending{Kind: kind, Title: title, Items: len(items)}
	srcs := map[string]bool{}
	keys := map[string]bool{}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Season != items[j].Season {
			return items[i].Season < items[j].Season
		}
		return items[i].Episode < items[j].Episode
	})
	for _, it := range items {
		srcs[it.Source] = true
		key := fmt.Sprintf("%s:%d", kind, it.TraktID)
		if kind == "show" {
			key += fmt.Sprintf(":s%d", it.Season)
		}
		if !keys[key] {
			keys[key] = true
			p.HoldKeys = append(p.HoldKeys, key)
		}
		if it.WatchedAt > p.LastSeen {
			p.LastSeen = it.WatchedAt
		}
		if kind == "show" && len(p.Episodes) < 12 {
			p.Episodes = append(p.Episodes, fmt.Sprintf("S%02dE%02d", it.Season, it.Episode))
		}
	}
	if len(p.LastSeen) >= 10 {
		p.LastSeen = p.LastSeen[:10]
	}
	for s := range srcs {
		p.Sources = append(p.Sources, s)
	}
	sort.Strings(p.Sources)
	return p
}

func buildSyncReq(planned []syncPlanned) *api.SyncHistoryReq {
	req := &api.SyncHistoryReq{}
	shows := map[int]map[int][]api.SyncEpisode{}
	var order []int
	for _, p := range planned {
		if p.Kind == "movie" {
			item := api.SyncItem{WatchedAt: p.WatchedAt}
			item.Ids.Trakt = p.TraktID
			req.Movies = append(req.Movies, item)
			continue
		}
		if shows[p.TraktID] == nil {
			shows[p.TraktID] = map[int][]api.SyncEpisode{}
			order = append(order, p.TraktID)
		}
		shows[p.TraktID][p.Season] = append(shows[p.TraktID][p.Season], api.SyncEpisode{Number: p.Episode, WatchedAt: p.WatchedAt})
	}
	for _, id := range order {
		item := api.SyncItem{}
		item.Ids.Trakt = id
		var seasons []int
		for s := range shows[id] {
			seasons = append(seasons, s)
		}
		sort.Ints(seasons)
		for _, s := range seasons {
			item.Seasons = append(item.Seasons, api.SyncSeason{Number: s, Episodes: shows[id][s]})
		}
		req.Shows = append(req.Shows, item)
	}
	return req
}

func watchedMovieIDs(c *api.APIClient) (map[int]bool, error) {
	slug, err := c.GetUserSlug()
	if err != nil {
		return nil, err
	}
	seen := map[int]bool{}
	// Read to the last (short) page. A partial set would let a duplicate
	// play through, so hitting the safety ceiling is an error, not success.
	const maxPages = 5000
	for page := 1; page <= maxPages; page++ {
		h, _, err := c.GetUserHistory(slug, "movies", api.PaginationsParams{Page: page, Limit: 100})
		if err != nil {
			return nil, err
		}
		for _, it := range h {
			seen[it.Movie.Ids.Trakt] = true
		}
		if len(h) < 100 {
			return seen, nil
		}
	}
	return nil, fmt.Errorf("movie history exceeds %d pages; refusing to dedupe against a partial set", maxPages)
}

func emitSync(rep *syncReport, message string) error {
	if jsonOutput {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	if message != "" {
		fmt.Println(message)
		return nil
	}
	names := make([]string, 0, len(rep.Sources))
	for n := range rep.Sources {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		r := rep.Sources[n]
		if r.Error != "" {
			fmt.Printf("  %-10s error: %s\n", n, r.Error)
		} else {
			fmt.Printf("  %-10s %d items\n", n, r.Items)
		}
	}
	fmt.Printf("Skipped: %d denied, %d older than window, %d already in history\n", rep.SkippedDenied, rep.SkippedOld, rep.AlreadyWatched)
	for _, u := range rep.Unresolved {
		fmt.Println("  unresolved:", u)
	}
	for _, c := range rep.Capped {
		fmt.Println("  capped:", c)
	}
	if len(rep.PendingReview) > 0 {
		fmt.Println("Needs your review (not enough evidence; nothing written):")
		for _, p := range rep.PendingReview {
			detail := ""
			if len(p.Episodes) > 0 {
				detail = " " + strings.Join(p.Episodes, " ")
			}
			fmt.Printf("  %-6s %s (%d, last %s, via %s)%s\n", p.Kind, p.Title, p.Items, p.LastSeen, strings.Join(p.Sources, ","), detail)
		}
		fmt.Println(`Approve with: trakt-cli sync approve "<title>"   Reject with: trakt-cli sync deny "<title>"`)
	}
	if len(rep.Planned) == 0 {
		fmt.Println("Nothing new to add.")
		return nil
	}
	t := table.NewWriter()
	t.SetOutputMirror(os.Stdout)
	t.AppendHeader(table.Row{"Title", "Item", "Watched", "Source"})
	for _, p := range rep.Planned {
		item := "movie"
		if p.Kind == "episode" {
			item = fmt.Sprintf("S%02dE%02d", p.Season, p.Episode)
			if p.Inferred {
				item += " *"
			}
		}
		t.AppendRow(table.Row{p.Title, item, p.WatchedAt[:10], p.Source})
	}
	t.SetStyle(table.StyleRounded)
	t.Render()
	switch {
	case rep.DryRun:
		fmt.Printf("Dry run: %d items would be added (* = inferred from Up Next).\n", len(rep.Planned))
	case rep.Added != nil:
		fmt.Printf("Added %d episodes and %d movies.\n", rep.Added.Episodes, rep.Added.Movies)
		if rep.NotFound > 0 {
			fmt.Printf("Trakt did not recognize %d items.\n", rep.NotFound)
		}
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if strings.EqualFold(strings.TrimSpace(v), s) {
			return true
		}
	}
	return false
}

// resolver maps service titles to Trakt ids, caching hits on disk.
type resolver struct {
	client *api.APIClient
	cfg    *sources.Config
	path   string
	cache  map[string]resolved
	dirty  bool
	// tried holds the titles already searched, so each gets one answer per run.
	tried         map[string]bool
	failedLookups map[string]bool
	eps           map[int][]api.SeasonEpisodes
	// owned holds Trakt ids the user already has plays for, per kind,
	// loaded lazily to break same-title ties.
	owned map[string]ownedTitles
}

type ownedTitles struct {
	ids map[int]bool
	err error
}

type resolved struct {
	ID    int    `json:"id"`
	Title string `json:"title"`
}

func newResolver(c *api.APIClient, cfg *sources.Config) *resolver {
	r := &resolver{client: c, cfg: cfg, cache: map[string]resolved{}, tried: map[string]bool{}, failedLookups: map[string]bool{}, eps: map[int][]api.SeasonEpisodes{}}
	if dir, err := os.UserCacheDir(); err == nil {
		r.path = filepath.Join(dir, "trakt-cli", "sync-map-v2.json") // v2: ambiguity-aware; v1 entries may be first-match guesses
		if b, err := os.ReadFile(r.path); err == nil {
			_ = json.Unmarshal(b, &r.cache)
		}
	}
	return r
}

func (r *resolver) save() {
	if !r.dirty || r.path == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(r.path), 0o755)
	if b, err := json.MarshalIndent(r.cache, "", "  "); err == nil {
		_ = os.WriteFile(r.path, b, 0o644)
	}
}

func (r *resolver) show(title string, year int) (int, string, bool) {
	return r.lookup("show", title, year)
}

func (r *resolver) movie(title string, year int) (int, string, bool) {
	return r.lookup("movie", title, year)
}

// lookup requires an exact normalized title match (and year when known);
// anything fuzzier is left unresolved rather than risk a wrong show.
func (r *resolver) lookup(kind, title string, year int) (int, string, bool) {
	if id, ok := r.cfg.Override(title); ok {
		return id, title, true
	}
	key := fmt.Sprintf("%s:%s:%d", kind, sources.Normalize(title), year)
	if hit, ok := r.cache[key]; ok {
		return hit.ID, hit.Title, hit.ID != 0
	}
	if r.tried[key] {
		return 0, "", false
	}
	r.tried[key] = true
	results, err := r.client.Search(title, kind)
	if err != nil {
		r.failedLookups[kind+": "+title] = true
		return 0, "", false
	}
	want := sources.Normalize(title)
	if want == "" {
		return 0, "", false
	}
	// Collect every exact match. Remakes and reboots share titles, and most
	// sources report no year. With several distinct ids, prefer the single
	// one the user already has plays for; otherwise leave it unresolved (pin
	// it with overrides) rather than guess.
	var cands []resolved
	seenID := map[int]bool{}
	for _, s := range results {
		var t string
		var y, id int
		switch {
		case kind == "show" && s.Show != nil:
			t, y, id = s.Show.Title, s.Show.Year, s.Show.Ids.Trakt
		case kind == "movie" && s.Movie != nil:
			t, y, id = s.Movie.Title, s.Movie.Year, s.Movie.Ids.Trakt
		default:
			continue
		}
		if sources.Normalize(t) != want || (year != 0 && y != year) || seenID[id] {
			continue
		}
		seenID[id] = true
		cands = append(cands, resolved{ID: id, Title: t})
	}
	var match *resolved
	switch {
	case len(cands) == 1:
		match = &cands[0]
	case len(cands) > 1:
		owned := r.ownedIDs(kind)
		if owned.err != nil {
			r.failedLookups[kind+": "+title] = true
		}
		var mine []resolved
		for _, c := range cands {
			if owned.ids[c.ID] {
				mine = append(mine, c)
			}
		}
		if len(mine) == 1 {
			match = &mine[0]
		}
	}
	if match == nil {
		return 0, "", false
	}
	r.cache[key] = *match
	r.dirty = true
	return match.ID, match.Title, true
}

// ownedIDs returns the Trakt IDs the user already has plays for and any lookup
// error. The caller reports failed title lookups and holds inferred writes.
func (r *resolver) ownedIDs(kind string) ownedTitles {
	if r.owned == nil {
		r.owned = map[string]ownedTitles{}
	}
	if ids, ok := r.owned[kind]; ok {
		return ids
	}
	ids := map[int]bool{}
	var err error
	switch kind {
	case "show":
		var slug string
		var watched []api.WatchedShow
		if slug, err = r.client.GetUserSlug(); err == nil {
			watched, err = r.client.GetUserWatched(slug, "shows")
		}
		for _, w := range watched {
			if w.Show != nil {
				ids[w.Show.Ids.Trakt] = true
			}
		}
	case "movie":
		ids, err = watchedMovieIDs(r.client)
	}
	owned := ownedTitles{ids: ids, err: err}
	r.owned[kind] = owned
	return owned
}

// seasons returns a show's season listing, or nil if it cannot be read.
func (r *resolver) seasons(showID int) []api.SeasonEpisodes {
	seasons, ok := r.eps[showID]
	if !ok {
		// A failure is cached too: one retry per run is not worth the calls.
		seasons, _ = r.client.GetSeasonEpisodes(showID)
		r.eps[showID] = seasons
	}
	return seasons
}

func (r *resolver) episodeByTitle(showID, season int, title string) int {
	if title == "" {
		return 0
	}
	want := sources.Normalize(title)
	for _, s := range r.seasons(showID) {
		if s.Number != season {
			continue
		}
		for _, e := range s.Episodes {
			if sources.Normalize(e.Title) == want {
				return e.Number
			}
		}
	}
	return 0
}
