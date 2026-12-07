package mediameta

import (
	"regexp"
	"strings"
)

// Match release-name token boundaries. Characters in a release group's name
// (for example the pound sign) don't separate that name into codec tokens.
const releaseDelimiter = `[\s.()\[\]+【】/～;&|#_「」~-]`
const audioChannels = `[1-9][0-9]?\.[0-9](?:\.[0-9])?`

var (
	audioFormat = regexp.MustCompile(`(?i)(?:^|` + releaseDelimiter + `)` +
		`(DTS(?:[ ._-]?HD(?:[ ._-]?MA)?)?|Atmos[ ._-]+TrueHD|TrueHD[ ._-]+Atmos|TrueHD|Atmos|E-?AC-?3|AC-?3|DDP|DD|LPCM|AAC|FLAC)` +
		`(?:[ ._+-]*(` + audioChannels + `|[0-9][⁰¹²³⁴⁵⁶⁷⁸⁹]+)(?:ch)?)?` +
		`(?:[ ._-]+(Atmos))?(?:$|` + releaseDelimiter + `)`)
	bracketedChannels   = regexp.MustCompile(`(?i)[\[【](` + audioChannels + `)(?:ch)?[\]】]`)
	audioLabelSeparator = regexp.MustCompile(`[ ._-]+`)
)

func releaseAudio(title string) (string, int) {
	if match := audioFormat.FindStringSubmatchIndex(title); match != nil {
		label := title[match[2]:match[3]]
		parts := audioLabelSeparator.Split(label, -1)
		if strings.EqualFold(parts[0], "DTS") && len(parts) > 1 {
			label = parts[0] + "-" + strings.Join(parts[1:], " ")
		} else if strings.EqualFold(parts[0], "Atmos") || strings.EqualFold(parts[0], "TrueHD") {
			label = strings.Join(parts, " ")
		}
		for _, i := range []int{4, 6} {
			if match[i] >= 0 {
				label += " " + title[match[i]:match[i+1]]
			}
		}
		return label, match[2]
	}
	// A bracketed layout can be the only audio tag after the year or quality.
	matches := bracketedChannels.FindAllStringSubmatchIndex(title, -1)
	if len(matches) > 0 {
		contextEnd := partContextEnd(title)
		for _, match := range matches {
			if contextEnd >= 0 && match[2] >= contextEnd {
				return title[match[2]:match[3]], match[0]
			}
		}
	}
	return "", len(title)
}
