package mediameta

import (
	"errors"
	"strconv"
	"strings"
)

// ParseEpisodeDetails distinguishes a fixed episode or span from a comma-separated filename filter.
func ParseEpisodeDetails(value string) (int, *int, bool, error) {
	if value == "" {
		return 0, nil, false, nil
	}
	separator := "-"
	filter := false
	if strings.Contains(value, ",") {
		separator = ","
		filter = true
	}
	parts := strings.Split(value, separator)
	if len(parts) > 2 {
		return 0, nil, false, errors.New("invalid legacy episode details")
	}
	parse := func(text string) (int, error) {
		n, err := strconv.Atoi(text)
		if err != nil || n < 1 || n > 9999 {
			return 0, errors.New("invalid legacy episode details")
		}
		return n, nil
	}
	start, err := parse(parts[0])
	if err != nil {
		return 0, nil, false, err
	}
	var end *int
	if len(parts) == 2 {
		n, err := parse(parts[1])
		if err != nil || n < start {
			return 0, nil, false, errors.New("invalid legacy episode details range")
		}
		end = &n
	}
	return start, end, filter, nil
}
