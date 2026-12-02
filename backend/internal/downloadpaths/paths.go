// Package downloadpaths resolves the saved directory rules used when submitting
// classic downloads and locating the same files on the NAS.
package downloadpaths

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/diskusage"
)

type Rule struct {
	Type     string `json:"type"`
	Category string `json:"category"`
	Save     string `json:"save_path"`
	Local    string `json:"container_path"`
	Label    string `json:"label"`
}

type Request struct {
	Rules                                              []Rule
	Directory, Type, Category, Size, Folder, FirstFile string
	SkipSizeCheck                                      bool
}

type Plan struct {
	Directory string `json:"directory"`
	Container string `json:"container"`
	Label     string `json:"label"`
	History   string `json:"history"`
	Subtitles string `json:"subtitles"`
}

type Location struct {
	Path    string `json:"path"`
	Matched bool   `json:"matched"`
}

// Classic search results can store sizes with or without the trailing B.
// The old parser scaled GB/GiB but treated a bare G as an unscaled number.
func sizeBytes(raw string) float64 {
	s := strings.ToUpper(strings.ReplaceAll(strings.ReplaceAll(raw, " ", ""), ",", ""))
	scale := 1.0
	for i, unit := range []string{"K", "M", "G", "T", "P"} {
		if strings.Contains(s, unit+"B") || strings.Contains(s, unit+"IB") {
			scale = math.Pow(1024, float64(i+1))
			break
		}
	}
	number := strings.Trim(s, "KMGTPIB")
	n, err := strconv.ParseFloat(number, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 {
		return 0
	}
	return math.RoundToEven(n * scale)
}

func normalizedPath(path string) string {
	return filepath.FromSlash(strings.ReplaceAll(path, `\`, "/"))
}

func safeRelative(name string) bool {
	return filepath.IsLocal(name) && name != "." && !strings.ContainsAny(name, ":\x00") && filepath.Clean(name) == name
}

// Classic configuration is ordered. Only translate the initial directory;
// a repeated directory name inside a torrent must be left intact.
func Map(directory string, rules []Rule) Location {
	if directory == "" || len(rules) == 0 {
		return Location{}
	}
	path := filepath.Clean(directory)
	target := filepath.Clean(normalizedPath(directory))
	for _, rule := range rules {
		if rule.Save == "" {
			continue
		}
		// A remote Windows downloader may send backslashes to a POSIX host.
		base := filepath.Clean(normalizedPath(rule.Save))
		if filepath.IsAbs(base) != filepath.IsAbs(target) {
			continue
		}
		rel, err := filepath.Rel(base, target)
		if err != nil || rel != "." && !filepath.IsLocal(rel) {
			continue
		}
		root := rule.Local
		if root == "" {
			return Location{Path: path, Matched: true}
		}
		return Location{Path: filepath.Join(root, rel), Matched: true}
	}
	return Location{Path: path}
}

func Select(q Request) (Plan, error) {
	p := Plan{Directory: q.Directory, Container: q.Directory}
	if q.Directory == "" {
		size := sizeBytes(q.Size)
		for _, r := range q.Rules {
			if r.Type != "" && r.Type != q.Type || r.Category != "" && r.Category != q.Category || r.Save == "" && r.Label == "" {
				continue
			}
			path := r.Local
			if path == "" {
				path = r.Save
			}
			if !q.SkipSizeCheck && size > 0 && path != "" {
				// Remote-only paths have no local capacity to inspect.
				if _, err := os.Stat(path); err == nil {
					space, err := diskusage.Read(path)
					if err != nil {
						return Plan{}, err
					}
					if space.AvailableBytes < size {
						continue
					}
				}
			}
			p.Directory, p.Container, p.Label = r.Save, r.Local, r.Label
			break
		}
	}
	p.Subtitles = Map(p.Directory, q.Rules).Path
	if p.Subtitles == "" {
		return p, nil
	}
	name := q.Folder
	if name == "" {
		name = q.FirstFile
	}
	if name != "" {
		if !safeRelative(filepath.FromSlash(name)) || strings.ContainsRune(name, '\\') {
			return Plan{}, errors.New("invalid torrent layout")
		}
		p.History = filepath.Join(p.Subtitles, name)
		if q.Folder != "" {
			p.Subtitles = p.History
		}
	}
	return p, nil
}

func Command(op string, in io.Reader, out io.Writer) error {
	var q struct {
		Request
		Path        string
		Client, Tag string
		MatchPath   bool
		Tasks       []Task
	}
	r := &io.LimitedReader{R: in, N: 16 << 20}
	d := json.NewDecoder(r)
	if err := d.Decode(&q); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF || r.N == 0 {
		return errors.New("invalid directory request")
	}
	e := json.NewEncoder(out)
	switch op {
	case "plan":
		result, err := Select(q.Request)
		if err != nil {
			return err
		}
		return e.Encode(result)
	case "map":
		return e.Encode(Map(q.Path, q.Rules))
	case "completed":
		switch q.Client {
		case "qbittorrent", "transmission", "aria2":
			return e.Encode(completedTasks(q.Client, q.Tag, q.MatchPath, q.Rules, q.Tasks))
		default:
			return errors.New("unknown download client")
		}
	default:
		return errors.New("unknown download path operation")
	}
}
