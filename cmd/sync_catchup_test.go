package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/omarshahine/trakt-plugin/api"
	"github.com/omarshahine/trakt-plugin/sources"
)

const testShow = "Lantern Harbor"

var (
	testNow   = time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC)
	testWhen  = time.Date(2026, 5, 18, 21, 30, 0, 0, time.UTC)
	testAired = "2026-01-01T00:00:00Z"
)

// fakeTrakt serves the reads planSync makes and fails the test on any write.
type fakeTrakt struct {
	history []seasonEp
	// seasons maps a season to its episode count; unaired counts trailing
	// episodes of a season without a past air date.
	seasons   map[int]int
	unaired   map[int]int
	seasonErr bool
	movies    []string
}

func (f *fakeTrakt) client(t *testing.T) *api.APIClient {
	t.Helper()
	// Keep the resolver cache out of the developer's real cache directory.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", home)
	t.Setenv("LocalAppData", home)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("planning must not write: %s %s", r.Method, r.URL.Path)
		}
		var out interface{}
		switch {
		case r.URL.Path == "/search/show":
			out = []map[string]interface{}{{"type": "show", "show": map[string]interface{}{"title": testShow, "ids": map[string]int{"trakt": 7}}}}
		case r.URL.Path == "/search/movie":
			var res []map[string]interface{}
			for i, m := range f.movies {
				res = append(res, map[string]interface{}{"type": "movie", "movie": map[string]interface{}{"title": m, "ids": map[string]int{"trakt": 90 + i}}})
			}
			out = res
		case r.URL.Path == "/users/tester/history/shows/7":
			res := []map[string]interface{}{}
			for _, h := range f.history {
				res = append(res, map[string]interface{}{"episode": map[string]int{"season": h.season, "number": h.episode}})
			}
			out = res
		case r.URL.Path == "/users/tester/history/movies":
			out = []string{}
		case r.URL.Path == "/shows/7/seasons":
			if f.seasonErr {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			res := []map[string]interface{}{}
			for n, count := range f.seasons {
				var eps []map[string]interface{}
				for e := 1; e <= count; e++ {
					ep := map[string]interface{}{"number": e, "first_aired": testAired}
					if e > count-f.unaired[n] {
						ep["first_aired"] = nil
					}
					eps = append(eps, ep)
				}
				res = append(res, map[string]interface{}{"number": n, "episodes": eps})
			}
			out = res
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	c := api.NewAPIClientWithCredentials(api.Credentials{ClientID: "synthetic", AccessToken: "synthetic", UserSlug: "tester"})
	c.Endpoint = srv.URL
	return &c
}

type ptr struct {
	context         string
	season, episode int
	when            time.Time // zero: testWhen
}

// plan runs Up Next pointers through the real parser and planner.
func plan(t *testing.T, f *fakeTrakt, cfg *sources.Config, extra []sources.Watch, ptrs ...ptr) *syncReport {
	t.Helper()
	var items []map[string]interface{}
	for _, p := range ptrs {
		when := p.when
		if when.IsZero() {
			when = testWhen
		}
		items = append(items, map[string]interface{}{"type": "Episode", "showTitle": testShow, "seasonNumber": p.season,
			"episodeNumber": p.episode, "context": p.context, "timestamp": when.UnixMilli()})
	}
	body, err := json.Marshal(map[string]interface{}{"data": map[string]interface{}{"shelf": map[string]interface{}{"items": items}}})
	if err != nil {
		t.Fatal(err)
	}
	parsed, _, _, err := sources.ParseUpNext(body)
	if err != nil {
		t.Fatal(err)
	}
	if cfg == nil {
		cfg = &sources.Config{}
	}
	rep := &syncReport{}
	watches := append(sources.InferUpNext(parsed), extra...)
	err = planSync(rep, f.client(t), cfg, watches, sources.UpNextPointers(parsed),
		syncPlanOpts{now: testNow, since: 30 * 24 * time.Hour, maxNew: defaultMaxNewShowEpisodes})
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func plannedEpisodes(rep *syncReport) string {
	var out []string
	for _, p := range rep.Planned {
		out = append(out, fmt.Sprintf("S%dE%d", p.Season, p.Episode))
	}
	return strings.Join(out, " ")
}

func heldEpisodes(rep *syncReport) string {
	var out []string
	for _, p := range rep.PendingReview {
		out = append(out, p.Episodes...)
	}
	return strings.Join(out, " ")
}

// eps lists season s episodes from..to.
func eps(s, from, to int) []seasonEp {
	var out []seasonEp
	for e := from; e <= to; e++ {
		out = append(out, seasonEp{s, e})
	}
	return out
}

func TestSyncCatchUp(t *testing.T) {
	two := map[int]int{0: 5, 1: 12, 2: 12}
	old := testNow.Add(-40 * 24 * time.Hour)
	for _, tt := range []struct {
		name          string
		trakt         fakeTrakt
		cfg           *sources.Config
		extra         []sources.Watch
		ptrs          []ptr
		planned, held string
	}{
		{name: "continue adds the run but not its own episode",
			trakt: fakeTrakt{history: eps(1, 1, 2), seasons: two},
			ptrs:  []ptr{{context: "Continue", season: 1, episode: 6}}, planned: "S1E3 S1E4 S1E5"},
		{name: "next episode adds the run and the confirmed episode",
			trakt: fakeTrakt{history: eps(1, 1, 2), seasons: two},
			ptrs:  []ptr{{context: "NextEpisode", season: 1, episode: 6}}, planned: "S1E3 S1E4 S1E5"},
		{name: "nothing between history and the pointer",
			trakt: fakeTrakt{history: eps(1, 1, 5), seasons: two},
			ptrs:  []ptr{{context: "Continue", season: 1, episode: 6}}},
		{name: "gaps below the highest logged episode stay held",
			trakt: fakeTrakt{history: []seasonEp{{1, 1}, {1, 4}}, seasons: two},
			ptrs:  []ptr{{context: "Continue", season: 1, episode: 7}}, planned: "S1E5 S1E6", held: "S01E02 S01E03"},
		{name: "show without history is held",
			trakt: fakeTrakt{seasons: two},
			ptrs:  []ptr{{context: "NextEpisode", season: 1, episode: 3}}, held: "S01E01 S01E02"},
		{name: "season without a logged episode is held",
			trakt: fakeTrakt{history: eps(1, 1, 12), seasons: two},
			ptrs:  []ptr{{context: "Continue", season: 2, episode: 4}}, held: "S02E01 S02E02 S02E03"},
		{name: "season without a logged episode still gets its confirmed watch",
			trakt: fakeTrakt{history: eps(1, 1, 12), seasons: two},
			ptrs:  []ptr{{context: "NextEpisode", season: 2, episode: 4}}, planned: "S2E3", held: "S02E01 S02E02"},
		{name: "logged specials do not start a season",
			trakt: fakeTrakt{history: eps(0, 1, 2), seasons: two},
			ptrs:  []ptr{{context: "Continue", season: 1, episode: 3}}, held: "S01E01 S01E02"},
		{name: "a pointer at a special implies nothing",
			trakt: fakeTrakt{history: eps(0, 1, 1), seasons: two},
			ptrs:  []ptr{{context: "Continue", season: 0, episode: 4}}},
		{name: "rewatch within logged episodes adds nothing",
			trakt: fakeTrakt{history: eps(1, 1, 8), seasons: two},
			ptrs:  []ptr{{context: "NextEpisode", season: 1, episode: 4}}},
		{name: "pointer back in an earlier season is held",
			trakt: fakeTrakt{history: append(eps(1, 1, 2), eps(2, 1, 3)...), seasons: two},
			ptrs:  []ptr{{context: "Continue", season: 1, episode: 6}}, held: "S01E03 S01E04 S01E05"},
		{name: "numbering past the Trakt season is held",
			trakt: fakeTrakt{history: eps(1, 1, 4), seasons: map[int]int{1: 6}},
			ptrs:  []ptr{{context: "Continue", season: 1, episode: 9}}, held: "S01E05 S01E06 S01E07 S01E08"},
		{name: "pointer just past the Trakt season is held",
			trakt: fakeTrakt{history: eps(1, 1, 4), seasons: map[int]int{1: 6}},
			ptrs:  []ptr{{context: "Continue", season: 1, episode: 7}}, held: "S01E05 S01E06"},
		{name: "unaired episodes in the run are held",
			trakt: fakeTrakt{history: eps(1, 1, 2), seasons: map[int]int{1: 6}, unaired: map[int]int{1: 3}},
			ptrs:  []ptr{{context: "Continue", season: 1, episode: 5}}, held: "S01E03 S01E04"},
		{name: "pointer at an upcoming episode still catches up",
			trakt: fakeTrakt{history: eps(1, 1, 2), seasons: map[int]int{1: 6}, unaired: map[int]int{1: 1}},
			ptrs:  []ptr{{context: "NextEpisode", season: 1, episode: 6}}, planned: "S1E3 S1E4 S1E5"},
		{name: "unreadable season data holds the run, keeps the confirmed watch",
			trakt: fakeTrakt{history: eps(1, 1, 2), seasonErr: true},
			ptrs:  []ptr{{context: "NextEpisode", season: 1, episode: 5}}, planned: "S1E4", held: "S01E03"},
		{name: "pointers at different positions are held",
			trakt: fakeTrakt{history: eps(1, 1, 2), seasons: two},
			ptrs:  []ptr{{context: "Continue", season: 1, episode: 4}, {context: "Continue", season: 1, episode: 6}}, held: "S01E03 S01E04 S01E05"},
		{name: "a second pointer that implies no watch still conflicts",
			trakt: fakeTrakt{history: eps(1, 1, 2), seasons: two},
			ptrs:  []ptr{{context: "Continue", season: 1, episode: 5}, {context: "Continue", season: 2, episode: 1}}, held: "S01E03 S01E04"},
		{name: "two apps at the same position agree",
			trakt: fakeTrakt{history: eps(1, 1, 2), seasons: two},
			ptrs:  []ptr{{context: "Continue", season: 1, episode: 5}, {context: "NextEpisode", season: 1, episode: 5}}, planned: "S1E3 S1E4"},
		{name: "a pointer older than the window does not conflict",
			trakt: fakeTrakt{history: eps(1, 1, 2), seasons: two},
			ptrs:  []ptr{{context: "Continue", season: 1, episode: 5}, {context: "Continue", season: 1, episode: 9, when: old}}, planned: "S1E3 S1E4"},
		{name: "older than the window",
			trakt: fakeTrakt{history: eps(1, 1, 2), seasons: two},
			ptrs:  []ptr{{context: "Continue", season: 1, episode: 5, when: old}}},
		{name: "denied",
			trakt: fakeTrakt{history: eps(1, 1, 2), seasons: two}, cfg: &sources.Config{Deny: []string{testShow}},
			ptrs: []ptr{{context: "Continue", season: 1, episode: 5}}},
		{name: "approved titles still take everything",
			trakt: fakeTrakt{history: []seasonEp{{1, 3}}, seasons: two}, cfg: &sources.Config{Allow: []string{testShow}},
			ptrs: []ptr{{context: "Continue", season: 1, episode: 6}}, planned: "S1E1 S1E2 S1E4 S1E5"},
		{name: "longest run",
			trakt: fakeTrakt{history: eps(1, 1, 1), seasons: two},
			ptrs:  []ptr{{context: "Continue", season: 1, episode: 12}}, planned: "S1E2 S1E3 S1E4 S1E5 S1E6 S1E7 S1E8 S1E9 S1E10 S1E11"},
		{name: "one episode over the cap is held",
			trakt: fakeTrakt{history: eps(1, 1, 1), seasons: map[int]int{1: 13}},
			ptrs:  []ptr{{context: "Continue", season: 1, episode: 13}}, held: "S01E02 S01E03 S01E04 S01E05 S01E06 S01E07 S01E08 S01E09 S01E10 S01E11 S01E12"},
		{name: "a direct report inside the run is written once",
			trakt: fakeTrakt{history: eps(1, 1, 2), seasons: two},
			extra: []sources.Watch{{Kind: sources.KindEpisode, Source: "hbomax", ShowTitle: testShow, Season: 1, Episode: 4, WatchedAt: testWhen}},
			ptrs:  []ptr{{context: "Continue", season: 1, episode: 6}}, planned: "S1E3 S1E4 S1E5"},
		{name: "movies are held",
			trakt: fakeTrakt{movies: []string{"Paper Comets"}},
			extra: []sources.Watch{{Kind: sources.KindMovie, Source: "netflix", MovieTitle: "Paper Comets", WatchedAt: testWhen}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rep := plan(t, &tt.trakt, tt.cfg, tt.extra, tt.ptrs...)
			if got := plannedEpisodes(rep); got != tt.planned {
				t.Errorf("planned = %q, want %q", got, tt.planned)
			}
			if got := heldEpisodes(rep); got != tt.held {
				t.Errorf("held = %q, want %q", got, tt.held)
			}
			if len(rep.Unresolved) != 0 {
				t.Errorf("unresolved = %v", rep.Unresolved)
			}
			if len(tt.trakt.movies) > 0 && (len(rep.PendingReview) != 1 || !reflect.DeepEqual(rep.PendingReview[0].HoldKeys, []string{"movie:90"})) {
				t.Errorf("movie hold = %+v", rep.PendingReview)
			}
		})
	}
}

func TestSyncFinishedSeason(t *testing.T) {
	next := func(season int) []ptr { return []ptr{{context: "NextSeason", season: season, episode: 1}} }
	unknown := func(season int) []string {
		return []string{fmt.Sprintf("season: %s S%d finished, but its last episode is unknown", testShow, season)}
	}
	for _, tt := range []struct {
		name          string
		trakt         fakeTrakt
		ptrs          []ptr
		planned, held string
		unresolved    []string
	}{
		{name: "adds the finale and the run before it",
			trakt: fakeTrakt{history: eps(1, 1, 5), seasons: map[int]int{1: 8, 2: 8}}, ptrs: next(2), planned: "S1E6 S1E7 S1E8"},
		{name: "fully logged season adds nothing",
			trakt: fakeTrakt{history: eps(1, 1, 8), seasons: map[int]int{1: 8, 2: 8}}, ptrs: next(2)},
		{name: "gaps stay held",
			trakt: fakeTrakt{history: []seasonEp{{1, 1}, {1, 3}}, seasons: map[int]int{1: 5, 2: 8}}, ptrs: next(2), planned: "S1E4 S1E5", held: "S01E02"},
		{name: "over the cap only the finale is added",
			trakt: fakeTrakt{history: eps(1, 1, 1), seasons: map[int]int{1: 12, 2: 8}}, ptrs: next(2), planned: "S1E12",
			held: "S01E02 S01E03 S01E04 S01E05 S01E06 S01E07 S01E08 S01E09 S01E10 S01E11"},
		{name: "skipped seasons are not claimed",
			trakt: fakeTrakt{history: eps(1, 1, 3), seasons: map[int]int{1: 3, 2: 3, 3: 3, 4: 3}}, ptrs: next(4), planned: "S3E3", held: "S03E01 S03E02"},
		{name: "show without history is held",
			trakt: fakeTrakt{seasons: map[int]int{1: 2, 2: 2}}, ptrs: next(2), held: "S01E01 S01E02"},
		{name: "season one start finishes nothing",
			trakt: fakeTrakt{history: eps(0, 1, 1), seasons: map[int]int{0: 2, 1: 4}}, ptrs: next(1)},
		{name: "not at the first episode",
			trakt: fakeTrakt{history: eps(1, 1, 1), seasons: map[int]int{1: 4, 2: 4}}, ptrs: []ptr{{context: "NextSeason", season: 2, episode: 3}}},
		{name: "season data unreadable",
			trakt: fakeTrakt{history: eps(1, 1, 5), seasonErr: true}, ptrs: next(2), unresolved: unknown(1)},
		{name: "finished season not in Trakt",
			trakt: fakeTrakt{history: eps(1, 1, 5), seasons: map[int]int{1: 8, 3: 8}}, ptrs: next(3), unresolved: unknown(2)},
		{name: "next season not in Trakt means the service splits seasons",
			trakt: fakeTrakt{history: eps(1, 1, 5), seasons: map[int]int{1: 16}}, ptrs: next(2), unresolved: unknown(1)},
		{name: "last listed episode has not aired",
			trakt: fakeTrakt{history: eps(1, 1, 5), seasons: map[int]int{1: 8, 2: 8}, unaired: map[int]int{1: 1}}, ptrs: next(2), unresolved: unknown(1)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rep := plan(t, &tt.trakt, nil, nil, tt.ptrs...)
			if got := plannedEpisodes(rep); got != tt.planned {
				t.Errorf("planned = %q, want %q", got, tt.planned)
			}
			if got := heldEpisodes(rep); got != tt.held {
				t.Errorf("held = %q, want %q", got, tt.held)
			}
			if !reflect.DeepEqual(rep.Unresolved, tt.unresolved) {
				t.Errorf("unresolved = %v, want %v", rep.Unresolved, tt.unresolved)
			}
		})
	}
}

func TestSyncRunDates(t *testing.T) {
	seasons := map[int]int{1: 5, 2: 5}
	for _, tt := range []struct {
		name string
		p    ptr
	}{
		{"continue", ptr{context: "Continue", season: 1, episode: 6}},
		{"next episode", ptr{context: "NextEpisode", season: 1, episode: 6}},
		{"finished season", ptr{context: "NextSeason", season: 2, episode: 1}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := seasons
			if tt.p.season == 1 {
				s = map[int]int{1: 8}
			}
			rep := plan(t, &fakeTrakt{history: eps(1, 1, 2), seasons: s}, nil, nil, tt.p)
			var got []string
			for _, p := range rep.Planned {
				got = append(got, p.WatchedAt)
				if p.NeedsReview {
					t.Errorf("planned catch-up still marked needs_review: %+v", p)
				}
			}
			want := []string{"2026-05-18T21:29:58Z", "2026-05-18T21:29:59Z", "2026-05-18T21:30:00Z"}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("watched_at = %v, want %v", got, want)
			}
		})
	}
}

// A second run, with the first run's plays in history, must add nothing.
func TestSyncCatchUpIsIdempotent(t *testing.T) {
	for _, p := range []ptr{{context: "Continue", season: 1, episode: 6}, {context: "NextSeason", season: 2, episode: 1}} {
		f := &fakeTrakt{history: eps(1, 1, 2), seasons: map[int]int{1: 8, 2: 8}}
		first := plan(t, f, nil, nil, p)
		if len(first.Planned) == 0 {
			t.Fatal("first run planned nothing")
		}
		for _, e := range first.Planned {
			f.history = append(f.history, seasonEp{e.Season, e.Episode})
		}
		if second := plan(t, f, nil, nil, p); len(second.Planned)+len(second.PendingReview) != 0 {
			t.Errorf("%s second run = %+v held %+v", p.context, second.Planned, second.PendingReview)
		}
	}
}

func TestSyncHoldKeys(t *testing.T) {
	f := &fakeTrakt{history: eps(1, 2, 2), seasons: map[int]int{1: 8, 2: 8}}
	keys := func(ptrs ...ptr) []string {
		rep := plan(t, f, nil, nil, ptrs...)
		if len(rep.PendingReview) != 1 {
			t.Fatalf("pending = %+v", rep.PendingReview)
		}
		return rep.PendingReview[0].HoldKeys
	}
	first := keys(ptr{context: "Continue", season: 2, episode: 3})
	if !reflect.DeepEqual(first, []string{"show:7:s2"}) {
		t.Errorf("keys = %v", first)
	}
	// More held episodes in the same season are not a new hold.
	if grown := keys(ptr{context: "Continue", season: 2, episode: 6}); !reflect.DeepEqual(grown, first) {
		t.Errorf("keys changed as the season grew: %v", grown)
	}
	// A hold in another season of the same show is.
	both := keys(ptr{context: "Continue", season: 1, episode: 5}, ptr{context: "Continue", season: 2, episode: 6})
	if !reflect.DeepEqual(both, []string{"show:7:s1", "show:7:s2"}) {
		t.Errorf("keys = %v", both)
	}

	b, err := json.Marshal(pendingFrom("show", testShow, []syncPlanned{{Kind: "episode", TraktID: 7, Season: 1, Episode: 2, WatchedAt: "2026-05-18T21:30:00Z", Source: "upnext"}}))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"kind":"show","title":"Lantern Harbor","items":1,"last_seen":"2026-05-18","sources":["upnext"],"episodes":["S01E02"],"hold_keys":["show:7:s1"]}`
	if string(b) != want {
		t.Errorf("pending_review JSON\n got %s\nwant %s", b, want)
	}
}
