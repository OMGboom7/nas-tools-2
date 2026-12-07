package mediameta

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

type Metadata struct {
	Title, Year                                        string
	Resolution, Source, VideoCodec, AudioCodec, Effect string
	Episodes                                           EpisodeInfo
	Team, Customization                                string
	Part                                               string
}

var (
	leadingGroup    = regexp.MustCompile(`^\s*(?:\[[^\]]+\]|【[^】]+】)\s*`)
	mediaExtension  = regexp.MustCompile(`(?i)\.(?:mkv|mp4|avi|mov|wmv|ts|m2ts|iso|rmvb|flv|webm)$`)
	yearToken       = regexp.MustCompile(`(?:^|[ ._\[(])((?:19|20)[0-9]{2})(?:-(?:19|20)[0-9]{2})?`)
	resolutionToken = regexp.MustCompile(`(?i)(?:\[|【)(4k|1080)(?:\]|】)|(?:^|[^a-z0-9])([0-9]{3,4}x[0-9]{3,4}[pi]?|[0-9]{3,4}[pi]|[248]k)(?:[^a-z0-9]|$)`)
	sourceToken     = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(BluRay|Blu-Ray|WEB[ ._-]?DL|WEBRip|HDTV|UHDTV|HDDVD|DVDRip|BDRip|HDRip|WEB|BD)(?:[^a-z0-9]|$)`)
	videoToken      = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])([hx][ .]?26[45]|AVC|HEVC|AV1|VC[ .]?1|MPEG[ .]?[24]|Xvid|DivX)(?:[^a-z0-9]|$)`)
	audioToken      = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(DTS[ ._-]?HD[ ._-]?MA|DTS[ ._-]?HD|TrueHD|Atmos|DTS|AC3|DDP|DD|LPCM|AAC|FLAC)(?:[^a-z0-9]|$)`)
	effectToken     = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(REMUX|UHD|SDR|HDR10\+?|HDR|DOVI|DV|3D|REPACK)(?:[^a-z0-9]|$)`)
	nameSeasonToken = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:S[0-9]{1,2}(?:E|[^a-z0-9]|$)|EP?[0-9]{1,4}(?:[^a-z0-9]|$)|Season\s+[0-9]{1,2}\b)|(?:第|全|共)\s*[0-9零〇一二两三四五六七八九十百千]+(?:\s*-\s*[0-9零〇一二两三四五六七八九十百千]+)?\s*[季集话話期]|[0-9零〇一二两三四五六七八九十百千]+\s*集\s*全`)
	nameSpaces      = regexp.MustCompile(`[ ._]+`)
)

// Parse extracts offline metadata after custom-word processing. It deliberately
// does not fabricate TMDB identities or categories from an unverified title.
func Parse(title, subtitle string) (Metadata, error) {
	return ParseWithOptions(context.Background(), title, subtitle, LabelOptions{})
}

func ParseWithOptions(ctx context.Context, title, subtitle string, options LabelOptions) (Metadata, error) {
	return ParseWithOptionsAndPart(ctx, title, subtitle, options, nil)
}

func ParseWithOptionsAndPart(ctx context.Context, title, subtitle string, options LabelOptions, selectedPart *string) (Metadata, error) {
	if len(title) > 64<<10 || len(subtitle) > 64<<10 || !utf8.ValidString(title) || !utf8.ValidString(subtitle) {
		return Metadata{}, errors.New("invalid release title")
	}
	part, _, err := scanReleaseParts(title, false, selectedPart != nil)
	if err != nil {
		return Metadata{}, err
	}
	if part == "" {
		part, _, err = scanReleaseParts(subtitle, partReleaseContext(title, len(title)), selectedPart != nil)
		if err != nil {
			return Metadata{}, err
		}
	}
	if selectedPart != nil {
		part, err = NormalizePart(*selectedPart)
		if err != nil {
			return Metadata{}, err
		}
	}
	episodes, err := episodesWithPartPolicy(title, subtitle, selectedPart != nil)
	if err != nil {
		return Metadata{}, err
	}
	metadata := Metadata{Episodes: episodes, Part: part}
	metadata.Team, metadata.Customization, err = MatchLabels(ctx, title, options)
	if err != nil {
		return Metadata{}, err
	}
	filename := leadingGroup.ReplaceAllString(strings.TrimSpace(title), "")
	clean := mediaExtension.ReplaceAllString(filename, "")
	resolution, cutoff := releaseResolution(clean)
	metadata.Resolution = resolution
	for _, field := range []struct {
		pattern *regexp.Regexp
		target  *string
	}{
		{sourceToken, &metadata.Source}, {videoToken, &metadata.VideoCodec}, {audioToken, &metadata.AudioCodec},
	} {
		if match := field.pattern.FindStringSubmatchIndex(clean); match != nil {
			*field.target = clean[match[2]:match[3]]
			if match[2] > 0 && match[2] < cutoff {
				cutoff = match[2]
			}
		}
	}
	var yearMatch []int
	for _, match := range yearToken.FindAllStringSubmatchIndex(clean, -1) {
		if match[2] > 0 && match[2] < cutoff && (match[1] == len(clean) || strings.ContainsRune(" ._])", rune(clean[match[1]]))) {
			yearMatch = match
		}
	}
	if yearMatch != nil {
		metadata.Year = clean[yearMatch[2]:yearMatch[3]]
		cutoff = yearMatch[2]
	}
	// Presentation tags such as 3D can precede the release year.
	if match := effectToken.FindStringSubmatchIndex(clean); match != nil {
		metadata.Effect = clean[match[2]:match[3]]
		if match[2] > 0 && match[2] < cutoff {
			cutoff = match[2]
		}
	}
	if match := nameSeasonToken.FindStringIndex(clean); match != nil && match[0] < cutoff {
		cutoff = match[0]
	}
	if match := animeEpisodePattern.FindStringIndex(clean); match != nil && match[0] < cutoff {
		cutoff = match[0]
	}
	for _, pattern := range []*regexp.Regexp{chainedEpisodePattern, englishEpisodePattern, bracketEpisodePattern, hashEpisodePattern} {
		if match := pattern.FindStringIndex(clean); match != nil && match[0] < cutoff {
			cutoff = match[0]
		}
	}
	if start, _ := filenameEpisode(filename); start >= 0 && start < cutoff {
		cutoff = start
	}
	metadata.Title = strings.Trim(nameSpaces.ReplaceAllString(clean[:cutoff], " "), " \t\r\n()[]【】-–")
	switch strings.ToUpper(strings.NewReplacer("-", "", " ", "", ".", "", "_", "").Replace(metadata.Source)) {
	case "WEB", "WEBDL":
		metadata.Source = "WEB-DL"
	case "BLURAY":
		metadata.Source = "BluRay"
	}
	return metadata, nil
}

// Bracketed release labels and pixel dimensions use the image height.
func releaseResolution(title string) (string, int) {
	match := resolutionToken.FindStringSubmatchIndex(title)
	if match == nil {
		return "", len(title)
	}
	start, end := match[4], match[5]
	if match[2] >= 0 {
		raw := strings.ToLower(title[match[2]:match[3]])
		if raw == "4k" {
			raw = "2160"
		}
		return raw + "p", match[0]
	}
	value := strings.ToLower(title[start:end])
	if _, height, ok := strings.Cut(value, "x"); ok {
		value = height
		if !strings.HasSuffix(value, "p") && !strings.HasSuffix(value, "i") {
			value += "p"
		}
	}
	if start == 0 {
		return value, len(title)
	}
	return value, start
}

// TitleNames splits a parsed bilingual release name for classic title comparisons.
func TitleNames(title string) (string, string) {
	var cn, en []string
	lastChinese := false
	for _, token := range strings.Fields(title) {
		if strings.IndexFunc(token, unicode.IsLetter) >= 0 {
			lastChinese = strings.IndexFunc(token, func(ch rune) bool { return unicode.Is(unicode.Han, ch) }) >= 0
		}
		if lastChinese {
			cn = append(cn, token)
		} else {
			en = append(en, token)
		}
	}
	return strings.Join(cn, " "), cases.Title(language.Und).String(strings.Join(en, " "))
}
