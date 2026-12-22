package cmd

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/omarshahine/trakt-plugin/api"
	"github.com/omarshahine/trakt-plugin/sources"
)

// maxCatchUpEpisodes is the longest run added without approval. It covers a
// typical streaming season; a longer jump from one pointer is more likely a
// numbering mismatch or someone else's viewing.
const maxCatchUpEpisodes = 10

type seasonEp struct{ season, episode int }

// position is one place in a show that Up Next points at. Several apps may
// report the same one.
type position struct {
	titles []string  // the episode titles the service gave
	when   time.Time // the earliest report
}

func addPosition(all map[int]map[seasonEp]*position, id int, p sources.Pointer) {
	if all[id] == nil {
		all[id] = map[seasonEp]*position{}
	}
	key := seasonEp{p.Season, p.Episode}
	pos := all[id][key]
	if pos == nil {
		pos = &position{when: p.When}
		all[id][key] = pos
	}
	if p.When.Before(pos.when) {
		pos.when = p.When
	}
	// A show title in the episode field says nothing about the episode.
	if sources.Normalize(p.EpisodeTitle) != sources.Normalize(p.ShowTitle) {
		pos.titles = append(pos.titles, p.EpisodeTitle)
	}
}

// titleAgreement says whether a service's episode title supports the idea
// that it numbers the show the way Trakt does.
type titleAgreement int

const (
	titleUnknown titleAgreement = iota // missing, generic, or only partly equal
	titleMatches
	titleDiffers
)

// titleCheck compares the service's titles for a position with Trakt's title
// for the same season and episode number. Any difference wins.
func (p *position) titleCheck(seasons []api.SeasonEpisodes, at seasonEp) titleAgreement {
	out := titleUnknown
	if p == nil {
		return out
	}
	ep, ok := findEpisode(seasons, at)
	if !ok {
		return out
	}
	for _, t := range p.titles {
		switch compareTitles(t, ep.title) {
		case titleDiffers:
			return titleDiffers
		case titleMatches:
			out = titleMatches
		}
	}
	return out
}

// genericTitle matches placeholders that repeat in every season, after
// sources.Normalize: "Episode 1", "Chapter Two", "S2 E1", "12", "TBA".
var genericTitle = regexp.MustCompile(`^(tba|tbd|untitled|(s(eason)? ?\d+ ?)?(e|ep|episode|episodio|folge|chapter|capitulo|chapitre|part|parte|partie|teil|week|day)? ?` +
	`(\d+|one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve))$`)

func compareTitles(service, trakt string) titleAgreement {
	a, b := sources.Normalize(service), sources.Normalize(trakt)
	switch {
	case a == "" || b == "" || genericTitle.MatchString(a) || genericTitle.MatchString(b):
		return titleUnknown
	case a == b:
		return titleMatches
	case strings.Contains(" "+a+" ", " "+b+" ") || strings.Contains(" "+b+" ", " "+a+" "):
		// "Low Tide" and "Low Tide, Part 1": neither proof nor a clear mismatch.
		return titleUnknown
	}
	return titleDiffers
}

// catchUpRun returns the implied episodes that may be written without
// approval, with their air dates: the unbroken run in one season from the
// highest episode in history, plus one, up to the end of what the pointer
// implies. It returns nil, leaving everything held, when:
//   - the show has pointers at different positions (which one is current, or
//     whose it is, is unknown);
//   - the season has no logged episode, or is season 0;
//   - a later season is logged, so the pointer went back (a rewatch) and the
//     missing episodes are gaps like any other below the latest play;
//   - the run is longer than maxCatchUpEpisodes;
//   - the service seems to number the show differently: Trakt does not list
//     the pointer's episode or gives it a clearly different title, or an
//     episode of the run had not aired at the pointer's time. A finished
//     season needs more, a matching title, because a service that splits one
//     Trakt season in two would otherwise claim the second half.
//
// seasons is only called when a run survives the cheaper checks.
func catchUpRun(fresh []syncPlanned, watched map[string]bool, positions map[seasonEp]*position, seasons func() []api.SeasonEpisodes) map[seasonEp]time.Time {
	if len(positions) != 1 {
		return nil
	}
	season, end, seasonEnd := 0, 0, false
	for _, p := range fresh {
		if p.NeedsReview && p.runEnd > 0 {
			season, end, seasonEnd = p.Season, p.runEnd, p.seasonEnd // one position, so one season and one end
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
	var when time.Time
	for at, pos := range positions {
		if _, ok := findEpisode(listed, at); !ok {
			return nil
		}
		agreement := pos.titleCheck(listed, at)
		if agreement == titleDiffers || (seasonEnd && agreement != titleMatches) {
			return nil
		}
		when = pos.when
	}
	run := map[seasonEp]time.Time{}
	for e := highest + 1; e <= end; e++ {
		at := seasonEp{season, e}
		if !airedBy(listed, at, when) {
			return nil
		}
		ep, _ := findEpisode(listed, at)
		run[at] = *ep.aired
	}
	return run
}

// finaleFollowsHistory reports whether p is the last episode of a finished
// season and the episode before it is already in history. Then the finale is
// the only thing the pointer can add, so it needs no proof of numbering.
func finaleFollowsHistory(p syncPlanned, watched map[string]bool, seasons func(int) []api.SeasonEpisodes) bool {
	return p.seasonEnd && p.Episode == p.runEnd && watched[fmt.Sprintf("%d:%d", p.Season, p.Episode-1)] &&
		airedBy(seasons(p.TraktID), seasonEp{p.Season, p.Episode}, p.at)
}

// finishedSeason lists the episode numbers of a season the viewer finished,
// in order. It fails rather than guess when Trakt lacks the season or the one
// after it, or when the last listed episode has not aired yet.
func finishedSeason(seasons []api.SeasonEpisodes, season int, now time.Time) ([]int, bool) {
	if _, ok := findEpisode(seasons, seasonEp{season + 1, 1}); !ok {
		return nil, false
	}
	var eps []int
	for _, s := range seasons {
		if s.Number != season {
			continue
		}
		for _, e := range s.Episodes {
			if e.Number > 0 {
				eps = append(eps, e.Number)
			}
		}
	}
	sort.Ints(eps)
	if len(eps) == 0 || !airedBy(seasons, seasonEp{season, eps[len(eps)-1]}, now) {
		return nil, false
	}
	return eps, true
}

type listedEpisode struct {
	title string
	aired *time.Time // nil when Trakt has no air date
}

func findEpisode(seasons []api.SeasonEpisodes, at seasonEp) (listedEpisode, bool) {
	for _, s := range seasons {
		if s.Number != at.season {
			continue
		}
		for _, e := range s.Episodes {
			if e.Number == at.episode {
				return listedEpisode{e.Title, e.FirstAired}, true
			}
		}
	}
	return listedEpisode{}, false
}

func airedBy(seasons []api.SeasonEpisodes, at seasonEp, t time.Time) bool {
	ep, ok := findEpisode(seasons, at)
	return ok && ep.aired != nil && !ep.aired.After(t)
}

// spaceRuns sets watched_at for episodes implied by one pointer. They share
// its time, and the real times are unknown. The last one keeps that time and
// each earlier one gets a second less, so history sorts in episode order
// without inventing viewing hours. If that would move any of them to the
// previous local day, out of the since window or before it aired, the whole
// run keeps the pointer's time.
func spaceRuns(eps []syncPlanned, since time.Duration, now time.Time) {
	type runKey struct {
		season, end int
		at          int64
	}
	runs := map[runKey][]int{}
	for i, p := range eps {
		if p.runEnd > 0 {
			k := runKey{p.Season, p.runEnd, p.at.UnixNano()}
			runs[k] = append(runs[k], i)
		}
	}
	for _, run := range runs {
		sort.Slice(run, func(a, b int) bool { return eps[run[a]].Episode > eps[run[b]].Episode })
		local := eps[run[0]].at.In(time.Local)
		floor := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.Local)
		if oldest := now.Add(-since); since > 0 && oldest.After(floor) {
			floor = oldest
		}
		spaced := make([]time.Time, len(run))
		fits := true
		for n, i := range run {
			spaced[n] = eps[i].at.Add(-time.Duration(n) * time.Second)
			if spaced[n].Before(floor) || spaced[n].Before(eps[i].aired) {
				fits = false
			}
		}
		if !fits {
			continue
		}
		for n, i := range run {
			eps[i].WatchedAt = spaced[n].UTC().Format(time.RFC3339)
		}
	}
}
