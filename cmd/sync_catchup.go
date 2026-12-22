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

// titleAgreement says whether a service's episode title supports the idea
// that it numbers the show the way Trakt does.
type titleAgreement int

const (
	titleUnknown titleAgreement = iota // missing, generic, repeated, or only partly equal
	titleMatches
	titleDiffers
)

// checkTitles compares the titles a service gave for a position with Trakt's
// for the same numbers. Any difference wins, and a position Trakt does not
// list differs. Only a title that occurs once in the show proves anything.
func checkTitles(seasons []api.SeasonEpisodes, at seasonEp, titles []string) titleAgreement {
	ep, ok := findEpisode(seasons, at)
	if !ok {
		return titleDiffers
	}
	uses := map[string]int{}
	for _, s := range seasons {
		for _, e := range s.Episodes {
			uses[sources.Normalize(e.Title)]++
		}
	}
	out := titleUnknown
	for _, t := range titles {
		if uses[sources.Normalize(t)] > 1 || uses[sources.Normalize(ep.title)] > 1 {
			continue
		}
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

// inferredWrites is the one rule for writing episodes that Up Next only
// implies. It returns those that may be written without approval; the caller
// holds the rest. A held episode costs one approval, a wrong one damages the
// history, so nothing may contradict the pointer and history or a title must
// support it.
//
// Contradictions, which hold everything:
//   - the show has pointers at different positions, specials included;
//   - Trakt does not list the pointer's episode, or its title clearly differs.
//
// The last episode of a finished season is written if it had aired by the
// pointer's time and either the title matches or the episode before it is in
// history. Services split seasons, so without a match nothing else is.
//
// Earlier episodes are written only as an unbroken run that starts after the
// highest one in history for that season, is at most maxCatchUpEpisodes long
// and had aired by the pointer's time. A later logged season means the
// pointer went back (a rewatch), so what is missing is a gap, not a run.
//
// seasons is only called when something could be written.
func inferredWrites(fresh []syncPlanned, watched map[string]bool, positions map[seasonEp][]string, seasons func() []api.SeasonEpisodes) map[seasonEp]bool {
	var from *syncPlanned
	for i := range fresh {
		if fresh[i].NeedsReview && fresh[i].runEnd > 0 {
			from = &fresh[i] // one position, so any episode gives season, end and time
			break
		}
	}
	if from == nil || len(positions) != 1 {
		return nil
	}
	season, end := from.Season, from.runEnd
	highest, laterSeason := 0, false
	for key := range watched {
		var s, e int
		if _, err := fmt.Sscanf(key, "%d:%d", &s, &e); err != nil {
			continue
		}
		laterSeason = laterSeason || s > season
		if s == season && e > highest {
			highest = e
		}
	}
	run := !laterSeason && highest > 0 && highest < end && end-highest <= maxCatchUpEpisodes
	if !run && !from.seasonEnd {
		return nil
	}

	listed := seasons()
	agreement := titleUnknown
	for at, titles := range positions {
		agreement = checkTitles(listed, at, titles)
	}
	if agreement == titleDiffers {
		return nil
	}
	write := map[seasonEp]bool{}
	if from.seasonEnd {
		finale := seasonEp{season, end}
		if airedBy(listed, finale, from.at) && (agreement == titleMatches || watched[fmt.Sprintf("%d:%d", season, end-1)]) {
			write[finale] = true
		}
		run = run && agreement == titleMatches
	}
	for e := highest + 1; run && e <= end; e++ {
		run = airedBy(listed, seasonEp{season, e}, from.at)
	}
	for e := highest + 1; run && e <= end; e++ {
		write[seasonEp{season, e}] = true
	}
	return write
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
// previous local day, out of the since window or before its air date (or the
// air date is unknown), the whole run keeps the pointer's time.
func spaceRuns(eps []syncPlanned, since time.Duration, now time.Time, seasons func() []api.SeasonEpisodes) {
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
	day := func(t time.Time) string { return t.In(time.Local).Format(time.DateOnly) }
	for _, run := range runs {
		if len(run) == 1 {
			continue
		}
		sort.Slice(run, func(a, b int) bool { return eps[run[a]].Episode > eps[run[b]].Episode })
		at, fits := eps[run[0]].at, true
		spaced := func(n int) time.Time { return at.Add(-time.Duration(n) * time.Second) }
		for n, i := range run {
			t := spaced(n)
			fits = fits && day(t) == day(at) && (since <= 0 || now.Sub(t) <= since) &&
				airedBy(seasons(), seasonEp{eps[i].Season, eps[i].Episode}, t)
		}
		for n, i := range run {
			if fits {
				eps[i].WatchedAt = spaced(n).UTC().Format(time.RFC3339)
			}
		}
	}
}
