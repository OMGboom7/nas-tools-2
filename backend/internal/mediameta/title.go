package mediameta

import (
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/0xforee/nas-tools/backend/internal/chinesetext"
)

var (
	alsoKnownAs       = regexp.MustCompile(`(?i)\s+AKA\s+`)
	releaseDatePrefix = regexp.MustCompile(`^((?:19|20)[0-9]{2} [0-9]{1,2} [0-9]{1,2}) +`)
	bracketSymbols    = strings.NewReplacer("【", "[", "】", "]", "／", "/")
	// A title can occupy several adjacent brackets. The first episode, year
	// or quality bracket ends that sequence, even if more aliases follow later.
	releaseDetails = regexp.MustCompile(`(?i)\[\s*(?:(?:TV\s+)?[0-9]{1,4}(?:\s*-\s*[0-9]{1,4})?(?:v[0-9]+)?(?:\s+fin)?\s*\]|[0-9]{3,4}(?:[pi]|x[0-9])|[248]k\b|(?:bd-?rip|blu-?ray|web(?:-?dl|rip)|hevc|avc|[hx]\.?26[45])\b)`)
	titleField     = regexp.MustCompile(`[^\[\]]+`)
	titlePromotion = regexp.MustCompile(`^(?:[★☆\s]*(?:[0-9]{1,2}月)?新番[★☆\s]*|(?:[0-9]{2,4}年)?[日美国國韩韓港台][剧劇漫]|国漫连载)$`)
	titleSeason    = regexp.MustCompile(`(?i)第\s*[0-9零〇一二两三四五六七八九十百千]+\s*季|\b(?:S[0-9]{1,2}|Season\s+[0-9]{1,2})\b`)
)

func releaseTitle(raw, fallback string, anime bool, year string) (string, error) {
	title := fallback
	normalized := bracketSymbols.Replace(strings.TrimSpace(raw))
	if strings.HasPrefix(normalized, "[") && (anime || strings.Contains(normalized, "/")) {
		if candidate := bracketedReleaseTitle(normalized, fallback); candidate != "" {
			title = candidate
		}
	}
	if match := alsoKnownAs.FindStringIndex(title); match != nil {
		title = title[:match[0]]
	}
	if year != "" {
		if m := releaseDatePrefix.FindStringSubmatch(title); m != nil {
			if _, err := time.Parse("2006 1 2", m[1]); err == nil {
				title = title[len(m[0]):]
			}
		}
	}
	if anime && strings.ContainsFunc(title, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
		return chinesetext.Simplified(title)
	}
	return title, nil
}

func bracketedReleaseTitle(input, fallback string) string {
	end := len(input)
	for _, pattern := range []*regexp.Regexp{releaseDetails, animeEpisodePattern} {
		if span := pattern.FindStringIndex(input); span != nil {
			end = min(end, span[0])
		}
	}
	if end == len(input) {
		return ""
	}
	// In bilingual releases, the last title bracket or slash-separated alias
	// is the lookup name. Season markers can appear between the two languages.
	title := ""
	for _, span := range titleField.FindAllStringIndex(input[:end], -1) {
		field := strings.TrimSpace(input[span[0]:span[1]])
		if field == "" || titlePromotion.MatchString(field) {
			continue
		}
		field = strings.TrimRight(field, "/ ")
		if slash := strings.LastIndexByte(field, '/'); slash >= 0 {
			field = strings.TrimSpace(field[slash+1:])
		}
		field = strings.Join(strings.Fields(titleSeason.ReplaceAllString(field, " ")), " ")
		if field == "" {
			continue
		}
		// Unbracketed text after the group is the title. Later brackets usually
		// identify the distributor or subtitles. Keep the existing metadata cut
		// when this field also contains a year, resolution or release label.
		if span[0] > 0 && input[span[0]-1] != '[' {
			plain := strings.TrimSpace(nameSpaces.ReplaceAllString(field, " "))
			if fallback != "" && strings.HasPrefix(plain, fallback+" ") {
				tail := strings.TrimSpace(strings.TrimPrefix(plain, fallback))
				if yearToken.MatchString(tail) || resolutionToken.MatchString(tail) || sourceToken.MatchString(tail) {
					return fallback
				}
			}
			return field
		}
		title = field
	}
	return title
}
