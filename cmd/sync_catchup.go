package cmd

import (
	"fmt"
	"sort"
	"time"

	"github.com/omarshahine/trakt-plugin/api"
	"github.com/omarshahine/trakt-plugin/sources"
)

// maxCatchUpEpisodes is the longest run added without approval. It covers a
// typical streaming season; a longer jump from one pointer is more likely a
// numbering mismatch or someone else's viewing.
const maxCatchUpEpisodes = 10

type seasonEp struct{ season, episode int }

// catchUpRun returns the implied episodes that may be written without
// approval: the unbroken run in one season from the highest episode in
// history, plus one, up to the end of what the pointer implies. It returns
// nil, leaving everything held, when:
//   - the show has pointers at different positions (which one is current, or
//     whose it is, is unknown);
//   - the season has no logged episode, or is season 0;
//   - a later season is logged, so the pointer went back (a rewatch) and the
//     missing episodes are gaps like any other below the latest play;
//   - the run is longer than maxCatchUpEpisodes;
//   - Trakt does not list every episode of the run as aired, or does not list
//     the pointer's own episode, so the service numbers the show differently.
//
// seasons is only called when a run survives the cheaper checks.
func catchUpRun(fresh []syncPlanned, watched map[string]bool, positions map[seasonEp]bool, seasons func() []api.SeasonEpisodes, now time.Time) map[seasonEp]bool {
	if len(positions) != 1 {
		return nil
	}
	season, end := 0, 0
	for _, p := range fresh {
		if p.NeedsReview && p.runEnd > 0 {
			season, end = p.Season, p.runEnd // one position, so one season and one end
			break
		}
	}
	if season <= 0 {
		return nil
	}
	highest := 0
	for key := range watched {
		var s, e int
		if _, err := fmt.Sscanf(key, "%d:%d", &s, &e); err != nil {
			continue
		}
		if s > season {
			return nil
		}
		if s == season && e > highest {
			highest = e
		}
	}
	if highest == 0 || end <= highest || end-highest > maxCatchUpEpisodes {
		return nil
	}

	listed := seasons()
	for pos := range positions {
		if _, ok := airDates(listed, pos.season, now)[pos.episode]; !ok {
			return nil
		}
	}
	aired := airDates(listed, season, now)
	run := map[seasonEp]bool{}
	for e := highest + 1; e <= end; e++ {
		if !aired[e] {
			return nil
		}
		run[seasonEp{season, e}] = true
	}
	return run
}

// finishedSeason lists the episode numbers of a season the viewer finished,
// in order. It fails rather than guess when Trakt lacks the season or the one
// after it (the service then splits seasons differently), or when the last
// listed episode has not aired.
func finishedSeason(seasons []api.SeasonEpisodes, season int, now time.Time) ([]int, bool) {
	aired := airDates(seasons, season, now)
	if _, ok := airDates(seasons, season+1, now)[1]; !ok {
		return nil, false
	}
	var eps []int
	for e := range aired {
		eps = append(eps, e)
	}
	sort.Ints(eps)
	if len(eps) == 0 || !aired[eps[len(eps)-1]] {
		return nil, false
	}
	return eps, true
}

// airDates maps each listed episode number of a season to whether it has
// aired. Trakt gives no air date for unannounced episodes.
func airDates(seasons []api.SeasonEpisodes, season int, now time.Time) map[int]bool {
	out := map[int]bool{}
	for _, s := range seasons {
		if s.Number != season {
			continue
		}
		for _, e := range s.Episodes {
			if e.Number > 0 {
				out[e.Number] = e.FirstAired != nil && !e.FirstAired.After(now)
			}
		}
	}
	return out
}

// runTime picks watched_at for a watch. Every episode implied by one pointer
// shares its time, and the real times are unknown. The last one gets the
// pointer time and each earlier one a second less: history sorts in episode
// order, and the plays stay on the day the service reported instead of being
// spread over invented hours.
func runTime(w sources.Watch) time.Time {
	if w.RunEnd <= w.Episode {
		return w.WatchedAt
	}
	return w.WatchedAt.Add(-time.Duration(w.RunEnd-w.Episode) * time.Second)
}
