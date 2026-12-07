package mediameta

import (
	"regexp"
	"strings"
)

var (
	codecPunctuation = strings.NewReplacer(".", "", " ", "", "-", "")
	videoToken       = regexp.MustCompile(`(?i)(?:^|` + releaseDelimiter + `)([hx][ .]?26[45]|AVC|HEVC|AV1|VC[ .-]?1|MPEG[ .-]?[24]|Xvid|DivX)(?:$|` + releaseDelimiter + `)`)
	videoDepth       = regexp.MustCompile(`(?i)(?:^|` + releaseDelimiter + `)(10bit)(?:$|` + releaseDelimiter + `)`)

	// The original release classifier checks these two episode styles before
	// considering a normal season/episode marker, then checks square brackets.
	animeEpisodeStyle   = regexp.MustCompile(`(?i)【[+0-9XVPI-]+】\s*【|\s+-\s+[0-9v]{1,4}\s+`)
	regularEpisodeStyle = regexp.MustCompile(`(?i)S[0-9]{2}|\sS[0-9]{1,2}|EP?[0-9]{2,4}|\sEP?[0-9]{1,4}`)
	animeBracketStyle   = regexp.MustCompile(`(?i)\[[+0-9XVPI-]+\]\s*\[`)

	// The classic anime parser returns the first standalone video term, including
	// frame rate, profile, format and quality. Hyphens inside terms are literal.
	animeVideoTerm = regexp.MustCompile(`(?i)(?:^|[ ._&+,|()\[\]【】])` +
		`(23\.976fps|24fps|29\.97fps|30fps|60fps|120fps|8-?bit|10-?bits?|hi10p?|hi444p{0,2}|` +
		`h\.?26[45]|x264|x265|x\.264|avc|hevc2?|divx[56]?|xvid|avi|rmvb|wmv[39]?|hq|lq|hd|sd)` +
		`(?:$|[ ._&+,|()\[\]【】])`)
)

func animeRelease(title string) bool {
	return animeEpisodeStyle.MatchString(title) ||
		(!regularEpisodeStyle.MatchString(title) && animeBracketStyle.MatchString(title))
}

func releaseVideo(title string) (string, int) {
	start := len(title)
	label := ""
	if m := videoToken.FindStringSubmatchIndex(title); m != nil {
		label = strings.ToUpper(codecPunctuation.Replace(title[m[2]:m[3]]))
		start = m[2]
	}
	if m := videoDepth.FindStringSubmatchIndex(title); m != nil && (start < m[2] || partReleaseContext(title, m[2])) {
		label = strings.TrimSpace(label + " 10bit")
		start = min(start, m[2])
	}
	return label, start
}

// ClassicVideoCodec supplies the legacy search, recognition and filename fields.
// Native resource search can still display a codec from a compound anime tag.
func (m Metadata) ClassicVideoCodec() string {
	if m.animeVideoTerm != nil {
		return *m.animeVideoTerm
	}
	return m.VideoCodec
}
