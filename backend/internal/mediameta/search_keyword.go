package mediameta

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// SearchKeyword retains the type-stripped content for filename-style identification
// alongside the plain title used by interactive title searches.
type SearchKeyword struct {
	TV      bool   `json:"tv"`
	Content string `json:"content"`
	Title   string `json:"title"`
	Season  *int   `json:"season"`
	Episode *int   `json:"episode"`
	Year    string `json:"year"`
}

const (
	searchSpace      = `[\s\p{Z}\x0b\x1c-\x1f\x{85}]`
	seasonToken      = `第` + searchSpace + `*([0-9一二三四五六七八九十]+)` + searchSpace + `*季`
	episodeToken     = `第` + searchSpace + `*([0-9一二三四五六七八九十百零]+)` + searchSpace + `*集`
	keywordYearToken = `(?:` + searchSpace + `|\()+([\p{Nd}]{4})(?:` + searchSpace + `|\))*`
	hanDigit         = `[一二三四五六七八九]`
	hanTens          = hanDigit + `?十` + hanDigit + `?`
	hanHundreds      = hanDigit + `百(?:零` + hanDigit + `|` + hanTens + `)?`
)

var (
	searchType    = regexp.MustCompile(`(?:^|` + searchSpace + `+)(电影|电视剧|动漫)`)
	searchSeason  = regexp.MustCompile(seasonToken)
	searchEpisode = regexp.MustCompile(episodeToken)
	searchYear    = regexp.MustCompile(keywordYearToken)
	searchTokens  = regexp.MustCompile(seasonToken + "|" + episodeToken + "|" + keywordYearToken)
	decimalSpan   = regexp.MustCompile(`[0-9]+`)
	hanOrdinal    = regexp.MustCompile(`^(?:` + hanTens + `|` + hanHundreds + `|` + hanDigit + `千(?:零(?:` + hanTens + `|` + hanDigit + `)|` + hanHundreds + `)?)$`)
	shortHundreds = regexp.MustCompile(`^(?:[零一二三四五六七八九]{0,2}[十百千])*[零一二三四五六七八九]{0,2}百[零一二三四五六七八九]$`)
)

func keywordSpace(r rune) bool {
	return unicode.IsSpace(r) || r >= 0x1c && r <= 0x1f
}

func ParseSearchKeyword(input string) (SearchKeyword, error) {
	var parsed SearchKeyword
	content := searchType.ReplaceAllStringFunc(input, func(marker string) string {
		if !strings.HasSuffix(marker, "电影") {
			parsed.TV = true
		}
		return ""
	})
	parsed.Content = strings.TrimFunc(content, keywordSpace)
	for _, entry := range []struct {
		pattern *regexp.Regexp
		dest    **int
	}{{searchSeason, &parsed.Season}, {searchEpisode, &parsed.Episode}} {
		if match := entry.pattern.FindStringSubmatch(parsed.Content); match != nil {
			n, err := searchOrdinal(match[1])
			if err != nil {
				return SearchKeyword{}, err
			}
			*entry.dest = &n
			parsed.TV = true
		}
	}
	if parsed.Episode != nil && *parsed.Episode != 0 && (parsed.Season == nil || *parsed.Season == 0) {
		one := 1
		parsed.Season = &one
	}
	if match := searchYear.FindStringSubmatch(parsed.Content); match != nil {
		parsed.Year = match[1]
	}
	parsed.Title = strings.Join(strings.FieldsFunc(searchTokens.ReplaceAllString(parsed.Content, ""), keywordSpace), " ")
	if parsed.Title == "" {
		parsed.Title = parsed.Year
	}
	return parsed, nil
}

// ParseCatalogTitle applies the interactive numeral grammar to explicit season
// and episode tokens while retaining filename recognition for the rest of a title.
func ParseCatalogTitle(ctx context.Context, title string, options LabelOptions) (Metadata, error) {
	normalized := title
	var season, episode *int
	for _, part := range []struct {
		pattern *regexp.Regexp
		suffix  string
		large   **int
	}{{searchSeason, "季", &season}, {searchEpisode, "集", &episode}} {
		first := true
		normalized = part.pattern.ReplaceAllStringFunc(normalized, func(token string) string {
			match := part.pattern.FindStringSubmatch(token)
			n, err := searchOrdinal(match[1])
			if err != nil {
				return token
			}
			// Filename ranges are bounded. A single interactive ordinal can be
			// larger and still represents just one item in the result.
			if first && n > 10000 {
				*part.large = &n
			}
			first = false
			return "第" + strconv.Itoa(min(n, 10000)) + part.suffix
		})
	}
	meta, err := ParseWithOptions(ctx, normalized, "", options)
	if err != nil {
		return Metadata{}, err
	}
	if season != nil && meta.Episodes.Season != nil && *meta.Episodes.Season == 10000 && meta.Episodes.EndSeason == nil {
		meta.Episodes.Season = season
	}
	if episode != nil && meta.Episodes.Episode != nil && *meta.Episodes.Episode == 10000 && meta.Episodes.EndEpisode == nil {
		meta.Episodes.Episode = episode
	}
	if normalized != title {
		meta.Team, meta.Customization, err = MatchLabels(ctx, title, options)
	}
	return meta, err
}

// The interactive search grammar accepts Chinese digits, colloquial hundreds
// (二百五), Arabic runs inside Chinese ordinals (一百23), and explicit zero.
func searchOrdinal(raw string) (int, error) {
	invalid := errors.New("invalid search ordinal")
	if first := decimalSpan.FindStringIndex(raw); first != nil && first[0] == 0 {
		scale := 1
		switch raw[first[1]:] {
		case "":
		case "十":
			scale = 10
		case "百":
			scale = 100
		default:
			scale = 0
		}
		if scale != 0 {
			n, err := strconv.Atoi(raw[:first[1]])
			if err != nil || n > math.MaxInt/scale {
				return 0, invalid
			}
			return n * scale, nil
		}
	}
	// The smart-number grammar supplies the implicit one before a unit
	// immediately following the written Chinese zero (before Arabic expansion).
	raw = strings.ReplaceAll(strings.ReplaceAll(raw, "零十", "零一十"), "零百", "零一百")
	normalized := decimalSpan.ReplaceAllStringFunc(raw, func(span string) string {
		n, err := strconv.Atoi(span)
		if err != nil {
			return "?"
		}
		if n == 0 {
			return "零"
		}
		return ChineseSeasonNumber(n)
	})
	digits := map[rune]int{'零': 0, '一': 1, '二': 2, '三': 3, '四': 4, '五': 5, '六': 6, '七': 7, '八': 8, '九': 9}
	if !strings.ContainsAny(normalized, "十百千") {
		var arabic strings.Builder
		for _, r := range normalized {
			n, ok := digits[r]
			if !ok {
				return 0, invalid
			}
			arabic.WriteByte(byte('0' + n))
		}
		return strconv.Atoi(arabic.String())
	}
	if utf8.RuneCountInString(normalized) >= 3 && shortHundreds.MatchString(normalized) {
		normalized += "十"
	} else if !hanOrdinal.MatchString(normalized) {
		return 0, invalid
	}
	unit, total := 1, 0
	for i := len(normalized); i > 0; {
		r, size := utf8.DecodeLastRuneInString(normalized[:i])
		i -= size
		switch r {
		case '千':
			unit = 1000
		case '百':
			unit = 100
		case '十':
			unit = 10
		default:
			total += digits[r] * unit
			continue
		}
		if i == 0 {
			total += unit
		}
	}
	return total, nil
}

// SearchKeywordCommand reads a single UTF-8 keyword from the legacy client.
func SearchKeywordCommand(in io.Reader, out io.Writer) error {
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil {
		return err
	}
	if len(raw) > limit || !utf8.Valid(raw) {
		return errors.New("invalid search keyword")
	}
	parsed, err := ParseSearchKeyword(string(raw))
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(parsed)
}

// ChineseSeasonNumber renders a positive season number in the classic UI format.
func ChineseSeasonNumber(number int) string {
	if number <= 0 || number > 9999 {
		return strconv.Itoa(number)
	}
	digits := []string{"零", "一", "二", "三", "四", "五", "六", "七", "八", "九"}
	units := []string{"", "十", "百", "千"}
	parts := []string{}
	zero := false
	for place := 3; place >= 0; place-- {
		base := 1
		for i := 0; i < place; i++ {
			base *= 10
		}
		digit := (number / base) % 10
		if digit == 0 {
			zero = len(parts) > 0
			continue
		}
		if zero {
			parts = append(parts, "零")
			zero = false
		}
		if !(place == 1 && digit == 1 && len(parts) == 0) {
			parts = append(parts, digits[digit])
		}
		parts = append(parts, units[place])
	}
	return strings.Join(parts, "")
}
