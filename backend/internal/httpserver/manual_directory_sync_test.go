package httpserver

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/database"
)

func TestManualDirectorySyncREST(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("app: {login_user: fixture, login_password: fixture-password}\nsecurity:\n  api_key: fixture\nmedia: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := database.PrepareNativeUserDatabase(filepath.Join(dir, "user.db")); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for i, name := range []string{"direct", "disabled", "recognized"} {
		from, to := filepath.Join(dir, name), filepath.Join(dir, "library-"+name)
		if err := os.Mkdir(from, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(from, "sample.mkv"), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("INSERT INTO CONFIG_SYNC_PATHS(ID,SOURCE,DEST,MODE,RENAME,ENABLED) VALUES(?,?,?,?,?,?)", i+1, from, to, []string{"复制", "copy", "rclonecopy"}[i], i == 2, i != 1); err != nil {
			t.Fatal(err)
		}
	}
	var forwarded atomic.Int32
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		forwarded.Add(1)
		t.Errorf("unexpected legacy request to %v", r.URL)
		return jsonResponse(r, `{"legacy":true}`), nil
	})
	var mixedRuntime, pureRuntime *rssRunAPI
	mixed, err := buildHandler(config.Config{ApplicationConfigPath: path, LegacyBackendURL: "http://legacy.invalid"}, transport, &mixedRuntime)
	if err != nil {
		t.Fatal(err)
	}
	pure, err := buildHandler(config.Config{ApplicationConfigPath: path, DisableLegacy: true}, transport, &pureRuntime)
	if err != nil {
		t.Fatal(err)
	}
	call := func(h http.Handler, method, url, auth string, status int, body string) {
		t.Helper()
		r := httptest.NewRequest(method, url, nil)
		r.Header.Set("Authorization", auth)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status || !strings.Contains(w.Body.String(), body) {
			t.Fatalf("%s %s: %d %s", method, url, w.Code, w.Body.String())
		}
	}
	wait := func(runtime *rssRunAPI) {
		runtime.mediaSync.manualJobs.mu.Lock()
		runtime.mediaSync.manualJobs.mu.Unlock()
	}
	all := "/api/v1/sync/run"
	one := "/api/v1/sync/directory/run"
	for _, h := range []http.Handler{mixed, pure} {
		call(h, "GET", all, "", 401, "API Key")
		call(h, "HEAD", all, "fixture", 405, "GET")
		call(h, "GET", one+"?sid=0", "fixture", 400, "编号")
		call(h, "GET", one+"?sid=x", "fixture", 400, "编号")
	}
	call(pure, "GET", all, "fixture", 501, "识别整理方式")
	call(mixed, "GET", all, "Bearer fixture", 501, "识别整理方式")
	if _, err := os.Stat(filepath.Join(dir, "library-direct", "sample.mkv")); !os.IsNotExist(err) {
		t.Fatal("mixed selection partially executed", err)
	}
	call(pure, "GET", one+"?apikey=fixture&sid=2", "", 200, "执行成功")
	wait(pureRuntime)
	if b, err := os.ReadFile(filepath.Join(dir, "library-disabled", "sample.mkv")); err != nil || string(b) != "disabled" {
		t.Fatal(string(b), err)
	}
	if _, err := db.Exec("UPDATE CONFIG_SYNC_PATHS SET ENABLED=0 WHERE ID=3"); err != nil {
		t.Fatal(err)
	}
	call(mixed, "GET", all, "fixture", 200, `"item":"sync"`)
	wait(mixedRuntime)
	call(pure, "GET", all, "fixture", 200, "服务已启动")
	wait(pureRuntime)
	if b, err := os.ReadFile(filepath.Join(dir, "library-direct", "sample.mkv")); err != nil || string(b) != "direct" {
		t.Fatal(string(b), err)
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM SYNC_HISTORY").Scan(&count); err != nil || count != 2 || forwarded.Load() != 0 {
		t.Fatal(count, forwarded.Load(), err)
	}
}

func TestManualRecognizedSyncStandalone(t *testing.T) {
	for _, mode := range []string{"copy", "link", "softlink", "move"} {
		t.Run(mode, func(t *testing.T) {
			f, _, target, _ := organizationFixture(t)
			// The disabled record is not an exposed browsing root or a downloader root.
			source := t.TempDir()
			const release = "Movie.2026.1080p"
			for _, name := range []string{release + ".mkv", release + ".zh.srt", "keep.txt", "Movie.Sample.2026.mkv", "child/deep/Show.S01E01.mkv", "child/deep/Show.S01E01.en.srt"} {
				organizationFile(t, source, name)
			}
			tv := t.TempDir()
			if err := config.NewStore(f.path).Update(map[string]any{"security.api_key": "manual-test", "media.tv_path": tv}); err != nil {
				t.Fatal(err)
			}
			if _, err := f.db.Exec("INSERT INTO CONFIG_SYNC_PATHS(ID,SOURCE,MODE,RENAME,ENABLED) VALUES(7,?,?,1,0)", source, mode); err != nil {
				t.Fatal(err)
			}
			api := monitorRebuild(t, f)
			run := func(path string) {
				t.Helper()
				r := httptest.NewRequest("GET", path, nil)
				r.Header.Set("Authorization", "Bearer manual-test")
				w := httptest.NewRecorder()
				f.handler.ServeHTTP(w, r)
				if w.Code != 200 {
					t.Fatal(w.Code, w.Body.String())
				}
				waitManualService(f)
			}
			count := func(n int) {
				t.Helper()
				jobs, err := api.jobs.List(t.Context())
				if err != nil || len(jobs) != n {
					t.Fatal("jobs", len(jobs), err)
				}
				for _, j := range jobs {
					if j.State != "completed" || len(j.Items) != 2 || j.Sync == nil || !j.Sync.Manual {
						t.Fatal(j.State, j.Items)
					}
					for _, i := range j.Items {
						dst := filepath.Join(j.Definition.TargetRoot, i.Target)
						assertOrganizationMoveBytes(t, dst, "original-media")
						expectedRoot := target
						if strings.HasPrefix(i.Source, "child/") {
							expectedRoot = tv
						}
						physical, err := filepath.EvalSymlinks(expectedRoot)
						if err != nil || physical != j.Definition.TargetRoot {
							t.Fatal("unexpected media library", i.Source, j.Definition.TargetRoot, err)
						}
						installed, err := os.Lstat(dst)
						if err != nil || (installed.Mode()&os.ModeSymlink != 0) != (mode == "softlink") {
							t.Fatal("unexpected destination type", dst, err)
						}
						if mode == "link" || mode == "copy" {
							original, err := os.Stat(filepath.Join(source, i.Source))
							if err != nil || os.SameFile(original, installed) != (mode == "link") {
								t.Fatal("unexpected destination identity", dst, err)
							}
						}
						if mode == "move" {
							if _, err := os.Lstat(filepath.Join(source, i.Source)); !os.IsNotExist(err) {
								t.Fatal("move source", err)
							}
						}
					}
				}
			}
			run("/api/v1/sync/run")
			count(0)
			run("/api/v1/sync/directory/run?sid=7")
			count(0)
			old := time.Now().Add(-time.Hour)
			for _, name := range []string{release + ".mkv", release + ".zh.srt", "child/deep/Show.S01E01.mkv", "child/deep/Show.S01E01.en.srt"} {
				if err := os.Chtimes(filepath.Join(source, name), old, old); err != nil {
					t.Fatal(err)
				}
			}
			run("/api/v1/sync/directory/run?sid=7")
			count(2)
			target, err := filepath.EvalSymlinks(target)
			if err != nil {
				t.Fatal(err)
			}
			tv, err = filepath.EvalSymlinks(tv)
			if err != nil {
				t.Fatal(err)
			}
			var n int
			if err := f.db.QueryRow("SELECT COUNT(*) FROM TRANSFER_HISTORY WHERE SOURCE='目录同步' AND DEST IN (?,?)", target, tv).Scan(&n); err != nil || n != 2 {
				t.Fatal(n, err)
			}
			if _, err := f.db.Exec("UPDATE CONFIG_SYNC_PATHS SET ENABLED=1 WHERE ID=7"); err != nil {
				t.Fatal(err)
			}
			api = monitorRebuild(t, f)
			run("/api/v1/sync/run")
			count(2)
			for _, keep := range []string{"keep.txt", "Movie.Sample.2026.mkv"} {
				assertOrganizationMoveBytes(t, filepath.Join(source, keep), "original-media")
			}
		})
	}
}

func TestManualRecognizedSyncUnknown(t *testing.T) {
	f, source, target, _ := organizationFixture(t)
	unknown := t.TempDir()
	if err := config.NewStore(f.path).Update(map[string]any{"media.unknown_path": unknown}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`INSERT INTO CONFIG_SYNC_PATHS(ID,SOURCE,DEST,RENAME,MODE,ENABLED) VALUES(7,?,?,1,'复制',1)`, source, target); err != nil {
		t.Fatal(err)
	}
	organizationFile(t, source, "Unknown.2026.mkv")
	f.transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() != "tmdb.test" {
			t.Fatal(r.URL.Hostname())
		}
		return jsonResponse(r, `{"results":[]}`), nil
	})
	monitorRebuild(t, f)
	for range 2 {
		w := nativeJSONRequest(f.handler, "POST", "/do", f.token, `{"cmd":"sch","data":{"item":"sync"}}`)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		waitManualService(f)
	}
	var n int
	if err := f.db.QueryRow("SELECT count(*) FROM TRANSFER_UNKNOWN WHERE PATH=? AND STATE='N'", filepath.Join(source, "Unknown.2026.mkv")).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	assertOrganizationMoveBytes(t, filepath.Join(unknown, filepath.Base(source), "Unknown.2026.mkv"), "original-media")
}

func TestManualRecognizedSyncConfiguredFile(t *testing.T) {
	for _, mode := range []string{"copy", "move"} {
		t.Run(mode, func(t *testing.T) {
			f, _, _, _ := organizationFixture(t)
			parent := t.TempDir()
			library := filepath.Join(parent, "library")
			if err := os.Mkdir(library, 0700); err != nil {
				t.Fatal(err)
			}
			const stem = "Movie.2026.1080p"
			const selected = stem + ".mkv"
			const subtitle = stem + ".zh.srt"
			source := filepath.Join(parent, selected)
			old := time.Now().Add(-time.Hour)
			for _, name := range []string{selected, subtitle, "Show.S01E01.mkv", "Show.S01E01.zh.srt", "keep.txt"} {
				organizationFile(t, parent, name)
				if err := os.Chtimes(filepath.Join(parent, name), old, old); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := f.db.Exec("INSERT INTO CONFIG_SYNC_PATHS(ID,SOURCE,DEST,RENAME,MODE,ENABLED) VALUES(7,?,?,1,?,1)", source, library, mode); err != nil {
				t.Fatal(err)
			}
			api := monitorRebuild(t, f)
			roots, err := api.roots(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			for _, root := range roots.Sources {
				if root.Path == parent {
					t.Fatal("configured file exposed its parent")
				}
			}
			run := func() {
				t.Helper()
				response := nativeJSONRequest(f.handler, "POST", "/do", f.token, `{"cmd":"sch","data":{"item":"sync"}}`)
				if response.Code != 200 {
					t.Fatal(response.Code, response.Body.String())
				}
				waitManualService(f)
			}
			run()
			api = monitorRebuild(t, f)
			run()
			jobs, err := api.jobs.List(t.Context())
			if err != nil || len(jobs) != 1 {
				t.Fatal("jobs", len(jobs), err)
			}
			job := jobs[0]
			if job.State != "completed" || job.Sync == nil || !job.Sync.SingleFile || job.Sync.Record.Source != source || job.Sync.Scope != selected || len(job.Items) != 2 {
				t.Fatal(job.State, job.Sync, job.Items)
			}
			for _, it := range job.Items {
				if it.Source != selected && it.Source != subtitle {
					t.Fatal("unexpected source", it.Source)
				}
				assertOrganizationMoveBytes(t, filepath.Join(library, it.Target), "original-media")
				if mode == "move" {
					if _, err := os.Lstat(filepath.Join(parent, it.Source)); !os.IsNotExist(err) {
						t.Fatal("move source", err)
					}
				} else {
					assertOrganizationMoveBytes(t, filepath.Join(parent, it.Source), "original-media")
				}
			}
			for _, name := range []string{"Show.S01E01.mkv", "Show.S01E01.zh.srt", "keep.txt"} {
				assertOrganizationMoveBytes(t, filepath.Join(parent, name), "original-media")
			}
			var count int
			if err := f.db.QueryRow("SELECT COUNT(*) FROM TRANSFER_BLACKLIST WHERE PATH=?", source).Scan(&count); err != nil || count != 1 {
				t.Fatal("marker", count, err)
			}
			if err := f.db.QueryRow("SELECT COUNT(*) FROM TRANSFER_HISTORY WHERE SOURCE_FILENAME=? AND SOURCE='目录同步'", selected).Scan(&count); err != nil || count != 1 {
				t.Fatal("history", count, err)
			}
		})
	}
}

func TestManualRecognizedSyncFileMoveRecovery(t *testing.T) {
	f, _, target, _ := organizationFixture(t)
	parent := t.TempDir()
	const name = "Movie.2026.1080p.mkv"
	source := filepath.Join(parent, name)
	neighbor := filepath.Join(parent, "Show.S01E01.mkv")
	organizationFile(t, parent, name)
	organizationFile(t, parent, filepath.Base(neighbor))
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(source, old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec("INSERT INTO CONFIG_SYNC_PATHS(ID,SOURCE,DEST,RENAME,MODE,ENABLED) VALUES(7,?,?,1,'move',1)", source, target); err != nil {
		t.Fatal(err)
	}
	sourceRestoreDenyHistory(t, f)
	monitorRebuild(t, f)
	resp := nativeJSONRequest(f.handler, "POST", "/do", f.token, `{"cmd":"sch","data":{"item":"sync"}}`)
	if resp.Code != 200 {
		t.Fatal(resp.Code, resp.Body.String())
	}
	waitManualService(f)
	api := monitorRebuild(t, f)
	jobs, err := api.jobs.List(t.Context())
	if err != nil || len(jobs) != 1 || jobs[0].State != "needs_review" {
		t.Fatal("interrupted move", jobs, err)
	}
	job := jobs[0]
	review := sourceRestoreHTTPReview(t, f, job.ID)
	if !review.CanRestore {
		t.Fatal(review)
	}
	if _, err := f.db.Exec("UPDATE CONFIG_SYNC_PATHS SET SOURCE=? WHERE ID=7", neighbor); err != nil {
		t.Fatal(err)
	}
	endpoint := "/api/v1/organization/jobs/" + job.ID + "/restore-source"
	if w := nativeJSONRequest(f.handler, "POST", endpoint, f.token, sourceRestoreHTTPBody(t, review)); w.Code != 409 {
		t.Fatal("changed file selection", w.Code, w.Body.String())
	}
	if _, err := os.Lstat(source); !os.IsNotExist(err) {
		t.Fatal("source restored after selection changed", err)
	}
	if _, err := f.db.Exec("UPDATE CONFIG_SYNC_PATHS SET SOURCE=? WHERE ID=7", source); err != nil {
		t.Fatal(err)
	}
	if w := nativeJSONRequest(f.handler, "POST", endpoint, f.token, sourceRestoreHTTPBody(t, review)); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, file := range []string{source, neighbor, filepath.Join(target, job.Items[0].Target)} {
		assertOrganizationMoveBytes(t, file, "original-media")
	}
}

func TestManualRecognizedRemoteEndpoints(t *testing.T) {
	for _, mode := range []string{"rclonecopy", "rclone", "miniocopy", "minio"} {
		t.Run(mode, func(t *testing.T) {
			f, source, _, _ := organizationFixture(t)
			isMove := mode == "rclone" || mode == "minio"
			var cfg config.Config
			var readTarget func(string) string
			logical := "/bucket/library"
			if strings.HasPrefix(mode, "minio") {
				s, c := minioHTTP(t, f)
				cfg = c
				readTarget = func(rel string) string {
					data, _ := s.Get(strings.TrimPrefix(filepath.Join(logical, rel), "/"))
					return string(data)
				}
			} else {
				api, dest, target := remoteAutomationHTTP(t, f)
				logical = dest
				cfg = config.Config{ApplicationConfigPath: f.path, DisableLegacy: true, RcloneConfigFile: api.rclone.ConfigFile, RcloneBinary: api.rclone.Binary}
				readTarget = func(rel string) string { data, _ := os.ReadFile(filepath.Join(target, rel)); return string(data) }
			}
			if _, err := f.db.Exec("INSERT INTO CONFIG_SYNC_PATHS(ID,SOURCE,DEST,RENAME,MODE,ENABLED) VALUES(7,?,?,1,?,1)", source, logical, mode); err != nil {
				t.Fatal(err)
			}
			files := []string{"Movie.2026.1080p.mkv", "Movie.2026.1080p.en.srt"}
			old := time.Now().Add(-time.Hour)
			for _, name := range files {
				organizationFile(t, source, name)
				if err := os.Chtimes(filepath.Join(source, name), old, old); err != nil {
					t.Fatal(err)
				}
			}
			build := func() {
				t.Helper()
				var err error
				f.handler, err = buildHandler(cfg, f.transport, &f.runner)
				if err != nil {
					t.Fatal(err)
				}
			}
			call := func(endpoint string, status int) {
				t.Helper()
				req := httptest.NewRequest("GET", endpoint, nil)
				req.Header.Set("Authorization", "Bearer native-services-secret")
				w := httptest.NewRecorder()
				f.handler.ServeHTTP(w, req)
				if w.Code != status {
					t.Fatal(w.Code, w.Body.String())
				}
				waitManualService(f)
			}
			build()
			endpoint := "/api/v1/sync/directory/run?sid=7"
			flags := "confirmRemoteExclusive=true&confirmRemoteRecoveryCopy=true&confirmOldExecutorsStopped=true"
			call(endpoint, 409)
			if isMove {
				call(endpoint+"&"+flags, 409)
			}
			if jobs, err := f.runner.organizer.jobs.List(t.Context()); err != nil || len(jobs) != 0 {
				t.Fatal(len(jobs), err)
			}
			if isMove {
				flags += "&confirmSourceRemoval=true"
			}
			actor := "api-key"
			switch mode {
			case "miniocopy":
				params, err := url.ParseQuery(flags)
				if err != nil {
					t.Fatal(err)
				}
				params.Set("item", "sync")
				w := performFormRequest(f.handler, manualServicePath, f.token, params)
				if w.Code != 200 {
					t.Fatal(w.Code, w.Body.String())
				}
				waitManualService(f)
				actor = "admin"
			case "minio":
				w := nativeJSONRequest(f.handler, "POST", "/do", f.token, `{"cmd":"sch","data":{"item":"sync","confirmRemoteExclusive":true,"confirmRemoteRecoveryCopy":true,"confirmOldExecutorsStopped":true,"confirmSourceRemoval":true}}`)
				if w.Code != 200 {
					t.Fatal(w.Code, w.Body.String())
				}
				waitManualService(f)
				actor = "admin"
			default:
				call(endpoint+"&"+flags, 200)
			}
			build()
			call("/api/v1/sync/run?"+flags, 200)
			jobs, err := f.runner.organizer.jobs.List(t.Context())
			if err != nil || len(jobs) != 1 {
				t.Fatal(len(jobs), err)
			}
			j := jobs[0]
			if j.State != "completed" || len(j.Items) != 2 || j.Sync == nil || !j.Sync.Manual {
				t.Fatal(j.State, j.Items, j.Sync)
			}
			for _, it := range j.Items {
				if it.Proof.Remote == nil || it.Proof.Remote.Approval.Origin != "manual-directory" || it.Proof.Remote.Approval.Actor != actor || readTarget(it.Target) != "original-media" {
					t.Fatal(it)
				}
				_, err := os.Stat(filepath.Join(source, it.Source))
				if isMove && !os.IsNotExist(err) || !isMove && err != nil {
					t.Fatal(it.Source, err)
				}
			}
			var count int
			if err := f.db.QueryRow("SELECT count(*) FROM TRANSFER_HISTORY WHERE SOURCE='目录同步'").Scan(&count); err != nil || count != 1 {
				t.Fatal(count, err)
			}
		})
	}
}

func TestManualRecognizedRemoteBindsAccountBeforeWorker(t *testing.T) {
	f, api, source, _, _ := remoteSyncFixture(t, "rclone", true)
	api.manualRemote = &manualRemoteRun{
		actor:   "fixture",
		options: manualSyncOptions{ConfirmRemoteExclusive: true, ConfirmRemoteRecoveryCopy: true, ConfirmOldExecutorsStopped: true, ConfirmSourceRemoval: true},
		records: make(map[int64]manualRemoteRecord),
	}
	record, err := api.jobs.GetSync(t.Context(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.checkManualRecognition(t.Context(), record); err != nil {
		t.Fatal(err)
	}
	replacement := t.TempDir()
	if err := os.WriteFile(api.rclone.ConfigFile, []byte("[NASTOOL]\ntype = alias\nremote = "+replacement+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	err = api.runManualRecognition(t.Context(), f.path, record, []string{source})
	if err == nil {
		t.Fatal("worker accepted a different remote account")
	}
	jobs, err := api.jobs.List(t.Context())
	if err != nil || len(jobs) != 0 {
		t.Fatal(len(jobs), err)
	}
	entries, err := os.ReadDir(replacement)
	if err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
}

func TestManualRecognizedLocalEdition(t *testing.T) {
	const release = "Movie.2026.1080p"
	const slot = "Movie (2026)/Movie (2026)-1080p"
	for _, tc := range []struct {
		name, mode, ext, old string
		cover, replace       bool
	}{
		{"same-name", "copy", ".mkv", "old", true, true},
		{"new-extension", "link", ".mp4", "old", true, true},
		{"move", "move", ".mp4", "old", true, true},
		{"disabled", "move", ".mp4", "old", false, false},
		{"equal", "move", ".mkv", "original-media", true, false},
		{"larger", "copy", ".mp4", "already a larger version", true, false},
		{"softlink", "softlink", ".mp4", "old", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _, target, _ := organizationFixture(t)
			source := t.TempDir()
			quiet := time.Now().Add(-time.Hour)
			for _, ext := range []string{".mkv", ".zh.srt", ".mka"} {
				organizationFile(t, source, release+ext)
				if err := os.Chtimes(filepath.Join(source, release+ext), quiet, quiet); err != nil {
					t.Fatal(err)
				}
			}
			for ext, content := range map[string]string{tc.ext: tc.old, ".zh.srt": "old subtitle", ".mka": "old audio"} {
				organizationFile(t, target, slot+ext)
				if err := os.WriteFile(filepath.Join(target, slot+ext), []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := config.NewStore(f.path).Update(map[string]any{"security.api_key": "edition-test", "media.filesize_cover": tc.cover}); err != nil {
				t.Fatal(err)
			}
			if _, err := f.db.Exec("INSERT INTO CONFIG_SYNC_PATHS(ID,SOURCE,MODE,RENAME,ENABLED) VALUES(7,?,?,1,1)", source, tc.mode); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{"/api/v1/sync/directory/run?sid=7", "/api/v1/sync/run"} {
				api := monitorRebuild(t, f)
				r := httptest.NewRequest("GET", path, nil)
				r.Header.Set("Authorization", "Bearer edition-test")
				w := httptest.NewRecorder()
				f.handler.ServeHTTP(w, r)
				if w.Code != 200 {
					t.Fatal(w.Code, w.Body.String())
				}
				waitManualService(f)
				jobs, err := api.jobs.List(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				assertOrganizationMoveBytes(t, filepath.Join(target, slot+".zh.srt"), "old subtitle")
				if !tc.replace {
					if len(jobs) != 0 {
						t.Fatal(jobs)
					}
					assertOrganizationMoveBytes(t, filepath.Join(target, slot+tc.ext), tc.old)
					assertOrganizationMoveBytes(t, filepath.Join(source, release+".mkv"), "original-media")
					if tc.ext != ".mkv" {
						if _, err := os.Lstat(filepath.Join(target, slot+".mkv")); !os.IsNotExist(err) {
							t.Fatal(err)
						}
					}
					continue
				}
				if len(jobs) != 1 || jobs[0].State != "completed" {
					t.Fatal(jobs)
				}
				for _, ext := range []string{".mkv", ".zh(1).srt", ".mka"} {
					assertOrganizationMoveBytes(t, filepath.Join(target, slot+ext), "original-media")
				}
				if tc.ext != ".mkv" {
					if _, err := os.Lstat(filepath.Join(target, slot+tc.ext)); !os.IsNotExist(err) {
						t.Fatal(err)
					}
				}
				if tc.mode == "move" {
					if _, err := os.Lstat(filepath.Join(source, release+".mkv")); !os.IsNotExist(err) {
						t.Fatal(err)
					}
				} else {
					src, err := os.Stat(filepath.Join(source, release+".mkv"))
					if err != nil {
						t.Fatal(err)
					}
					dst, err := os.Stat(filepath.Join(target, slot+".mkv"))
					if err != nil || os.SameFile(src, dst) != (tc.mode == "link") {
						t.Fatal(err)
					}
				}
				var history int
				if err := f.db.QueryRow("SELECT COUNT(*) FROM TRANSFER_HISTORY WHERE SOURCE='目录同步'").Scan(&history); err != nil || history != 1 {
					t.Fatal(history, err)
				}
			}
		})
	}
}

func TestManualRecognizedEditionHistoryRecovery(t *testing.T) {
	f, _, target, _ := organizationFixture(t)
	source := t.TempDir()
	const file = "Movie.2026.1080p.mkv"
	const old = "Movie (2026)/Movie (2026)-1080p.mp4"
	organizationFile(t, source, file)
	quiet := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(source, file), quiet, quiet); err != nil {
		t.Fatal(err)
	}
	organizationFile(t, target, old)
	if err := os.WriteFile(filepath.Join(target, old), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := config.NewStore(f.path).Update(map[string]any{"media.filesize_cover": true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec("INSERT INTO CONFIG_SYNC_PATHS(ID,SOURCE,DEST,RENAME,MODE,ENABLED) VALUES(7,?,?,1,'copy',1)", source, target); err != nil {
		t.Fatal(err)
	}
	sourceRestoreDenyHistory(t, f)
	monitorRebuild(t, f)
	resp := nativeJSONRequest(f.handler, "POST", "/do", f.token, `{"cmd":"sch","data":{"item":"sync"}}`)
	if resp.Code != 200 {
		t.Fatal(resp.Code, resp.Body.String())
	}
	waitManualService(f)
	api := monitorRebuild(t, f)
	jobs, err := api.jobs.List(t.Context())
	if err != nil || len(jobs) != 1 || jobs[0].State != "needs_review" {
		t.Fatal(jobs, err)
	}
	job := jobs[0]
	stage := organizationMoveStage(target, job, 0)
	assertOrganizationMoveBytes(t, filepath.Join(stage, "previous"), "old")
	assertOrganizationMoveBytes(t, filepath.Join(target, job.Items[0].Target), "original-media")
	if _, err := f.db.Exec("DROP TRIGGER deny_restore_history"); err != nil {
		t.Fatal(err)
	}
	status, done, body := organizationJobRequest(t, f, job.ID, "resume-publication")
	if status != 200 || done.State != "completed" {
		t.Fatal(status, body)
	}
	if _, err := os.Lstat(stage); !os.IsNotExist(err) {
		t.Fatal("unexpected private stage", err)
	}
	var history int
	if err := f.db.QueryRow("SELECT COUNT(*) FROM TRANSFER_HISTORY").Scan(&history); err != nil || history != 1 {
		t.Fatal(history, err)
	}
	assertOrganizationMoveBytes(t, filepath.Join(source, file), "original-media")
}

func TestManualRecognizedRemoteEdition(t *testing.T) {
	const release = "Movie.2026.1080p"
	const slot = "Movie (2026)/Movie (2026)-1080p"
	for _, mode := range []string{"miniocopy", "minio", "rclonecopy", "rclone"} {
		t.Run(mode, func(t *testing.T) {
			f, source, _, _ := organizationFixture(t)
			var cfg config.Config
			var put func(string, string)
			var read func(string) (string, bool)
			root := "/bucket/library"
			isMinio := strings.HasPrefix(mode, "minio")
			if isMinio {
				s, c := minioHTTP(t, f)
				cfg = c
				put = func(rel, data string) { s.Put("bucket/library/"+rel, []byte(data)) }
				read = func(rel string) (string, bool) { b, found := s.Get("bucket/library/" + rel); return string(b), found }
			} else {
				api, logical, physical := remoteAutomationHTTP(t, f)
				root = logical
				cfg = config.Config{ApplicationConfigPath: f.path, DisableLegacy: true, RcloneConfigFile: api.rclone.ConfigFile, RcloneBinary: api.rclone.Binary}
				put = func(rel, data string) {
					p := filepath.Join(physical, rel)
					if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(p, []byte(data), 0600); err != nil {
						t.Fatal(err)
					}
				}
				read = func(rel string) (string, bool) {
					b, err := os.ReadFile(filepath.Join(physical, rel))
					if err != nil && !os.IsNotExist(err) {
						t.Fatal(err)
					}
					return string(b), err == nil
				}
			}
			if _, err := f.db.Exec("INSERT INTO CONFIG_SYNC_PATHS(ID,SOURCE,DEST,MODE,RENAME,ENABLED) VALUES(7,?,?,?,1,1)", source, root, mode); err != nil {
				t.Fatal(err)
			}
			isMove := mode == "minio" || mode == "rclone"
			ext := ".mkv"
			flags := "confirmRemoteExclusive=true&confirmRemoteRecoveryCopy=true&confirmOldExecutorsStopped=true"
			if isMove {
				ext = ".mp4"
				flags += "&confirmSourceRemoval=true"
			}
			put(slot+ext, "old")
			files := []string{".mkv"}
			if isMinio {
				files = append(files, ".en.srt", ".mka")
				put(slot+".en.srt", "sub")
				put(slot+".mka", "audio")
			}
			old := time.Now().Add(-time.Hour)
			for _, ext := range files {
				organizationFile(t, source, release+ext)
				if err := os.Chtimes(filepath.Join(source, release+ext), old, old); err != nil {
					t.Fatal(err)
				}
			}
			run := func(endpoint string) {
				t.Helper()
				var err error
				f.handler, err = buildHandler(cfg, f.transport, &f.runner)
				if err != nil {
					t.Fatal(err)
				}
				r := httptest.NewRequest("GET", endpoint, nil)
				r.Header.Set("Authorization", "Bearer native-services-secret")
				w := httptest.NewRecorder()
				f.handler.ServeHTTP(w, r)
				if w.Code != 200 {
					t.Fatal(w.Code, w.Body.String())
				}
				waitManualService(f)
			}
			if err := config.NewStore(f.path).Update(map[string]any{"media.filesize_cover": false}); err != nil {
				t.Fatal(err)
			}
			run("/api/v1/sync/directory/run?sid=7&" + flags)
			if jobs, err := f.runner.organizer.jobs.List(t.Context()); err != nil || len(jobs) != 0 {
				t.Fatal(jobs, err)
			}
			if got, _ := read(slot + ext); got != "old" {
				t.Fatal("cover disabled", got)
			}
			if err := config.NewStore(f.path).Update(map[string]any{"media.filesize_cover": true}); err != nil {
				t.Fatal(err)
			}
			run("/api/v1/sync/run?" + flags)
			run("/api/v1/sync/directory/run?sid=7&" + flags)
			jobs, err := f.runner.organizer.jobs.List(t.Context())
			if err != nil || len(jobs) != 1 || jobs[0].State != "completed" {
				t.Fatal("jobs", jobs, err)
			}
			for _, it := range jobs[0].Items {
				data, ok := read(it.Target)
				if !ok || data != "original-media" {
					t.Fatal(it.Target, data)
				}
				_, err := os.Lstat(filepath.Join(source, it.Source))
				if isMove && !os.IsNotExist(err) || !isMove && err != nil {
					t.Fatal(it.Source, err)
				}
				if it.Kind == "media" {
					if data, ok := read(filepath.Join(it.Proof.Remote.Stage, "previous")); !ok || data != "old" {
						t.Fatal("old recovery copy", data)
					}
				}
			}
			if isMinio {
				for rel, want := range map[string]string{".en.srt": "sub", ".en(1).srt": "original-media", ".mka": "original-media"} {
					if got, _ := read(slot + rel); got != want {
						t.Fatal(rel, got)
					}
				}
			}
			if isMove {
				if _, ok := read(slot + ext); ok {
					t.Fatal("old extension remains")
				}
			}
			var count int
			if err := f.db.QueryRow("SELECT COUNT(*) FROM TRANSFER_HISTORY WHERE SOURCE='目录同步'").Scan(&count); err != nil || count != 1 {
				t.Fatal(count, err)
			}
		})
	}
}

func TestSelectedDirectoriesRejectsIncompleteSelectionBeforeStarting(t *testing.T) {
	f, source, target, _ := directSyncFixture(t, "copy")
	for _, row := range []struct {
		route, body, token string
		status             int
	}{
		{"/api/v1/organization/sync/run", `{"sid":["7"]}`, "fake", 401},
		{"/api/v1/organization/sync/run", `{"sid":[]}`, f.token, 400},
		{"/api/v1/organization/sync/run", `{}`, f.token, 400},
		{"/do", `{"cmd":"run_directory_sync","data":{"sid":[7,"1.2"]}}`, f.token, 400},
		{"/do", `{"cmd":"run_directory_sync","data":{"sid":["7","9223372036854775807"]}}`, f.token, 404},
	} {
		w := nativeJSONRequest(f.handler, "POST", row.route, row.token, row.body)
		if w.Code != row.status {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if entries, err := os.ReadDir(target); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
	if _, err := f.db.Exec("UPDATE CONFIG_SYNC_PATHS SET ENABLED=0"); err != nil {
		t.Fatal(err)
	}
	w := nativeJSONRequest(f.handler, "POST", "/do", f.token, `{"cmd":"run_directory_sync","data":{"sid":[]}}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if entries, err := os.ReadDir(target); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
	w = nativeJSONRequest(f.handler, "POST", "/do", f.token, `{"cmd":"run_directory_sync","data":{"sid":[7,"7"]}}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var count int
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		if err := f.db.QueryRow("SELECT COUNT(*) FROM SYNC_HISTORY").Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count == 4 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if count != 4 {
		t.Fatal(count)
	}
	assertOrganizationMoveBytes(t, filepath.Join(source, "misc/readme.txt"), "original-media")
	assertOrganizationMoveBytes(t, filepath.Join(target, "misc/readme.txt"), "original-media")
}

func TestSelectedDirectoriesRecognizedInMixedDeployment(t *testing.T) {
	f, _, _, _ := organizationFixture(t)
	source := t.TempDir()
	file := "Movie.2026.1080p.mkv"
	organizationFile(t, source, file)
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(source, file), old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec("INSERT INTO CONFIG_SYNC_PATHS(ID,SOURCE,MODE,RENAME,ENABLED) VALUES(7,?,'copy',1,0)", source); err != nil {
		t.Fatal(err)
	}
	var err error
	f.handler, err = buildHandler(config.Config{ApplicationConfigPath: f.path, LegacyBackendURL: "http://legacy.invalid"}, f.transport, &f.runner)
	if err != nil {
		t.Fatal(err)
	}
	w := nativeJSONRequest(f.handler, "POST", "/api/v1/organization/sync/run", f.token, `{"sid":["7"]}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	waitManualService(f)
	jobs, err := f.runner.mediaSync.manualJobs.organizer.jobs.List(t.Context())
	if err != nil || len(jobs) != 1 || jobs[0].State != "completed" || len(jobs[0].Items) != 1 {
		t.Fatal(jobs, err)
	}
	assertOrganizationMoveBytes(t, filepath.Join(jobs[0].Definition.TargetRoot, jobs[0].Items[0].Target), "original-media")
}
