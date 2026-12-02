// Package removalrule evaluates the original standalone automatic removal tasks.
package removalrule

import (
	"encoding/json"
	"errors"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/regexcompat"
	"github.com/dlclark/regexp2"
)

type Torrent struct {
	ID                         string   `json:"id"`
	Name                       string   `json:"name"`
	Site                       string   `json:"site"`
	Size                       int64    `json:"size"`
	Auxiliary                  bool     `json:"-"`
	State, Directory, Category string   `json:"-"`
	Added, Done                int64    `json:"-"`
	Ratio, Uploaded            float64  `json:"-"`
	Tags, Trackers, Errors     []string `json:"-"`
}

type Criteria struct {
	Ratio      float64  `json:"ratio"`
	Hours      int64    `json:"seeding_time"`
	Speed      int64    `json:"upload_avs"`
	Size       []int64  `json:"size"`
	Tags       []string `json:"tags"`
	Path       string   `json:"savepath_key"`
	Tracker    string   `json:"tracker_key"`
	QBStates   []string `json:"qb_state"`
	Categories []string `json:"qb_category"`
	TRStates   []string `json:"tr_state"`
	Error      string   `json:"tr_error_key"`
}
type Rule struct {
	Criteria
	path, tracker, trError *regexp2.Regexp
}

func Compile(config map[string]any) (Rule, error) {
	var r Rule
	raw, err := json.Marshal(config)
	if err != nil {
		return r, err
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if len(config) == 0 || dec.Decode(&r.Criteria) != nil || r.Ratio < 0 || r.Hours < 0 || r.Speed < 0 || len(r.Size) != 0 && (len(r.Size) != 2 || r.Size[0] < 0 || r.Size[1] < r.Size[0] || r.Size[1] > math.MaxInt64>>30) {
		return r, errors.New("无效删种条件")
	}
	for _, p := range []struct {
		src string
		dst **regexp2.Regexp
	}{{r.Path, &r.path}, {r.Tracker, &r.tracker}, {r.Error, &r.trError}} {
		if p.src != "" {
			*p.dst, err = regexcompat.Compile(p.src, regexp2.IgnoreCase)
			if err != nil {
				return r, err
			}
		}
	}
	return r, nil
}

func matches(re *regexp2.Regexp, values []string) (bool, error) {
	if re == nil {
		return true, nil
	}
	for _, v := range values {
		ok, err := re.MatchString(v)
		if err != nil || ok {
			return ok, err
		}
	}
	return false, nil
}

func (r Rule) Select(all []Torrent, kind string, only, same bool, now time.Time) ([]Torrent, error) {
	type pair struct {
		name string
		size int64
	}
	type candidate struct {
		t      Torrent
		direct bool
	}
	selected := map[pair]bool{}
	tags := slices.Clone(r.Tags)
	if only {
		tags = append(tags, "NASTOOL")
	}
	pool := []candidate{}
	for _, t := range all {
		if len(tags) > 0 && !hasAll(t.Tags, tags) || kind == "transmission" && len(r.TRStates) > 0 && !slices.Contains(r.TRStates, t.State) {
			continue
		}
		// qB 5 renamed its two paused states.
		state := t.State
		if state == "stoppedUP" {
			state = "pausedUP"
		} else if state == "stoppedDL" {
			state = "pausedDL"
		}
		direct := !(kind == "qbittorrent" && (len(r.QBStates) > 0 && !slices.Contains(r.QBStates, state) && !slices.Contains(r.QBStates, t.State) || len(r.Categories) > 0 && !slices.Contains(r.Categories, t.Category)))
		done := t.Done
		if done <= 0 {
			done = t.Added
		}
		age := now.Unix() - done
		if r.Ratio != 0 && t.Ratio <= r.Ratio || r.Hours != 0 && float64(age) <= float64(r.Hours)*3600 || len(r.Size) == 2 && (t.Size <= r.Size[0]<<30 || t.Size >= r.Size[1]<<30) {
			direct = false
		}
		if r.Speed != 0 {
			up := t.Uploaded
			if kind == "transmission" {
				up = t.Ratio * float64(t.Size)
			}
			if age < 0 || up < 0 || age > 0 && up/float64(age) >= float64(r.Speed)*1024 {
				direct = false
			}
		}
		if direct {
			for _, p := range []struct {
				re     *regexp2.Regexp
				values []string
			}{{r.path, []string{t.Directory}}, {r.tracker, t.Trackers}, {r.trError, t.Errors}} {
				ok, err := matches(p.re, p.values)
				if err != nil {
					return nil, err
				}
				if !ok {
					direct = false
					break
				}
			}
		}
		if direct {
			selected[pair{t.Name, t.Size}] = true
		}
		pool = append(pool, candidate{t, direct})
	}
	result := []Torrent{}
	for _, v := range pool {
		if v.direct || same && selected[pair{v.t.Name, v.t.Size}] {
			v.t.Auxiliary = !v.direct
			result = append(result, v.t)
		}
	}
	sort.SliceStable(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result, nil
}

func hasAll(tags, required []string) bool {
	for _, tag := range required {
		if tag != "" && !slices.Contains(tags, tag) {
			return false
		}
	}
	return true
}
