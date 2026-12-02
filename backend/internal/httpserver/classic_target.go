package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/diskusage"
	"github.com/0xforee/nas-tools/backend/internal/filetransfer"
	"github.com/0xforee/nas-tools/backend/internal/organization"
	"github.com/0xforee/nas-tools/backend/internal/systemconfig"
)

type classicTargetQuery struct {
	BeginEpisode                               int
	Action, Kind, Source, Root, Category, Mode string
	Categorized, HasSeason, HasEpisode         bool
	BluRay, Softlink, Manual, Remote           bool
	Size                                       int64
	Fields                                     map[string]any
}
type classicTarget struct {
	Directory       string `json:"directory"`
	File            string `json:"file"`
	DirectoryExists bool   `json:"directoryExists"`
	FileExists      bool   `json:"fileExists"`
}

// Compare whole path components. Ties keep the configured order.
func commonLibraryPath(source, target string) string {
	if filepath.IsAbs(source) != filepath.IsAbs(target) || !strings.EqualFold(filepath.VolumeName(source), filepath.VolumeName(target)) {
		return ""
	}
	p := filepath.Clean(target)
	for {
		rel, err := filepath.Rel(p, source)
		if err == nil && filepath.IsLocal(rel) {
			return p
		}
		parent := filepath.Dir(p)
		if parent == p || parent == "." {
			return ""
		}
		p = parent
	}
}

func classicLibraryRoot(media map[string]any, q classicTargetQuery) (string, error) {
	key := map[string]string{"movie": "movie_path", "tv": "tv_path", "anime": "anime_path", "unknown": "unknown_path"}[q.Kind]
	if key == "" {
		return "", organization.ErrPath
	}
	paths, err := mediaLibraryPaths(media, key)
	if err == nil && len(paths) == 0 && q.Kind == "anime" {
		paths, err = mediaLibraryPaths(media, "tv_path")
	}
	if err != nil || len(paths) == 0 {
		return "", err
	}
	if len(paths) == 1 {
		return paths[0], nil
	}
	if q.Source != "" {
		best, length := "", 0
		for _, p := range paths {
			common := commonLibraryPath(q.Source, p)
			if q.Kind == "unknown" {
				if common != "" && filepath.Dir(common) != common {
					return p, nil
				}
			} else if n := utf8.RuneCountInString(common); n > length {
				best, length = p, n
			}
		}
		if best != "" {
			return best, nil
		}
	}
	if q.Size > 0 {
		for _, p := range paths {
			space, err := diskusage.Read(p)
			if err == nil && space.AvailableBytes > float64(q.Size) {
				return p, nil
			}
		}
	}
	return paths[0], nil
}

var classicNamingKeys = strings.Fields("title en_title original_name rev_name original_title name year edition videoFormat releaseGroup customization effect videoCodec audioCodec tmdbid imdbid rating season episode episode_title season_episode part")

func classicNamingValues(media map[string]any, raw map[string]any) (map[string]any, error) {
	fields := make(map[string]any, len(classicNamingKeys)+4)
	for _, key := range classicNamingKeys {
		v := raw[key]
		switch n := v.(type) {
		case nil, string:
		case json.Number:
			value, err := n.Float64()
			if err != nil {
				return nil, errLibraryFormat
			}
			if value == 0 {
				v = nil
			}
		default:
			return nil, errLibraryFormat
		}
		fields[key] = v
	}
	for _, key := range []string{"title", "en_title", "original_name", "rev_name", "original_title", "name", "episode_title"} {
		name := text(fields[key])
		if key == "original_name" || key == "rev_name" {
			ext := filepath.Ext(name)
			if strings.Trim(strings.TrimSuffix(filepath.Base(name), ext), ".") != "" {
				name = strings.TrimSuffix(name, ext)
			}
		}
		fields[key] = localLibraryName(name, media)
	}
	year, _ := strconv.Atoi(text(fields["year"]))
	decade := year / 10 * 10
	fields["decade_short"] = fmt.Sprintf("%ds", decade)
	fields["decade_long"] = fmt.Sprintf("%d-%d", decade, decade+9)
	rating, err := strconv.ParseFloat(text(raw["rating"]), 64)
	if raw["rating"] != nil && raw["rating"] != "" && err != nil {
		return nil, errLibraryFormat
	}
	short := int(rating)
	if short != 0 {
		fields["rating_short"] = json.Number(strconv.Itoa(short))
	} else {
		fields["rating_short"] = nil
	}
	fields["rating_long"] = fmt.Sprintf("%d-%d", short, short+1)
	return fields, nil
}

// Optional translated titles use the same verified TMDB detail and season
// responses as the old callers. A missing title leaves the naming field empty.
func classicTranslatedTitles(ctx context.Context, snapshot map[string]any, q classicTargetQuery, fields map[string]any) {
	id := text(fields["tmdbid"])
	if !numericTMDBID(id) {
		return
	}
	n, _ := strconv.ParseInt(id, 10, 64)
	id = strconv.FormatInt(n, 10)
	tv := q.Kind != "movie"
	media := objectValue(snapshot["media"])
	template := localNamingTemplate(media, tv)
	if q.Action == "inventory-values" || q.Action == "directory" || q.Action == "lookup" && tv && !q.HasEpisode {
		i := strings.LastIndex(template, "/")
		if i >= 0 {
			template = template[:i]
		}
	}
	kind, field := "movie", "title"
	if tv {
		kind, field = "tv", "name"
	}
	if q.Action == "values" || libraryTemplateUsesField(template, "en_title") {
		detail, err := configuredTMDBDetail(ctx, snapshot, tmdbDetailQuery{ID: id, Kind: kind, Language: "en"})
		if err == nil {
			fields["en_title"] = localLibraryName(text(detail[field]), media)
		}
	}
	if !tv || q.BeginEpisode <= 0 || (q.Action != "values" && !libraryTemplateUsesField(template, "episode_title")) {
		return
	}
	season, err := strconv.Atoi(text(fields["season"]))
	if err != nil || season < 0 {
		return
	}
	detail, err := configuredTMDBDetail(ctx, snapshot, tmdbDetailQuery{ID: id, Kind: "tv", Season: &season})
	if err != nil {
		return
	}
	for _, item := range slice(detail["episodes"]) {
		episode := objectValue(item)
		if text(episode["episode_number"]) == strconv.Itoa(q.BeginEpisode) {
			fields["episode_title"] = localLibraryName(text(episode["name"]), media)
			return
		}
	}
}

// Each template component must render to a single name. Only separators
// supplied by the configured template may create additional directories.
func classicNames(media map[string]any, q classicTargetQuery, values map[string]any) ([]string, error) {
	tv := q.Kind != "movie"
	parts := strings.Split(localNamingTemplate(media, tv), "/")
	if len(parts) < 2 || tv && len(parts) < 3 {
		return nil, errLibraryFormat
	}
	for i, part := range parts {
		if i == len(parts)-1 && (q.Action == "directory" || q.Action == "lookup" && tv && !q.HasEpisode) {
			parts[i] = ""
			break
		}
		name, err := renderLocalDirectory(part, values)
		if err != nil || !filepath.IsLocal(name) || filepath.Base(name) != name || strings.ContainsAny(name, "\r\n") {
			return nil, errLibraryFormat
		}
		parts[i] = name
	}
	return parts, nil
}

func classicDirectoryExists(root, relative string) (bool, error) {
	p := root
	for _, part := range strings.Split(relative, string(filepath.Separator)) {
		p = filepath.Join(p, part)
		info, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !info.IsDir() {
			return false, organization.ErrPath
		}
	}
	return true, nil
}

func classicTargetLayout(ctx context.Context, q classicTargetQuery, names []string, favorite string) (classicTarget, error) {
	var target classicTarget
	if q.Root == "" || q.Categorized && q.Category != "" && (!filepath.IsLocal(q.Category) || filepath.Base(q.Category) != q.Category || strings.ContainsAny(q.Category, "\\/\x00\r\n") || q.Category == ".") {
		return target, organization.ErrPath
	}
	dir := filepath.Join(names[:len(names)-1]...)
	group := ""
	if q.Categorized {
		group = q.Category
	}
	directoryExists := classicDirectoryExists
	if q.Remote && q.Mode != "" {
		directoryExists = func(root, relative string) (bool, error) {
			_, exists, isDir, err := filetransfer.RemoteStat(ctx, q.Mode, filepath.Join(root, relative))
			if err == nil && exists && !isDir {
				return false, organization.ErrPath
			}
			return exists, err
		}
	}
	if q.Action == "lookup" && q.Kind == "movie" && q.Categorized {
		ok, err := directoryExists(q.Root, filepath.Join(favorite, dir))
		if err != nil {
			return target, err
		}
		if ok {
			group = favorite
		}
	}
	if q.Kind != "movie" && q.Action == "lookup" && !q.HasSeason {
		return target, nil
	}
	relative := filepath.Join(group, dir)
	exists, err := directoryExists(q.Root, relative)
	if err != nil {
		return target, err
	}
	target.Directory, target.DirectoryExists = filepath.Join(q.Root, relative), exists
	if q.Action == "directory" || q.Kind != "movie" && !q.HasEpisode {
		return target, nil
	}
	target.File = filepath.Join(target.Directory, names[len(names)-1])
	if q.Remote && q.Mode != "" {
		entries, err := filetransfer.RemoteEntries(ctx, q.Mode, target.Directory)
		if err != nil {
			return target, err
		}
		for _, ext := range localMediaExtensionOrder {
			file := target.File + ext
			if isDir, found := entries[filepath.Base(file)]; found {
				if isDir {
					return target, organization.ErrPath
				}
				target.File, target.FileExists = file, true
				break
			}
		}
		return target, nil
	}
	if exists {
		for _, ext := range localMediaExtensionOrder {
			file := target.File + ext
			entry, err := os.Lstat(file)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return target, err
			}
			if entry.Mode()&os.ModeSymlink != 0 {
				entry, err = os.Stat(file)
				if err != nil {
					return target, err
				}
			}
			if !entry.Mode().IsRegular() {
				return target, organization.ErrPath
			}
			target.File, target.FileExists = file, true
			break
		}
	}
	return target, nil
}

func ClassicTargetCommand(ctx context.Context, path string, in io.Reader, out io.Writer) error {
	r := &io.LimitedReader{R: in, N: 1 << 20}
	d := json.NewDecoder(r)
	d.UseNumber()
	d.DisallowUnknownFields()
	var q classicTargetQuery
	if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF || r.N == 0 {
		return organization.ErrState
	}
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	snapshot, err := config.NewStore(path).Snapshot()
	if err != nil {
		return err
	}
	media := objectValue(snapshot["media"])
	enc := json.NewEncoder(out)
	placement := q.Action == "placement"
	if placement {
		q.Action = "lookup"
	}
	switch q.Action {
	case "root":
		p, err := classicLibraryRoot(media, q)
		if err != nil {
			return err
		}
		return enc.Encode(p)
	case "contains":
		for _, key := range []string{"movie_path", "tv_path", "anime_path", "unknown_path"} {
			paths, err := mediaLibraryPaths(media, key)
			if err != nil {
				return err
			}
			for _, root := range paths {
				rel, err := filepath.Rel(root, q.Source)
				if err == nil && filepath.IsLocal(rel) {
					return enc.Encode(true)
				}
			}
		}
		return enc.Encode(false)
	case "inventory-values", "values", "names", "directory", "lookup":
	default:
		return organization.ErrState
	}
	if q.Kind != "movie" && q.Kind != "tv" && q.Kind != "anime" {
		return organization.ErrState
	}
	values, err := classicNamingValues(media, q.Fields)
	if err != nil {
		return err
	}
	classicTranslatedTitles(ctx, snapshot, q, values)
	if err := ctx.Err(); err != nil {
		return err
	}
	if q.Action == "inventory-values" || q.Action == "values" {
		for k, v := range values {
			if v == nil || v == "" {
				values[k] = "\t"
			}
		}
		return enc.Encode(values)
	}
	names, err := classicNames(media, q, values)
	if err != nil {
		return err
	}
	if q.Action == "names" {
		i := len(names) - 1
		if q.Kind != "movie" {
			i--
		}
		return enc.Encode(append([]string{filepath.Join(names[:i]...)}, names[i:]...))
	}
	favorite := "精选"
	if q.Action == "lookup" && q.Kind == "movie" && q.Categorized {
		settings, err := systemconfig.Open((config.Application{Path: path}).UserDatabasePath())
		if err != nil {
			return err
		}
		defer settings.Close()
		favorite, err = (subscriptionService{systemConfig: settings}).favoriteDirectory(ctx)
		if err != nil {
			return err
		}
	}
	target, err := classicTargetLayout(ctx, q, names, favorite)
	if err != nil {
		return err
	}
	if placement {
		plan, err := classicPlacement(ctx, target, q, truthy(media["filesize_cover"]))
		if err != nil {
			return err
		}
		return enc.Encode(plan)
	}
	return enc.Encode(target)
}
