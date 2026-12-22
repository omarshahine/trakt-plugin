package sources

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"time"
)

// UpNext reads the Apple TV app's Up Next row from tv.apple.com. It covers
// every app that reports to the TV app (Apple TV+, iTunes, and partners such
// as Paramount+, Hulu, HBO Max, Peacock, Prime Video) on all of the user's
// Apple devices.
//
// Each entry is a pointer. "NextEpisode" at SxEy proves the viewer finished
// SxE(y-1), which is reported as a confirmed watch. "NextSeason" at S(x+1)E1
// says they finished season x; the caller finds its last episode in Trakt,
// which may number the show differently. Earlier episodes, and everything
// before a "Continue" pointer, are only implied (the viewer may have skipped
// ahead, or someone else may share the Apple ID), so they are reported with
// NeedsReview set; the caller decides whether Trakt history supports them.
// Movies in Up Next are in progress or unstarted, so they are never reported.
type UpNext struct {
	Cookies CookieLoader
	// Unlabeled collects show titles whose app is not named in the
	// response (HBO Max reports this way), for the HBO Max source.
	Unlabeled map[string]time.Time
	// Pointers lists every episode pointer on the shelf, including those
	// that imply no watch, so the caller can spot conflicting positions.
	Pointers []Pointer
}

// Pointer is one show's position in Up Next.
type Pointer struct {
	ShowTitle       string
	Season, Episode int
	// EpisodeTitle is the title the service gives that episode, if any.
	EpisodeTitle string
	When         time.Time
}

func (u *UpNext) Name() string { return "upnext" }

const tvBase = "https://tv.apple.com"

// upNextShelf is the id of the Up Next shelf.
const upNextShelf = "uts.col.UpNext"

// maxShelfPages bounds the Up Next read.
const maxShelfPages = 20

var jwtRe = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`)

func (u *UpNext) Fetch(ctx context.Context) ([]Watch, error) {
	jar, err := u.Cookies(ctx, ".tv.apple.com")
	if err != nil {
		return nil, err
	}
	if jar["media-user-token"] == "" {
		return nil, fmt.Errorf("tv.apple.com: no media-user-token cookie (sign in at tv.apple.com)")
	}

	page, err := fetch(ctx, tvBase+"/us", nil)
	if err != nil {
		return nil, err
	}
	// The token sits URL-encoded in a meta/config blob. Search the raw page
	// first; only fall back to a decoded copy (QueryUnescape fails on any
	// stray '%', so a failed decode must not hide the raw match).
	devToken := jwtRe.FindString(string(page.Body))
	if devToken == "" {
		if unescaped, err := url.QueryUnescape(string(page.Body)); err == nil {
			devToken = jwtRe.FindString(unescaped)
		} else if unescaped, err := url.PathUnescape(string(page.Body)); err == nil {
			devToken = jwtRe.FindString(unescaped)
		}
	}
	if devToken == "" {
		return nil, fmt.Errorf("tv.apple.com: web app token not found (page layout changed?)")
	}
	headers := map[string]string{
		"Accept":           "application/json",
		"Authorization":    "Bearer " + devToken,
		"media-user-token": jar["media-user-token"],
		"Cookie":           jar.Header(),
		"Origin":           tvBase,
		"Referer":          tvBase + "/",
	}

	params := url.Values{"caller": {"web"}, "locale": {"en-US"}, "pfm": {"web"}, "sf": {"143441"}, "v": {"90"}}
	cfg, err := fetch(ctx, tvBase+"/api/uts/v3/configurations?"+params.Encode(), headers)
	if err != nil {
		return nil, err
	}
	if cfg.Status != 200 {
		return nil, fmt.Errorf("tv.apple.com configurations: HTTP %d", cfg.Status)
	}
	var conf struct {
		Data struct {
			ApplicationProps struct {
				RequiredParamsMap map[string]map[string]interface{} `json:"requiredParamsMap"`
			} `json:"applicationProps"`
			UserProps struct {
				ActiveUser interface{} `json:"activeUser"`
			} `json:"userProps"`
		} `json:"data"`
	}
	if err := json.Unmarshal(cfg.Body, &conf); err != nil {
		return nil, fmt.Errorf("tv.apple.com configurations: %w", err)
	}
	if conf.Data.UserProps.ActiveUser == nil {
		return nil, fmt.Errorf("tv.apple.com: session is not signed in")
	}
	for k, v := range conf.Data.ApplicationProps.RequiredParamsMap["Default"] {
		params.Set(k, fmt.Sprint(v))
	}

	var all []upNextItem
	channels := map[string]string{}
	next := ""
	var incomplete error
	for i := 0; i < maxShelfPages; i++ {
		q := url.Values{}
		for k, v := range params {
			q[k] = v
		}
		if next != "" {
			q.Set("nextToken", next)
		}
		resp, err := fetch(ctx, tvBase+"/api/uts/v3/shelves/"+upNextShelf+"?"+q.Encode(), headers)
		if err != nil {
			return nil, err
		}
		if resp.Status != 200 {
			return nil, fmt.Errorf("tv.apple.com Up Next: HTTP %d", resp.Status)
		}
		items, ch, tok, err := ParseUpNext(resp.Body)
		if err != nil {
			return nil, err
		}
		// A page that was announced, or announces another, must have an item
		// list, even an empty one. Without it, positions may be missing.
		// ParseUpNext gives the page that ends the list an empty one.
		if items == nil && (next != "" || tok != "") {
			incomplete = fmt.Errorf("tv.apple.com Up Next: page %d has no item list, list is incomplete", i+1)
			break
		}
		all = append(all, items...)
		for k, v := range ch {
			channels[k] = v
		}
		next = tok
		if next == "" {
			break
		}
	}

	u.Unlabeled = map[string]time.Time{}
	for _, it := range all {
		if it.Type == "Episode" && channels[it.ChannelID] == "" && it.ShowTitle != "" {
			if ts := it.When(); ts.After(u.Unlabeled[it.ShowTitle]) {
				u.Unlabeled[it.ShowTitle] = ts
			}
		}
	}
	u.Pointers = UpNextPointers(all)
	if incomplete == nil && next != "" {
		incomplete = fmt.Errorf("tv.apple.com Up Next: more than %d pages, list is incomplete", maxShelfPages)
	}
	// Even then, return what was read: confirmed watches hold on their own.
	return InferUpNext(all), incomplete
}

type upNextItem struct {
	Type          string `json:"type"`
	ShowTitle     string `json:"showTitle"`
	Title         string `json:"title"`
	SeasonNumber  int    `json:"seasonNumber"`
	EpisodeNumber int    `json:"episodeNumber"`
	Context       string `json:"context"`
	Timestamp     int64  `json:"timestamp"`
	Playable      struct {
		ChannelID string `json:"channelId"`
	} `json:"playable"`
	ChannelID string `json:"-"`
}

// When converts the millisecond timestamp.
func (it upNextItem) When() time.Time {
	if it.Timestamp <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(it.Timestamp)
}

// ParseUpNext decodes one shelf page: items, channel id→name, next token.
// Items are nil when the page has no item list, except on the page that ends
// the list. The last page with items can still have a token; the page after it
// is then the Up Next shelf without an items key and without a token. A null
// item list is not that page.
func ParseUpNext(body []byte) ([]upNextItem, map[string]string, string, error) {
	var page struct {
		Data struct {
			Shelf struct {
				ID        string          `json:"id"`
				Items     json.RawMessage `json:"items"` // nil only when the key is missing
				NextToken string          `json:"nextToken"`
			} `json:"shelf"`
			Channels map[string]struct {
				Name string `json:"name"`
			} `json:"channels"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &page); err != nil {
		return nil, nil, "", fmt.Errorf("tv.apple.com Up Next: %w", err)
	}
	ch := map[string]string{}
	for k, v := range page.Data.Channels {
		ch[k] = v.Name
	}
	var items []upNextItem
	if raw := page.Data.Shelf.Items; raw != nil {
		if err := json.Unmarshal(raw, &items); err != nil {
			return nil, nil, "", fmt.Errorf("tv.apple.com Up Next: %w", err)
		}
	} else if page.Data.Shelf.ID == upNextShelf && page.Data.Shelf.NextToken == "" {
		items = []upNextItem{}
	}
	for i := range items {
		items[i].ChannelID = items[i].Playable.ChannelID
	}
	return items, ch, page.Data.Shelf.NextToken, nil
}

// positional reports whether an item says where the viewer is in a show.
// Other contexts (e.g. a show just added to Up Next) say nothing.
func (it upNextItem) positional() bool {
	if it.Type != "Episode" || it.ShowTitle == "" || it.EpisodeNumber <= 0 {
		return false
	}
	return it.Context == "NextEpisode" || it.Context == "Continue" || it.Context == "NextSeason"
}

// UpNextPointers lists the position each Up Next item reports.
func UpNextPointers(items []upNextItem) []Pointer {
	var out []Pointer
	for _, it := range items {
		if it.positional() {
			out = append(out, Pointer{ShowTitle: it.ShowTitle, Season: it.SeasonNumber, Episode: it.EpisodeNumber, EpisodeTitle: it.Title, When: it.When()})
		}
	}
	return out
}

// InferUpNext turns Up Next pointers into watches. "NextEpisode" at SxEy
// confirms SxE(y-1); every other earlier episode in the season is implied
// only and marked NeedsReview. "NextSeason" at SxE1 reports the end of season
// x-1 and says nothing about older seasons. Specials (season 0) imply
// nothing.
func InferUpNext(items []upNextItem) []Watch {
	var out []Watch
	for _, it := range items {
		if !it.positional() || it.SeasonNumber < 1 {
			continue
		}
		if it.Context == "NextSeason" {
			if it.EpisodeNumber == 1 && it.SeasonNumber > 1 {
				out = append(out, Watch{
					Kind:      KindEpisode,
					Source:    "upnext",
					ShowTitle: it.ShowTitle,
					Season:    it.SeasonNumber - 1,
					WatchedAt: it.When(),
					SeasonEnd: true,
				})
			}
			continue
		}
		for e := 1; e < it.EpisodeNumber; e++ {
			confirmed := it.Context == "NextEpisode" && e == it.EpisodeNumber-1
			out = append(out, Watch{
				Kind:        KindEpisode,
				Source:      "upnext",
				ShowTitle:   it.ShowTitle,
				Season:      it.SeasonNumber,
				Episode:     e,
				WatchedAt:   it.When(),
				Inferred:    !confirmed,
				NeedsReview: !confirmed,
				RunEnd:      it.EpisodeNumber - 1,
			})
		}
	}
	return out
}
