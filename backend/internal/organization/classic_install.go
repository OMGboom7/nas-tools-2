package organization

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/0xforee/nas-tools/backend/internal/filetransfer"
	"github.com/0xforee/nas-tools/backend/internal/fsutil"
)

// A replacement plan refers to one particular library entry, even across
// the metadata lookup between planning and installation.
func ClassicFileRevision(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	dir, err := os.Open(filepath.Dir(resolved))
	if err != nil {
		return "", err
	}
	defer dir.Close()
	entry, mount, err := cleanupIdentify(dir, filepath.Base(resolved))
	if err != nil {
		return "", err
	}
	if entry.Directory {
		return "", ErrPath
	}
	leaf, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	return Digest([]any{mount, entry, resolved, Identity(leaf), leaf.Mode(), leaf.ModTime().UnixNano()}), nil
}

type classicInstall struct {
	Previous       string `json:"previous"`
	Revision       string `json:"revision"`
	SourceRevision string `json:"sourceRevision"`
}

func ClassicInstallCommand(ctx context.Context, path string, in io.Reader, out io.Writer) error {
	var request struct {
		Source, Target, Mode string
		classicInstall
	}
	r := &io.LimitedReader{R: in, N: 1 << 20}
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	if d.Decode(&request) != nil || d.Decode(new(any)) != io.EOF || r.N == 0 {
		return errors.New("invalid organized file transfer request")
	}
	q := companionRequest{Source: request.Source, Target: request.Target, Mode: request.Mode, Overwrite: request.Previous != ""}
	if RemoteMode(q.Mode) || q.Overwrite != (request.Revision != "") || q.Overwrite != (request.SourceRevision != "") || q.Overwrite && (q.Mode == "softlink" ||
		FileKind(request.Previous) != "media" || companionStem(request.Previous) != companionStem(q.Target)) {
		return ErrPath
	}
	return filetransfer.WriteResult(out, transferClassicFiles(ctx, path, q, &request.classicInstall))
}

func (p classicInstall) checkTarget(q companionRequest) error {
	if p.Previous != "" {
		rev, err := ClassicFileRevision(p.Previous)
		if err != nil {
			return err
		}
		if rev != p.Revision {
			return ErrPath
		}
		if p.Previous == q.Target {
			return nil
		}
	} else {
		// Two requests may both have planned a new movie, with different
		// incoming extensions. The first published edition takes the slot.
		entries, err := os.ReadDir(filepath.Dir(q.Target))
		if err != nil {
			return err
		}
		stem := companionStem(filepath.Base(q.Target))
		for _, e := range entries {
			if companionStem(e.Name()) == stem && FileKind(e.Name()) == "media" {
				return os.ErrExist
			}
		}
	}
	if _, err := os.Lstat(q.Target); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return os.ErrExist
		}
		return err
	}
	return nil
}

// A same-volume move can stage a hard link without copying the film. A cross-
// volume move stages a copy. The source remains available until publication.
func stageClassicMedia(ctx context.Context, q companionRequest, path string, leaf os.FileInfo) error {
	if q.Mode != "move" {
		return filetransfer.TransferCompanion(ctx, q.Mode, q.Source, path, true)
	}
	if leaf.Mode()&os.ModeSymlink != 0 {
		referent, err := filepath.EvalSymlinks(q.Source)
		if err != nil {
			return err
		}
		return filetransfer.TransferCompanion(ctx, "softlink", referent, path, true)
	}
	if err := filetransfer.TransferCompanion(ctx, "link", q.Source, path, true); err == nil {
		return nil
	}
	return filetransfer.Transfer(ctx, "copy", q.Source, path)
}

func createClassicStage(ctx context.Context, dir *os.File, q companionRequest, leaf os.FileInfo) (string, error) {
	stage, err := os.CreateTemp(dir.Name(), ".nastool-organized-*")
	if err != nil {
		return "", err
	}
	tmp := stage.Name()
	if err = stage.Close(); err == nil {
		err = stageClassicMedia(ctx, q, tmp, leaf)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return tmp, nil
}

func sameClassicEntry(path string, before os.FileInfo) bool {
	after, err := os.Lstat(path)
	return err == nil && os.SameFile(before, after) && before.Size() == after.Size() && before.ModTime().Equal(after.ModTime())
}

func installClassicFile(ctx context.Context, q companionRequest, plan classicInstall, companions []companionFile) (result error) {
	if err := plan.checkTarget(q); err != nil {
		return err
	}
	if plan.Previous != "" {
		old, err := os.Stat(plan.Previous)
		if err != nil {
			return err
		}
		src, err := os.Stat(q.Source)
		if err != nil || os.SameFile(src, old) {
			return ErrPath
		}
	}
	source, err := os.Lstat(q.Source)
	if err != nil {
		return err
	}
	sourceVersion, err := ClassicFileRevision(q.Source)
	if err != nil {
		return err
	}
	if q.Overwrite && sourceVersion != plan.SourceRevision {
		return ErrPath
	}
	dir, err := os.Open(filepath.Dir(q.Target))
	if err != nil {
		return err
	}
	defer dir.Close()
	tmp, err := createClassicStage(ctx, dir, q, source)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	var changes []classicCompanionChange
	published := false
	defer func() {
		for i := len(changes) - 1; i >= 0; i-- {
			if err := changes[i].finish(published); err != nil {
				result = errors.Join(result, err)
			}
		}
	}()
	for _, f := range companions {
		change, err := installClassicCompanion(ctx, dir, q, f)
		if err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(f.source), err)
		}
		if change != nil {
			changes = append(changes, *change)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	rev, err := ClassicFileRevision(q.Source)
	if err != nil || rev != sourceVersion {
		return ErrPath
	}
	if err := plan.checkTarget(q); err != nil {
		return err
	}
	if plan.Previous == q.Target {
		err = os.Rename(tmp, q.Target)
	} else {
		err = fsutil.RenameExclusiveIn(dir, filepath.Base(tmp), filepath.Base(q.Target))
	}
	if err != nil {
		return err
	}

	published = true
	// From here onward the new media is already available. Never remove a
	// changed old edition or a new arrival at the original source path.
	if plan.Previous != "" && plan.Previous != q.Target {
		if err := removeClassicVersion(plan.Previous, plan.Revision); err != nil {
			return fmt.Errorf("新文件已写入，旧版本保留：%w", err)
		}
	}
	if q.Mode == "move" {
		for _, change := range changes {
			if err := removeClassicVersion(change.source, change.sourceRevision); err != nil {
				return fmt.Errorf("新文件已写入，源附件保留：%w", err)
			}
		}
		if err := removeClassicVersion(q.Source, sourceVersion); err != nil {
			return fmt.Errorf("新文件已写入，源文件保留：%w", err)
		}
	}
	return nil
}

func removeClassicVersion(path, version string) error {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	name := filepath.Base(path)
	leaf, err := os.Lstat(path)
	if err != nil {
		return err
	}
	var entry cleanupEntry
	if leaf.Mode().IsRegular() {
		entry, _, err = cleanupIdentify(dir, name)
		if err != nil {
			return err
		}
	}
	rev, err := ClassicFileRevision(path)
	if err != nil || rev != version || !sameClassicEntry(path, leaf) {
		return ErrPath
	}
	if leaf.Mode()&os.ModeSymlink != 0 {
		return os.Remove(path)
	}
	return cleanupRemove(dir, name, entry)
}
