package httpserver

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/0xforee/nas-tools/backend/internal/torrentmeta"
)

const torrentUploadLimit = 8 << 20

func validUploadName(s string) bool {
	return len(s) > len(".torrent") && len(s) <= 255 && strings.HasSuffix(strings.ToLower(s), ".torrent") && !strings.ContainsAny(s, "/\\:") && !strings.ContainsFunc(s, unicode.IsControl)
}

// Staged files belong to the uploading account. Keep them outside the user
// database so backups do not include temporary torrent contents.
func openTorrentUploads(ctx context.Context, path string) (*sql.DB, error) {
	dir := filepath.Join(filepath.Dir(path), "torrent-uploads")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: filepath.Join(dir, "uploads.db"), RawQuery: "_pragma=busy_timeout(5000)&_txlock=immediate"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	if _, err = db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS files(actor TEXT,name TEXT,digest TEXT,expires INTEGER,content BLOB,PRIMARY KEY(actor,name,digest))`); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func stageTorrent(ctx context.Context, path, actor, name string, in io.Reader) (string, error) {
	if !validUploadName(name) {
		return "", errors.New("种子文件名无效")
	}
	b, err := io.ReadAll(io.LimitReader(in, torrentUploadLimit+1))
	if err != nil || len(b) > torrentUploadLimit {
		return "", errors.New("种子文件读取失败或超过 8 MiB")
	}
	if _, _, err = torrentmeta.DownloadLayout(b); err != nil {
		return "", errors.New("种子文件无效")
	}
	digest := sha256.Sum256(b)
	id := hex.EncodeToString(digest[:])
	db, err := openTorrentUploads(ctx, path)
	if err != nil {
		return "", err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "DELETE FROM files WHERE expires<=unixepoch()"); err != nil {
		return "", err
	}
	// The same file can be uploaded again without using another slot.
	res, err := tx.ExecContext(ctx, `INSERT INTO files(actor,name,digest,expires,content)
 SELECT ?,?,?,unixepoch()+3600,? WHERE (SELECT COUNT(*)<128 AND COALESCE(SUM(length(content)),0)+?<=268435456 FROM files WHERE actor=?)
 OR EXISTS(SELECT 1 FROM files WHERE actor=? AND name=? AND digest=?)
 ON CONFLICT(actor,name,digest) DO UPDATE SET expires=excluded.expires`, actor, name, id, b, len(b), actor, actor, name, id)
	if err != nil {
		return "", err
	}
	if count, err := res.RowsAffected(); err != nil || count == 0 {
		return "", errors.New("待提交的种子文件过多")
	}
	return id, tx.Commit()
}

func stagedTorrent(ctx context.Context, path, actor, name, digest string) ([]byte, error) {
	if !validUploadName(name) {
		return nil, errors.New("上传种子文件名无效")
	}
	db, err := openTorrentUploads(ctx, path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT content FROM files WHERE actor=? AND name=? AND (?='' OR digest=?) AND expires>unixepoch() LIMIT 2`, actor, name, digest, digest)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var b []byte
	if !rows.Next() {
		return nil, errors.New("请重新上传种子文件")
	}
	if err = rows.Scan(&b); err != nil {
		return nil, err
	}
	if rows.Next() {
		return nil, errors.New("同名文件有多个版本，请重新选择文件")
	}
	return b, rows.Err()
}

func (a classicWebDownloads) uploadHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := a.service.manualActor(r.Context(), r.Header.Get("Authorization"))
	if manualSubmissionError(w, err) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 9<<20)
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		writeAPIError(w, 400, 400, "上传种子无效")
		return
	}
	defer r.MultipartForm.RemoveAll()
	if len(r.MultipartForm.File["file"]) != 1 || len(r.MultipartForm.File) != 1 {
		writeAPIError(w, 400, 400, "请选择一个种子文件")
		return
	}
	file, h, err := r.FormFile("file")
	if err != nil {
		writeAPIError(w, 400, 400, "种子文件读取失败")
		return
	}
	defer file.Close()
	digest, err := stageTorrent(r.Context(), a.path, actor, h.Filename, file)
	if err != nil {
		writeAPIError(w, 400, 400, "种子无效、超过 8 MiB 或暂存空间已满")
		return
	}
	writeJSON(w, 200, map[string]any{"code": 0, "filename": h.Filename, "digest": digest})
}
