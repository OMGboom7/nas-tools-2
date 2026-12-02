package organization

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

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/downloadhistory"
	"github.com/0xforee/nas-tools/backend/internal/mediameta"
	"github.com/0xforee/nas-tools/backend/internal/transfercache"
)

type intakeRequest struct {
	UseDownloadHistory bool     `json:"useDownloadHistory,omitempty"`
	Cleanup            bool     `json:"cleanup,omitempty"`
	Path               string   `json:"path"`
	Files              []string `json:"files"`
	Monitor            bool     `json:"monitor"`
	Minimum            string   `json:"minimum"`
	Episode            struct {
		Format  string  `json:"format"`
		Details string  `json:"details"`
		Part    *string `json:"part"`
		Offset  int     `json:"offset"`
	} `json:"episode"`
}
type intakeEpisode struct {
	Start int     `json:"start"`
	End   *int    `json:"end"`
	Part  *string `json:"part"`
}
type intakeResult struct {
	DownloadIdentity *downloadhistory.Identity `json:"downloadIdentity,omitempty"`
	Cleanup          *cleanupPlan              `json:"cleanup,omitempty"`
	CleanupSkipped   bool                      `json:"cleanupSkipped,omitempty"`
	Success          bool                      `json:"success"`
	Message          string                    `json:"message,omitempty"`
	Files            []string                  `json:"files"`
	Discs            map[string]bool           `json:"discs"`
	Episodes         map[string]intakeEpisode  `json:"episodes"`
}

func MinimumMediaMB(media map[string]any) (int64, error) {
	v, ok := media["min_filesize"]
	if !ok {
		return 150, nil
	}
	n, err := strconv.ParseInt(fmt.Sprint(v), 10, 64)
	if err != nil || n < 0 || n > 1000000 {
		return 0, errors.New("媒体最小文件大小设置无效")
	}
	return n, nil
}

func indexPresent(dir string) bool {
	bdmv, err := os.Lstat(filepath.Join(dir, "BDMV"))
	if err != nil || !bdmv.IsDir() {
		return false
	}
	index, err := os.Lstat(filepath.Join(dir, "BDMV", "index.bdmv"))
	return err == nil && index.Mode().IsRegular()
}

// A library containing unrelated titles must never be transferred as a single
// disc. Group numbered volumes only when there are no other visible directories
// or loose media files in the selection.
func volumeSet(dir string, entries []os.DirEntry) bool {
	found := false
	for _, e := range entries {
		if ignoredSyncPath(e.Name(), false) {
			continue
		}
		if e.IsDir() {
			if !discVolumeName.MatchString(e.Name()) || !indexPresent(filepath.Join(dir, e.Name())) {
				return false
			}
			found = true
		} else if FileKind(e.Name()) == "media" || e.Type()&os.ModeSymlink != 0 {
			return false
		}
	}
	return found
}

func discLocation(path string, info os.FileInfo) (string, error) {
	path = filepath.Clean(path)
	if !info.IsDir() {
		ext := strings.ToLower(filepath.Ext(path))
		if !info.Mode().IsRegular() || (ext != ".ts" && ext != ".m2ts") {
			return "", nil
		}
		stream := filepath.Dir(path)
		if filepath.Base(stream) != "STREAM" {
			return "", nil
		}
		candidate := filepath.Dir(filepath.Dir(stream))
		if filepath.Base(filepath.Dir(stream)) == "BDMV" && indexPresent(candidate) {
			return candidate, nil
		}
		return "", nil
	}
	if indexPresent(path) {
		return path, nil
	}
	candidate := ""
	switch filepath.Base(path) {
	case "BDMV":
		candidate = filepath.Dir(path)
	case "STREAM":
		if filepath.Base(filepath.Dir(path)) == "BDMV" {
			candidate = filepath.Dir(filepath.Dir(path))
		}
	}
	if candidate != "" && indexPresent(candidate) {
		return candidate, nil
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return "", err
	}
	if volumeSet(path, entries) {
		return path, nil
	}
	return "", nil
}

type intakeSelector struct {
	q          intakeRequest
	result     intakeResult
	template   *mediameta.FilenameEpisodeFormat
	start      int
	end        *int
	filter     bool
	minimum    int64
	rules      SyncRules
	candidates int
}

// Include only the first episode of a filename in range filtering, before
// applying the offset. Explicit selections bypass directory discovery filters.
func (s *intakeSelector) add(ctx context.Context, path string, disc, scan bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	first, last := s.start, s.end
	if s.template != nil {
		n, end, err := s.template.MatchEpisodes(ctx, filepath.Base(path))
		if errors.Is(err, mediameta.ErrEpisodeTemplateNoMatch) {
			if scan {
				return nil
			}
		} else if err != nil {
			return err
		}
		if scan && n == 0 {
			return nil
		}
		if scan && first != 0 && (n < first || last != nil && n > *last || last == nil && n != first) {
			return nil
		}
		if first == 0 || s.filter && last != nil && *last != first {
			first, last = n, end
		}
	}
	if s.template == nil && s.filter && last != nil && *last != first {
		first, last = 0, nil
	}
	if last != nil && *last == first {
		last = nil
	}
	s.candidates++
	ignored, err := s.rules.Ignored(ctx, path)
	if err != nil || ignored {
		return err
	}
	if first != 0 {
		n, end, err := mediameta.OffsetEpisodes(first, last, s.q.Episode.Offset)
		if err != nil {
			return err
		}
		s.result.Episodes[path] = intakeEpisode{n, end, s.q.Episode.Part}
	}
	s.result.Files = append(s.result.Files, path)
	if disc {
		s.result.Discs[path] = true
	}
	return nil
}

// Keep the directory's native enumeration order and visit files before
// descending, as callers use the first recognized media for grouped notices.
func (s *intakeSelector) walk(ctx context.Context, root *os.Root, rel string) error {
	dir := filepath.Join(s.q.Path, rel)
	info, err := root.Lstat(rel)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return ErrPath
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if indexPresent(dir) {
		return s.add(ctx, dir, true, rel != ".")
	}
	d, err := root.Open(rel)
	if err != nil {
		return err
	}
	entries, err := d.ReadDir(-1)
	d.Close()
	if err != nil {
		return err
	}
	if volumeSet(dir, entries) {
		return s.add(ctx, dir, true, rel != ".")
	}
	var children []string
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if ignoredSyncPath(e.Name(), false) || e.Type()&os.ModeSymlink != 0 {
			continue
		}
		path := filepath.Join(dir, e.Name())
		if e.IsDir() {
			children = append(children, filepath.Join(rel, e.Name()))
			continue
		}
		if !e.Type().IsRegular() || FileKind(e.Name()) != "media" {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		if info.Size() < s.minimum<<20 {
			continue
		}
		if err := s.add(ctx, path, false, true); err != nil {
			return err
		}
	}
	for _, child := range children {
		if err := s.walk(ctx, root, child); err != nil {
			return err
		}
	}
	return nil
}

func recognitionIntake(ctx context.Context, configPath string, q intakeRequest) (intakeResult, error) {
	s := intakeSelector{q: q, result: intakeResult{Files: []string{}, Episodes: map[string]intakeEpisode{}, Discs: map[string]bool{}}}
	info, err := os.Stat(q.Path)
	if err != nil {
		return s.result, err
	}
	snapshot, err := config.NewStore(configPath).Snapshot()
	if err != nil {
		return s.result, err
	}
	media, _ := snapshot["media"].(map[string]any)
	s.rules, err = CompileSyncRules(media)
	if err != nil {
		return s.result, err
	}
	s.start, s.end, s.filter, err = mediameta.ParseEpisodeDetails(q.Episode.Details)
	if err != nil {
		return s.result, err
	}
	if q.Episode.Format != "" {
		s.template, err = mediameta.CompileEpisodeFormat(q.Episode.Format)
		if err != nil {
			return s.result, err
		}
	}
	switch {
	case len(q.Files) != 0:
		for _, path := range q.Files {
			rel, err := directRelative(q.Path, path)
			if err != nil {
				return s.result, err
			}
			if err := directAncestors(q.Path, filepath.Dir(rel), false); err != nil {
				return s.result, err
			}
			file, err := os.Lstat(path)
			if err != nil {
				return s.result, err
			}
			if !file.Mode().IsRegular() {
				return s.result, ErrPath
			}
			if err := s.add(ctx, path, false, false); err != nil {
				return s.result, err
			}
		}
	case info.IsDir():
		if ignoredSyncPath(q.Path, false) {
			return s.result, errors.New("回收站或者隐藏文件夹")
		}
		if q.Minimum == "" {
			s.minimum, err = MinimumMediaMB(media)
		} else {
			s.minimum, err = MinimumMediaMB(map[string]any{"min_filesize": q.Minimum})
		}
		if err != nil {
			return s.result, err
		}
		if root, err := discLocation(q.Path, info); err != nil {
			return s.result, err
		} else if root != "" {
			err = s.add(ctx, root, true, false)
			if err != nil {
				return s.result, err
			}
		} else {
			root, err := os.OpenRoot(q.Path)
			if err != nil {
				return s.result, err
			}
			defer root.Close()
			if err := s.walk(ctx, root, "."); err != nil {
				return s.result, err
			}
		}
	case info.Mode().IsRegular() && FileKind(q.Path) == "media":
		root, err := discLocation(q.Path, info)
		if err != nil {
			return s.result, err
		}
		if root != "" {
			err = s.add(ctx, root, true, false)
		} else {
			err = s.add(ctx, q.Path, false, false)
		}
		if err != nil {
			return s.result, err
		}
	default:
		return s.result, errors.New("不支持的媒体文件格式")
	}
	if s.candidates == 0 {
		return s.result, fmt.Errorf("目录下未找到符合条件的媒体文件，最小文件大小为 %d MiB", s.minimum)
	}
	if len(s.result.Files) == 0 {
		s.result.Message = "排除转移忽略词后，没有新文件需要处理"
	}
	if q.Monitor && len(s.result.Files) > 0 {
		s.result.Files, err = transfercache.Unprocessed(ctx, configPath, s.result.Files)
		if err != nil {
			return s.result, err
		}
		episodes := make(map[string]intakeEpisode)
		discs := make(map[string]bool)
		for _, path := range s.result.Files {
			if ep, ok := s.result.Episodes[path]; ok {
				episodes[path] = ep
			}
			if s.result.Discs[path] {
				discs[path] = true
			}
		}
		s.result.Episodes, s.result.Discs = episodes, discs
		if len(s.result.Files) == 0 {
			s.result.Message = "没有新文件需要处理"
		}
	}
	if q.UseDownloadHistory && len(s.result.Files) > 0 {
		release, err := backuprestore.HoldStartup(configPath)
		if err != nil {
			return s.result, err
		}
		defer release()
		dbPath := (config.Application{Path: configPath}).UserDatabasePath()
		s.result.DownloadIdentity, err = downloadhistory.FindIdentity(ctx, dbPath, downloadhistory.IdentityScope{Path: q.Path, File: info.Mode().IsRegular()})
		if err != nil {
			return s.result, err
		}
	}
	if q.Cleanup && info.IsDir() && len(s.result.Files) > 0 {
		// Inability to prove cleanup eligibility must not prevent a media move.
		s.result.CleanupSkipped = true
		scan, scanErr := scanCleanup(ctx, q.Path, nil)
		if scanErr == nil {
			if raw, err := json.Marshal(scan.plan); err == nil && len(raw) <= 8<<20 {
				s.result.Cleanup = scan.plan
				s.result.CleanupSkipped = false
			}
		}
		if err := ctx.Err(); err != nil {
			return s.result, err
		}
	}
	s.result.Success = true
	return s.result, nil
}

func RecognitionIntakeCommand(ctx context.Context, configPath, operation string, in io.Reader, out io.Writer) error {
	reader := &io.LimitedReader{R: in, N: 16 << 20}
	decoder := json.NewDecoder(reader)
	decoder.DisallowUnknownFields()
	var q intakeRequest
	if decoder.Decode(&q) != nil || decoder.Decode(new(any)) != io.EOF || reader.N == 0 || q.Path == "" {
		return ErrPath
	}
	encoder := json.NewEncoder(out)
	if operation == "locate-disc" {
		info, err := os.Stat(q.Path)
		if errors.Is(err, os.ErrNotExist) {
			return encoder.Encode("")
		}
		if err != nil {
			return err
		}
		root, err := discLocation(q.Path, info)
		if err != nil {
			return err
		}
		return encoder.Encode(root)
	}
	if operation != "recognition-intake" {
		return ErrState
	}
	result, err := recognitionIntake(ctx, configPath, q)
	if err != nil {
		result = intakeResult{Message: err.Error()}
	}
	return encoder.Encode(result)
}
