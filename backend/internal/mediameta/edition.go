package mediameta

import (
	"regexp"
	"slices"
	"strings"
)

// ReleaseEdition holds the two fields used by classic filters and filenames.
type ReleaseEdition struct{ Source, Effect string }

func (e ReleaseEdition) String() string {
	return strings.TrimSpace(e.Source + " " + e.Effect)
}

func (m Metadata) ClassicEdition() ReleaseEdition {
	if m.animeStyle {
		// The anime parser only populated audio, video and resolution.
		return ReleaseEdition{}
	}
	source := m.classicSource
	if source == "" {
		source = m.Source
	}
	effect := m.Effect
	if strings.Contains(effect, "+") {
		// HDR10 and HDR10+ shared one tag in classic output. Keep its first
		// occurrence in the original release (last in the displayed order).
		tags := strings.Fields(strings.ReplaceAll(effect, "+", ""))
		seen := make(map[string]bool)
		for i := len(tags) - 1; i >= 0; i-- {
			if seen[tags[i]] {
				tags[i] = ""
			} else {
				seen[tags[i]] = true
			}
		}
		effect = strings.Join(slices.DeleteFunc(tags, func(tag string) bool { return tag == "" }), " ")
	}
	return ReleaseEdition{Source: source, Effect: effect}
}

func (m Metadata) PartLabel() string {
	if m.partLabel != "" {
		return m.partLabel
	}
	return m.Part
}

var sourceSeparators = strings.NewReplacer("-", "", " ", "", ".", "", "_", "")

func releaseSource(raw, title, subtitle string) (string, string) {
	native, classic := raw, raw
	switch strings.ToUpper(sourceSeparators.Replace(raw)) {
	case "WEB":
		native = "WEB-DL"
	case "WEBDL":
		native, classic = "WEB-DL", "WEB-DL"
	case "BLURAY":
		native = "BluRay"
		if len(raw) != len("BluRay") {
			classic = native
		}
		if strings.Contains(strings.ToUpper(subtitle), "DIY") || strings.Contains(strings.ToUpper(title), "-DIY@") {
			native += " DIY"
			classic += " DIY"
		}
	}
	return native, classic
}

// Search candidate tokens without consuming their trailing separator so adjacent
// labels (UHD.DoVi) are both seen. The old parser reversed the encounter order.
var effectCandidate = regexp.MustCompile(`[^\s.()\[\]+【】/～;&|#_「」~-]+`)
var effectLabel = regexp.MustCompile(`(?i)^(?:REMUX|UHD|SDR|HDR[0-9]*|DOLBY|DOVI|DV|3D|REPACK)$`)

func releaseEffects(title string) (string, int) {
	first := len(title)
	var effects []string
	seen := make(map[string]bool)
	for _, m := range effectCandidate.FindAllStringIndex(title, -1) {
		label := title[m[0]:m[1]]
		if !effectLabel.MatchString(label) {
			continue
		}
		if strings.HasPrefix(strings.ToUpper(label), "HDR") && m[1] < len(title) && title[m[1]] == '+' {
			label += "+"
		}
		if seen[label] {
			continue
		}
		if len(effects) == 0 {
			first = m[0]
		}
		effects = append(effects, label)
		seen[label] = true
	}
	slices.Reverse(effects)
	return strings.Join(effects, " "), first
}
