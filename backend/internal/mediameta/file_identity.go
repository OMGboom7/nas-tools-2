package mediameta

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// FileIdentity contains only the fields a directory can contribute to a file.
// Old parsers return years and seasons as either strings or numbers. Keep their
// representation when inheriting a single value, including null and empty years.
type FileIdentity struct {
	CN     string `json:"cn_name"`
	EN     string `json:"en_name"`
	Kind   string `json:"type"`
	Year   any    `json:"year"`
	Season any    `json:"begin_season"`
}

func LookupName(cn, en string) string {
	if en != "" && (cn == "" || strings.ContainsFunc(cn, func(r rune) bool { return r != ' ' && (r < '一' || r > '鿿') })) {
		return en
	}
	return cn
}

func presentField(value any) bool {
	return value != nil && value != "" && value != 0 && value != json.Number("0")
}

func (f FileIdentity) NeedsDirectory() bool {
	return (f.CN == "" && f.EN == "") || !presentField(f.Year)
}

func largerSeason(first, second any) (any, error) {
	if !presentField(first) {
		return second, nil
	}
	if !presentField(second) {
		return first, nil
	}
	a, err := strconv.Atoi(fmt.Sprint(first))
	if err != nil {
		return nil, err
	}
	b, err := strconv.Atoi(fmt.Sprint(second))
	if err != nil {
		return nil, err
	}
	return max(a, b), nil
}

func (file FileIdentity) WithDirectories(parent, grand *FileIdentity) (FileIdentity, error) {
	if !file.NeedsDirectory() || parent == nil {
		return file, nil
	}
	dir := *parent
	var err error
	if dir.NeedsDirectory() && grand != nil {
		if dir.Kind != "电视剧" && grand.Kind != "" {
			dir.Kind = grand.Kind
		}
		if grand.CN != "" {
			dir.CN = grand.CN
		}
		if grand.EN != "" {
			dir.EN = grand.EN
		}
		if presentField(grand.Year) {
			dir.Year = grand.Year
		}
		dir.Season, err = largerSeason(dir.Season, grand.Season)
		if err != nil {
			return file, err
		}
	}
	if file.CN == "" && file.EN == "" {
		file.CN, file.EN = dir.CN, dir.EN
	}
	if !presentField(file.Year) {
		file.Year = dir.Year
	}
	if dir.Kind == "电视剧" {
		file.Kind = dir.Kind
	}
	if file.Kind == "电视剧" {
		file.Season, err = largerSeason(dir.Season, file.Season)
	}
	return file, err
}

func (f FileIdentity) CacheKey() string {
	name := LookupName(f.CN, f.EN)
	if name == "" || f.Kind == "" {
		return ""
	}
	field := func(v any) string {
		if v == nil {
			return "None"
		}
		return fmt.Sprint(v)
	}
	return fmt.Sprintf("[%s]%s-%s-%s", f.Kind, name, field(f.Year), field(f.Season))
}
