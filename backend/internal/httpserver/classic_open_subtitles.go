package httpserver

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/browserruntime"
	"github.com/0xforee/nas-tools/backend/internal/bus"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/fsutil"
	"github.com/0xforee/nas-tools/backend/internal/opensubtitles"
	"github.com/0xforee/nas-tools/backend/internal/organization"
)

type classicOpenSubtitle struct {
	ID        string `json:"id"`
	File      string `json:"file"`
	Extension string `json:"extension"`
	Bluray    bool   `json:"bluray"`
	MediaType string `json:"media_type"`
	Name      string `json:"name"`
	IMDb      string `json:"imdb"`
	Year      string `json:"year"`
	Seasons   []int  `json:"seasons"`
	Episodes  []int  `json:"episodes"`
	path      string
	renderer  browserruntime.Renderer
}

func newClassicOpenSubtitle(path string) *classicOpenSubtitle {
	return &classicOpenSubtitle{path: path, renderer: browserruntime.New(defaultString(os.Getenv("NASTOOL_BROWSER_BINARY"), "auto"))}
}

func (e *classicOpenSubtitle) witness() (string, error) {
	if !filepath.IsAbs(e.File) || filepath.Clean(e.File) != e.File || strings.ContainsAny(e.Extension, `/\:`) ||
		e.Extension != "" && !strings.HasPrefix(e.Extension, ".") {
		return "", opensubtitles.ErrConfig
	}
	if e.Bluray {
		return filepath.Join(filepath.Dir(e.File), "BDMV", "index.bdmv"), nil
	}
	file := e.File + e.Extension
	if _, err := os.Stat(file); errors.Is(err, os.ErrNotExist) && strings.EqualFold(filepath.Ext(e.File), e.Extension) {
		file = e.File
	}
	if organization.FileKind(file) != "media" {
		return "", opensubtitles.ErrConfig
	}
	return file, nil
}

func classicOpenScope(ctx context.Context, r opensubtitles.Reader) (bool, error) {
	c, _, wanted, native, err := opensubtitles.Current(ctx, r)
	return wanted && !native && c.Provider == opensubtitles.Legacy, err
}

func (e *classicOpenSubtitle) Deliver(ctx context.Context, db *sql.DB, transport http.RoundTripper) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	if !opensubtitles.Hex(e.ID, 32) {
		return "", opensubtitles.ErrConfig
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	active, err := classicOpenScope(ctx, tx)
	if !active || err != nil {
		return "inactive", err
	}
	q := opensubtitles.Query{Movie: e.MediaType == "电影", Name: e.Name, IMDb: e.IMDb, Year: e.Year, Seasons: e.Seasons, Episodes: e.Episodes}
	if q.Name == "" {
		q.Name = q.IMDb
	}
	if !q.Movie && q.IMDb == "" {
		return "not_found", nil
	}
	if !q.Valid() {
		return "", opensubtitles.ErrConfig
	}
	if _, err = tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS GO_CLASSIC_OPEN_SUBTITLE_EVENTS(ID TEXT PRIMARY KEY,DIGEST TEXT NOT NULL,STATE TEXT NOT NULL)`); err != nil {
		return "", err
	}
	digest := bus.Hash(e)
	res, err := tx.ExecContext(ctx, `INSERT INTO GO_CLASSIC_OPEN_SUBTITLE_EVENTS(ID,DIGEST,STATE) VALUES(?,?,'intent') ON CONFLICT(ID) DO NOTHING`, e.ID, digest)
	if err != nil {
		return "", err
	}
	count, err := res.RowsAffected()
	if err != nil {
		return "", err
	}
	if count == 0 {
		var saved, state string
		if err = tx.QueryRowContext(ctx, `SELECT DIGEST,STATE FROM GO_CLASSIC_OPEN_SUBTITLE_EVENTS WHERE ID=?`, e.ID).Scan(&saved, &state); err != nil {
			return "", err
		}
		if saved != digest {
			return "", opensubtitles.ErrState
		}
		return state, nil
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	state, workErr := e.process(ctx, db, q, transport)
	if workErr != nil {
		state = "uncertain"
	}
	finish, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer done()
	res, err = db.ExecContext(finish, `UPDATE GO_CLASSIC_OPEN_SUBTITLE_EVENTS SET STATE=? WHERE ID=? AND DIGEST=? AND STATE='intent'`, state, e.ID, digest)
	if err != nil {
		return "", err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return "", opensubtitles.ErrState
	}
	return state, nil
}

func (e *classicOpenSubtitle) process(ctx context.Context, db *sql.DB, q opensubtitles.Query, transport http.RoundTripper) (string, error) {
	file, err := e.witness()
	if err != nil {
		return "", err
	}
	original, err := os.Stat(file)
	if err != nil || !original.Mode().IsRegular() {
		return "", opensubtitles.ErrState
	}
	parent := filepath.Dir(e.File)
	root, err := os.OpenRoot(parent)
	if err != nil {
		return "", err
	}
	defer root.Close()
	dir, err := root.Open(".")
	if err != nil {
		return "", err
	}
	defer dir.Close()
	identity, err := dir.Stat()
	if err != nil {
		return "", err
	}
	guard := func(op context.Context) error {
		ok, err := classicOpenScope(op, db)
		if err != nil || !ok {
			return opensubtitles.ErrState
		}
		current, err := os.Stat(file)
		if err != nil || !os.SameFile(current, original) || current.Size() != original.Size() || !current.ModTime().Equal(original.ModTime()) {
			return opensubtitles.ErrState
		}
		current, err = os.Stat(parent)
		if err != nil || !os.SameFile(identity, current) {
			return opensubtitles.ErrState
		}
		return nil
	}
	values, err := config.NewStore(e.path).Snapshot()
	if err != nil {
		return "", err
	}
	agent := defaultString(text(objectValue(values["app"])["user_agent"]), oldSubtitleAgent)
	client := opensubtitles.Client{Config: opensubtitles.Config{Provider: opensubtitles.Legacy, UserAgent: agent}, Renderer: e.renderer, Guard: guard, Transport: transport}
	// One persisted callback intent covers the entire read-only provider session.
	client.Step = func(op context.Context, _, _ string) (func(string, string) error, error) {
		if err := guard(op); err != nil {
			return nil, err
		}
		return func(string, string) error { return op.Err() }, nil
	}
	rows, err := client.Search(ctx, q)
	if err != nil {
		return "", err
	}
	stem := filepath.Base(e.File) + ".chi.zh-cn"
	if e.Extension == "" {
		stem = strings.TrimSuffix(stem, ".zh-cn")
	}
	var archiveError error
	found := false
	seen := map[string]bool{}
	archives := 0
	for _, row := range rows {
		if seen[row.ID] {
			continue
		}
		seen[row.ID] = true
		files, err := client.Download(ctx, row)
		if errors.Is(err, opensubtitles.ErrResponse) {
			archiveError = err
			continue
		}
		if err != nil {
			return "", err
		}
		for _, sub := range files {
			if err := classicPublishSubtitle(root, dir, stem+sub.Extension, sub.Data, func() error { return guard(ctx) }); err != nil {
				return "", err
			}
			found = true
		}
		archives++
		if archives == 3 {
			break
		}
	}
	if found {
		return "completed", nil
	}
	return "not_found", archiveError
}

func classicPublishSubtitle(root *os.Root, dir *os.File, name string, data []byte, guard func() error) error {
	if filepath.Base(name) != name || opensubtitles.Extension(name) == "" || !opensubtitles.SubtitleBytes(data) {
		return opensubtitles.ErrConfig
	}
	if err := guard(); err != nil {
		return err
	}
	present := func() error {
		info, err := root.Lstat(name)
		if err == nil && !info.Mode().IsRegular() {
			return opensubtitles.ErrState
		}
		return err
	}
	if err := present(); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	stage := ".nastool-subtitle-" + rand.Text()
	f, err := root.OpenFile(stage, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0666)
	if err != nil {
		return err
	}
	created, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	owned := func() bool { info, err := root.Lstat(stage); return err == nil && os.SameFile(created, info) }
	defer func() {
		if owned() {
			_ = root.Remove(stage)
		}
	}()
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	if err = guard(); err != nil {
		return err
	}
	if !owned() {
		return opensubtitles.ErrState
	}
	err = fsutil.RenameExclusiveIn(dir, stage, name)
	if errors.Is(err, os.ErrExist) {
		return present()
	}
	return err
}
