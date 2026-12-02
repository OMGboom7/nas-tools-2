package organization

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/filetransfer"
	"github.com/0xforee/nas-tools/backend/internal/mediameta"
	"github.com/0xforee/nas-tools/backend/internal/wordconfig"
)

type companionRequest struct {
	Mode      string `json:"mode"`
	Source    string `json:"source"`
	Target    string `json:"target"`
	Overwrite bool   `json:"overwrite"`
}

var subtitleLanguages = []struct {
	pattern    *regexp.Regexp
	tag, label string
}{
	{regexp.MustCompile(`(?i)[.\[(](?:(?:zh[-_])?(?:cn|ch[si]|sg|sc|jpsc|chs&jpn|chs&jap)|zho?|chinese|(?:cn|ch[si]|sg|zho?|eng)[-_&](?:cn|ch[si]|sg|zho?|eng)|简[体中]?)[.\])]|[一-龥]{0,3}[中双][一-龥]{0,2}[字文语][一-龥]{0,3}|简体|简中|gb`), ".chs", ".简体中文"},
	{regexp.MustCompile(`(?i)[.\[(](?:(?:zh[-_])?(?:hk|tw|cht|tc|jptc|cht&jpn|cht&jap)|繁[体中]?)[.\])]|big5|繁体中[文字]|中[文字]繁体|繁体`), ".cht", ".繁体中文"},
	{regexp.MustCompile(`(?i)[.\[(]eng[.\])]`), ".eng", ".英文"},
}

func companionStem(name string) string { return strings.TrimSuffix(name, filepath.Ext(name)) }

func subtitleName(path string) (stem, tag, label string) {
	name := filepath.Base(path)
	for _, lang := range subtitleLanguages {
		if tag == "" && lang.pattern.MatchString(path) {
			tag, label = lang.tag, lang.label
		}
		name = lang.pattern.ReplaceAllString(name, ".")
	}
	return companionStem(name), tag, label
}

type companionIdentity struct {
	cn, en, year string
	episodes     mediameta.EpisodeInfo
}

func identifyCompanion(ctx context.Context, stem string, words []wordconfig.Word) (companionIdentity, error) {
	processed, err := wordconfig.ProcessWords(ctx, stem, words)
	if err != nil {
		return companionIdentity{}, err
	}
	meta, err := mediameta.Parse(processed.Title, "")
	if err != nil {
		return companionIdentity{}, err
	}
	cn, en := mediameta.TitleNames(meta.Title)
	e := meta.Episodes
	if e.TV && e.Season == nil {
		one := 1
		e.Season = &one
	}
	return companionIdentity{cn, en, meta.Year, e}, nil
}

func sameNumber(a, b *int) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }

func (m companionIdentity) matches(other companionIdentity) bool {
	if m.year != "" && other.year != "" && m.year != other.year {
		return false
	}
	if !(m.cn != "" && m.cn == other.cn || m.en != "" && m.en == other.en) {
		return false
	}
	a, b := m.episodes, other.episodes
	return (a.Season == nil || sameNumber(a.Season, b.Season) && sameNumber(a.EndSeason, b.EndSeason)) &&
		(a.Episode == nil || sameNumber(a.Episode, b.Episode) && sameNumber(a.EndEpisode, b.EndEpisode))
}

type companionFile struct {
	source          string
	info            os.FileInfo
	ext, tag, label string
	audio           bool
}

func companionFiles(ctx context.Context, q companionRequest, dbPath string) ([]companionFile, error) {
	dir := filepath.Dir(q.Source)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	stem := companionStem(filepath.Base(q.Source))
	var files []companionFile
	var primary companionIdentity
	var words []wordconfig.Word
	loaded := false
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := entry.Name()
		if !entry.Type().IsRegular() || strings.HasPrefix(name, ".") {
			continue
		}
		kind := FileKind(name)
		if kind != "subtitle" && kind != "audio" {
			continue
		}
		p := filepath.Join(dir, name)
		f := companionFile{source: p, ext: filepath.Ext(name), audio: kind == "audio"}
		if f.audio {
			if companionStem(name) != stem {
				continue
			}
			f.ext = strings.ToLower(f.ext)
		} else {
			var subStem string
			subStem, f.tag, f.label = subtitleName(p)
			if subStem != stem {
				if !loaded {
					store, err := wordconfig.Open(dbPath)
					if err != nil {
						return nil, err
					}
					_, words, err = store.List(ctx)
					store.Close()
					if err != nil {
						return nil, err
					}
					primary, err = identifyCompanion(ctx, stem, words)
					if err != nil {
						return nil, err
					}
					loaded = true
				}
				secondary, err := identifyCompanion(ctx, subStem, words)
				if err != nil {
					if ctx.Err() != nil {
						return nil, ctx.Err()
					}
					continue
				}
				if !primary.matches(secondary) {
					continue
				}
			}
		}
		info, err := entry.Info()
		if err != nil {
			return nil, err
		}
		f.info = info
		files = append(files, f)
	}
	return files, nil
}

func (f companionFile) destination(ctx context.Context, q companionRequest) (string, bool, error) {
	now, err := os.Lstat(f.source)
	if err != nil {
		return "", false, err
	}
	if !now.Mode().IsRegular() || !os.SameFile(now, f.info) || now.Size() != f.info.Size() || !now.ModTime().Equal(f.info.ModTime()) {
		return "", false, ErrPath
	}
	stem := companionStem(q.Target)
	attempts := 6
	if f.audio {
		attempts = 1
	}
	for i := 0; i < attempts; i++ {
		tag := f.tag
		if i > 0 {
			tag += fmt.Sprintf("%s(%d)", f.label, i)
		}
		dst := stem + tag + f.ext
		size, exists, err := filetransfer.CompanionSize(ctx, q.Mode, dst)
		if err != nil {
			return "", false, err
		}
		if exists {
			if f.audio && !q.Overwrite || !f.audio && size == f.info.Size() {
				return "", false, nil
			}
			if !f.audio {
				continue
			}
			if !RemoteMode(q.Mode) {
				dstInfo, err := os.Stat(dst)
				if err != nil {
					return "", false, err
				}
				if os.SameFile(now, dstInfo) {
					return "", false, nil
				}
			}
		}
		return dst, exists, nil
	}
	return "", false, fmt.Errorf("六个字幕文件名均已占用：%s", filepath.Base(f.source))
}

func transferCompanions(ctx context.Context, path string, q companionRequest) error {
	return transferClassicFiles(ctx, path, q, nil)
}

func transferClassicFiles(ctx context.Context, path string, q companionRequest, media *classicInstall) error {
	switch q.Mode {
	case "copy", "move", "link", "softlink", "rclone", "rclonecopy", "minio", "miniocopy":
	default:
		return ErrMode
	}
	if q.Source == "" || q.Target == "" || FileKind(q.Source) != "media" || FileKind(q.Target) != "media" {
		return ErrPath
	}
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	db := (config.Application{Path: path}).UserDatabasePath()
	locks, err := OpenJobLocks(db)
	if err != nil {
		return err
	}
	sourceDir, err := directPhysicalPath(filepath.Dir(q.Source))
	if err != nil {
		return err
	}
	targetDir := filepath.Dir(q.Target)
	if !RemoteMode(q.Mode) {
		targetDir, err = directPhysicalPath(targetDir)
		if err != nil {
			return err
		}
	}
	driver := RemoteDriver(q.Mode)
	sourceKey := Digest([]string{"", recoveryPathKey(filepath.ToSlash(sourceDir))})
	targetKey := Digest([]string{driver, recoveryPathKey(filepath.ToSlash(targetDir))})
	unlock, err := locks.lockPaths(ctx, sourceKey[:2], targetKey[:2])
	if err != nil {
		return err
	}
	defer unlock()
	info, err := os.Stat(q.Source)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return ErrPath
	}
	files, err := companionFiles(ctx, q, db)
	if err != nil {
		return err
	}
	if media != nil {
		if RemoteMode(q.Mode) {
			return installClassicRemote(ctx, q, *media, files)
		}
		return installClassicFile(ctx, q, *media, files)
	}
	return applyCompanions(ctx, q, files)
}

func applyCompanions(ctx context.Context, q companionRequest, files []companionFile) error {
	for _, f := range files {
		dst, exists, err := f.destination(ctx, q)
		if err == nil && dst != "" {
			err = filetransfer.TransferCompanion(ctx, q.Mode, f.source, dst, exists)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(f.source), err)
		}
	}
	return nil
}

func CompanionCommand(ctx context.Context, path string, in io.Reader, out io.Writer) error {
	var q companionRequest
	r := &io.LimitedReader{R: in, N: 1 << 20}
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF || r.N == 0 {
		return errors.New("invalid companion transfer request")
	}
	return filetransfer.WriteResult(out, transferCompanions(ctx, path, q))
}
