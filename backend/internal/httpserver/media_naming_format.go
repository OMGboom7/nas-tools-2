package httpserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nikolalohinski/gonja/v2/builtins/methods/pystring"
)

var errLibraryFormat = errors.New("invalid or unsupported library naming format")

// Naming values such as season, year and TMDB ID are strings in the legacy
// format dictionary. Do not coerce them to numbers just because they are digits.
// String format rules: https://docs.python.org/3/library/string.html#formatspec
func renderLocalTemplate[V any](template string, values map[string]V, depth int) (string, error) {
	if len(template) > 16<<10 || !utf8.ValidString(template) || depth > 1 {
		return "", errLibraryFormat
	}
	var result strings.Builder
	for len(template) > 0 {
		index := strings.IndexAny(template, "{}")
		if index < 0 {
			result.WriteString(template)
			break
		}
		result.WriteString(template[:index])
		template = template[index:]
		if len(template) > 1 && template[0] == template[1] {
			result.WriteByte(template[0])
			template = template[2:]
		} else {
			if template[0] != '{' {
				return "", errLibraryFormat
			}
			level, end := 1, -1
			for index := 1; index < len(template); index++ {
				switch template[index] {
				case '{':
					level++
				case '}':
					level--
				}
				if level == 0 {
					end = index
					break
				}
				if level > 2 {
					return "", errLibraryFormat
				}
			}
			if end < 0 {
				return "", errLibraryFormat
			}
			field, spec, _ := strings.Cut(template[1:end], ":")
			name, conversion, converted := strings.Cut(field, "!")
			if converted && conversion != "s" && conversion != "r" && conversion != "a" {
				return "", errLibraryFormat
			}
			value, err := namingField(values, name)
			if err != nil {
				return "", err
			}

			if strings.ContainsAny(spec, "{}") {
				var err error
				spec, err = renderLocalTemplate(spec, values, depth+1)
				if err != nil {
					return "", err
				}
			}
			formatted, err := formatNamingValue(value, spec, conversion)
			if err != nil {
				return "", err
			}
			result.WriteString(formatted)
			template = template[end+1:]
		}
		if result.Len() > 4096 {
			return "", errLibraryFormat
		}
	}
	if result.Len() > 4096 {
		return "", errLibraryFormat
	}
	return result.String(), nil
}

// String subscripts are useful for first-letter library folders.
func namingField[V any](values map[string]V, name string) (any, error) {
	key, rest, indexed := strings.Cut(name, "[")
	item, ok := values[key]
	if !ok {
		return nil, errLibraryFormat
	}
	var value any = item
	if value == nil || value == "" {
		value = "\t"
	}
	for indexed {
		index, tail, closed := strings.Cut(rest, "]")
		str, ok := value.(string)
		if !closed || !ok || index == "" || strings.Trim(index, "0123456789") != "" {
			return nil, errLibraryFormat
		}
		n, err := strconv.Atoi(index)
		runes := []rune(str)
		if err != nil || n >= len(runes) {
			return nil, errLibraryFormat
		}
		value = string(runes[n])
		if tail == "" {
			break
		}
		rest, indexed = strings.CutPrefix(tail, "[")
		if !indexed {
			return nil, errLibraryFormat
		}
	}
	return value, nil
}

func quotedNamingText(value string, ascii bool) string {
	quote := '\''
	if strings.ContainsRune(value, quote) && !strings.ContainsRune(value, '"') {
		quote = '"'
	}
	var out strings.Builder
	out.WriteRune(quote)
	for _, r := range value {
		switch {
		case r == quote || r == '\\':
			out.WriteByte('\\')
			out.WriteRune(r)
		case r == '\t':
			out.WriteString(`\t`)
		case r == '\n':
			out.WriteString(`\n`)
		case r == '\r':
			out.WriteString(`\r`)
		case unicode.IsPrint(r) && (!ascii || r < 128):
			out.WriteRune(r)
		case r <= 255:
			fmt.Fprintf(&out, `\x%02x`, r)
		case r <= 65535:
			fmt.Fprintf(&out, `\u%04x`, r)
		default:
			fmt.Fprintf(&out, `\U%08x`, r)
		}
	}
	out.WriteRune(quote)
	return out.String()
}

// The classic caller preserves numeric rating, year and identifier types.
func formatNamingValue(value any, spec string, conversion string) (string, error) {
	if value == nil || value == "" {
		value = "\t"
	}
	n, ok := value.(json.Number)
	if !ok || conversion != "" || spec == "" {
		v := text(value)
		if !ok && (conversion == "r" || conversion == "a") {
			v = quotedNamingText(v, conversion == "a")
		}
		return formatLocalText(v, spec)
	}
	if len(spec) > 256 {
		return "", errLibraryFormat
	}
	f, err := pystring.NewFormatterSpecFromStr(spec)
	if err != nil || f.MinWidth > 4096 || f.Precision > 4096 {
		return "", errLibraryFormat
	}
	if i, err := n.Int64(); err == nil {
		return f.Format(i)
	}
	v, err := n.Float64()
	if err != nil {
		return "", errLibraryFormat
	}
	return f.Format(v)
}

func formatLocalText(value, spec string) (string, error) {
	if len(spec) > 256 || !utf8.ValidString(value) {
		return "", errLibraryFormat
	}
	chars := []rune(spec)
	fill, alignment := ' ', '<'
	fillSpecified := false
	if len(chars) >= 2 && strings.ContainsRune("<>^", chars[1]) {
		fill, alignment, chars = chars[0], chars[1], chars[2:]
		fillSpecified = true
	} else if len(chars) > 0 && strings.ContainsRune("<>^", chars[0]) {
		alignment, chars = chars[0], chars[1:]
	}
	// Python 3.10+ zero padding does not change string alignment.
	if len(chars) > 0 && chars[0] == '0' && !fillSpecified {
		fill = '0'
	}
	width, remaining, err := localFormatNumber(chars)
	if err != nil {
		return "", err
	}
	chars = remaining
	precision := -1
	if len(chars) > 0 && chars[0] == '.' {
		if len(chars) < 2 || chars[1] < '0' || chars[1] > '9' {
			return "", errLibraryFormat
		}
		precision, chars, err = localFormatNumber(chars[1:])
		if err != nil {
			return "", err
		}
	}
	if len(chars) > 1 || len(chars) == 1 && chars[0] != 's' {
		return "", errLibraryFormat
	}
	text := []rune(value)
	if precision >= 0 && precision < len(text) {
		text = text[:precision]
	}
	padding := width - len(text)
	if padding <= 0 {
		return string(text), nil
	}
	left := 0
	if alignment == '>' {
		left = padding
	} else if alignment == '^' {
		left = padding / 2
	}
	result := strings.Repeat(string(fill), left) + string(text) + strings.Repeat(string(fill), padding-left)
	if len(result) > 4096 {
		return "", errLibraryFormat
	}
	return result, nil
}

func localFormatNumber(chars []rune) (int, []rune, error) {
	index := 0
	for index < len(chars) && chars[index] >= '0' && chars[index] <= '9' {
		index++
	}
	if index == 0 {
		return 0, chars, nil
	}
	number, err := strconv.Atoi(string(chars[:index]))
	if err != nil || number > 4096 {
		return 0, nil, errLibraryFormat
	}
	return number, chars[index:], nil
}
