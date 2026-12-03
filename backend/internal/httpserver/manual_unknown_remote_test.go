package httpserver

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/config"
)

func unknownSyncFixture(t *testing.T) (*subscriptionRunFixture, string) {
	t.Helper()
	f, source, _, _ := organizationFixture(t)
	f.transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() != "tmdb.test" {
			t.Fatal(r.URL.Hostname())
		}
		return jsonResponse(r, `{"results":[]}`), nil
	})
	return f, source
}

func runRemoteUnknownSync(t *testing.T, f *subscriptionRunFixture) {
	t.Helper()
	w := nativeJSONRequest(f.handler, "POST", "/do", f.token, `{"cmd":"sch","data":{"item":"sync","confirmRemoteExclusive":true,"confirmRemoteRecoveryCopy":true,"confirmOldExecutorsStopped":true,"confirmSourceRemoval":true}}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	waitManualService(f)
}

func TestManualRecognizedRemoteUnknown(t *testing.T) {
	for _, mode := range []string{"miniocopy", "minio", "rclonecopy", "rclone"} {
		t.Run(mode, func(t *testing.T) {
			f, source := unknownSyncFixture(t)
			var cfg config.Config
			var read func(string) string
			var put func(string, string)
			root := "/bucket/unknown"
			if strings.HasPrefix(mode, "minio") {
				s, c := minioHTTP(t, f)
				cfg = c
				read = func(key string) string {
					v, _ := s.Get(strings.TrimPrefix(filepath.Join(root, key), "/"))
					return string(v)
				}
				put = func(key, value string) { s.Put(strings.TrimPrefix(filepath.Join(root, key), "/"), []byte(value)) }
			} else {
				api, _, physical := remoteAutomationHTTP(t, f)
				cfg = config.Config{ApplicationConfigPath: f.path, DisableLegacy: true, RcloneBinary: api.rclone.Binary, RcloneConfigFile: api.rclone.ConfigFile}
				root = "/rclone-auto/unknown"
				base := filepath.Join(filepath.Dir(physical), "unknown")
				read = func(key string) string { v, _ := os.ReadFile(filepath.Join(base, key)); return string(v) }
				put = func(key, value string) {
					p := filepath.Join(base, key)
					if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(p, []byte(value), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			move := mode == "minio" || mode == "rclone"
			// Cover both the per-record path and the default unknown library.
			override := root
			if move {
				override = ""
				if err := config.NewStore(f.path).Update(map[string]any{"media.unknown_path": root}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := f.db.Exec("INSERT INTO CONFIG_SYNC_PATHS(ID,SOURCE,UNKNOWN,RENAME,MODE,ENABLED) VALUES(7,?,?,1,?,1)", source, override, mode); err != nil {
				t.Fatal(err)
			}
			old := time.Now().Add(-time.Hour)
			files := []string{"Release/Unknown.2026.mkv", "Release/Existing.2026.mkv", "Release/Unknown.2026.en.srt"}
			for _, rel := range files {
				organizationFile(t, source, rel)
				if err := os.Chtimes(filepath.Join(source, rel), old, old); err != nil {
					t.Fatal(err)
				}
			}
			put(files[1], "previous content")
			run := func() {
				t.Helper()
				var err error
				f.handler, err = buildHandler(cfg, f.transport, &f.runner)
				if err != nil {
					t.Fatal(err)
				}
				runRemoteUnknownSync(t, f)
			}
			run()
			run()
			jobs, err := f.runner.organizer.jobs.List(t.Context())
			if err != nil || len(jobs) != 1 {
				t.Fatal(len(jobs), err)
			}
			j := jobs[0]
			if j.State != "completed" || len(j.Items) != 1 || j.Items[0].Target != files[0] || j.Items[0].TMDBID != "" || j.Sync.Unrecognized != files[0] {
				t.Fatal(j.State, j.Items, j.Sync)
			}
			if read(files[0]) != "original-media" || read(files[1]) != "previous content" || read(files[2]) != "" {
				t.Fatal("unknown destination contents")
			}
			for i, rel := range files {
				_, err := os.Stat(filepath.Join(source, rel))
				if move && i == 0 {
					if !os.IsNotExist(err) {
						t.Fatal(rel, err)
					}
				} else if err != nil {
					t.Fatal(rel, err)
				}
			}
			var count int
			checks := map[string]int{
				"SELECT COUNT(*) FROM TRANSFER_UNKNOWN WHERE STATE='N'": 2,
				"SELECT COUNT(*) FROM TRANSFER_BLACKLIST":               1,
			}
			var hasHistory bool
			if err := f.db.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='TRANSFER_HISTORY')").Scan(&hasHistory); err != nil {
				t.Fatal(err)
			}
			if hasHistory {
				checks["SELECT COUNT(*) FROM TRANSFER_HISTORY"] = 0
			}
			for query, want := range checks {
				if err := f.db.QueryRow(query).Scan(&count); err != nil || count != want {
					t.Fatal(query, count, err)
				}
			}
		})
	}
}

func TestManualRecognizedRemoteUnknownRecoversPublication(t *testing.T) {
	f, source := unknownSyncFixture(t)
	s, cfg := minioHTTP(t, f)
	name := "Movie.2026.mkv"
	file := filepath.Join(source, name)
	organizationFile(t, source, name)
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(file, old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec("INSERT INTO CONFIG_SYNC_PATHS(ID,SOURCE,DEST,UNKNOWN,RENAME,MODE,ENABLED) VALUES(7,?,'/bucket/library','/bucket/missing',1,'minio',1)", file); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join("bucket/missing", filepath.Base(source), name)
	s.FailNextWrite(key, true, 500)
	runRemoteUnknownSync(t, f)
	jobs, err := f.runner.organizer.jobs.List(t.Context())
	if err != nil || len(jobs) != 1 || jobs[0].State == "completed" {
		t.Fatal(jobs, err)
	}
	id := jobs[0].ID
	assertOrganizationMoveBytes(t, file, "original-media")
	f.handler, err = buildHandler(cfg, f.transport, &f.runner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec("UPDATE CONFIG_SYNC_PATHS SET UNKNOWN='/bucket/changed' WHERE ID=7"); err != nil {
		t.Fatal(err)
	}
	status, _, _ := remoteHTTPAction(t, f, id, "resume-publication")
	if status < 400 {
		t.Fatal("resumed under changed destination", status)
	}
	if _, err := f.db.Exec("UPDATE CONFIG_SYNC_PATHS SET UNKNOWN='/bucket/missing' WHERE ID=7"); err != nil {
		t.Fatal(err)
	}
	status, j, body := remoteHTTPAction(t, f, id, "resume-publication")
	if status != 200 || j.State != "completed" {
		t.Fatal(status, j.State, body)
	}
	bytes, ok := s.Get(key)
	if !ok || string(bytes) != "original-media" {
		t.Fatal("publication missing")
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestManualRecognizedRemoteUnknownDisc(t *testing.T) {
	f, source := unknownSyncFixture(t)
	s, _ := minioHTTP(t, f)
	disc := "Release/Movie.2026.1080p"
	files := organizationDiscTree(t, source, disc)
	// Directory contents go under the original parent. Preserve a pre-existing
	// member, even when this selection requests moving the other members.
	prefix := "bucket/unknown/Release"
	retain := "readme.txt"
	s.Put(filepath.Join(prefix, retain), []byte("older"))
	if _, err := f.db.Exec("INSERT INTO CONFIG_SYNC_PATHS(ID,SOURCE,DEST,UNKNOWN,RENAME,MODE,ENABLED) VALUES(7,?,'/bucket/library','/bucket/unknown',1,'minio',1)", source); err != nil {
		t.Fatal(err)
	}
	runRemoteUnknownSync(t, f)
	jobs, err := f.runner.organizer.jobs.List(t.Context())
	if err != nil || len(jobs) != 1 || jobs[0].State != "completed" || len(jobs[0].Items) != len(files)-1 {
		t.Fatal(jobs, err)
	}
	for _, rel := range files {
		member, err := filepath.Rel(disc, rel)
		if err != nil {
			t.Fatal(err)
		}
		b, exists := s.Get(filepath.Join(prefix, member))
		if !exists {
			t.Fatal("missing member", member)
		}
		if member == retain {
			if string(b) != "older" {
				t.Fatal("overwritten member")
			}
			assertOrganizationMoveBytes(t, filepath.Join(source, rel), "original-media")
			continue
		}
		if string(b) != "original-media" {
			t.Fatal(member)
		}
		if _, err := os.Stat(filepath.Join(source, rel)); !os.IsNotExist(err) {
			t.Fatal(rel, err)
		}
	}
}
