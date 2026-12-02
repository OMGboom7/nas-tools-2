package filterconfig

import (
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

// LocalTitleTarget is the already identified film or series a release must match.
type LocalTitleTarget struct {
	Movie                                  bool
	ID, Original, Input, CatalogName, Year string
	Aliases                                []struct{ Country, Title string }
	Seasons                                int
	AirDates                               []string
}

type TitleChoice struct {
	ID, Title, OriginalName, Name string
}

type LocalTitleMatch struct {
	Target                           LocalTitleTarget
	Name, Release, Description, Year string
	Season, EndSeason                int
	Choices                          []TitleChoice // nil requests a lookup; an empty response is definitive.
}

type TitleDecision struct {
	Match  bool   `json:"match"`
	Lookup string `json:"lookup,omitempty"`
}

func clusters(s string) []string {
	var parts []string
	g := uniseg.NewGraphemes(s)
	for g.Next() {
		parts = append(parts, g.Str())
	}
	return parts
}

// Jaro operates on grapheme clusters. Each position in the second string is
// consumed at most once, even for long titles with many repeated characters.
func jaro(a, b string) float64 {
	if a == "" || b == "" {
		return 0
	}
	if a == b {
		return 1
	}
	x, y := clusters(a), clusters(b)
	window := max(0, max(len(x), len(y))/2-1)
	positions := make(map[string][]int)
	for i, c := range y {
		positions[c] = append(positions[c], i)
	}
	selected := make([]bool, len(y))
	common := make([]string, 0, min(len(x), len(y)))
	for i, c := range x {
		p := positions[c]
		for len(p) > 0 && p[0] < i-window {
			p = p[1:]
		}
		if len(p) > 0 && p[0] <= i+window {
			selected[p[0]] = true
			common = append(common, c)
			p = p[1:]
		}
		positions[c] = p
	}
	if len(common) == 0 {
		return 0
	}
	different, next := 0, 0
	for i, ok := range selected {
		if ok {
			if common[next] != y[i] {
				different++
			}
			next++
		}
	}
	n := float64(len(common))
	return (n/float64(len(x)) + n/float64(len(y)) + (n-float64(different/2))/n) / 3
}

func (t LocalTitleTarget) matchesScope(q LocalTitleMatch) bool {
	if t.Movie {
		return q.Year == "" || q.Year == t.Year
	}
	if q.Season < 0 || q.EndSeason < 0 || q.Season > t.Seasons || q.EndSeason > t.Seasons {
		return false
	}
	if q.Year == "" {
		return true
	}
	for _, date := range t.AirDates {
		if len(date) >= 4 && date[:4] == q.Year {
			return true
		}
	}
	return false
}

func catalogTitleInRelease(release, title string) bool {
	if title == "" {
		return false
	}
	for start := 0; start < len(release); {
		i := strings.Index(release[start:], title)
		if i < 0 {
			return false
		}
		end := start + i + len(title)
		if end == len(release) {
			return true
		}
		r, _ := utf8.DecodeRuneInString(release[end:])
		if !unicode.IsLetter(r) && !unicode.IsNumber(r) {
			return true
		}
		_, width := utf8.DecodeRuneInString(release[start+i:])
		start += i + width
	}
	return false
}

func (q LocalTitleMatch) bestChoiceMatches() bool {
	best := 0.95
	match := false
	for _, c := range q.Choices {
		title := c.Title
		if title == "" {
			title = c.OriginalName
		}
		if title == "" {
			title = c.Name
		}
		if !catalogTitleInRelease(q.Release, title) {
			continue
		}
		score := jaro(q.Name, title)
		if score <= 0.95 || score < best {
			continue
		}
		if score > best {
			best, match = score, false
		}
		match = match || (c.ID != "" && c.ID == q.Target.ID)
	}
	return match
}

func (q LocalTitleMatch) Decide() TitleDecision {
	t := q.Target
	if q.Name == "" || !t.matchesScope(q) {
		return TitleDecision{}
	}
	english := t.CatalogName
	for _, alias := range t.Aliases {
		if alias.Country == "US" && alias.Title != "" {
			english = alias.Title
			break
		}
	}
	for _, title := range []string{t.Original, t.Input, english} {
		if title != "" && (strings.Contains(q.Release, title) || strings.Contains(q.Description, title)) {
			return TitleDecision{Match: true}
		}
	}
	score := math.Max(jaro(q.Name, t.Original), jaro(q.Name, english))
	if score > 0.95 || score > 0.45 && q.Year != "" {
		return TitleDecision{Match: true}
	}
	if score <= 0.45 || english == "" {
		return TitleDecision{}
	}
	if q.Choices == nil {
		return TitleDecision{Lookup: english}
	}
	return TitleDecision{Match: q.bestChoiceMatches()}
}
