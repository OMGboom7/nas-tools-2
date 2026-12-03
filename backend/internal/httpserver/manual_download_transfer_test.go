package httpserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/organization"
	"github.com/0xforee/nas-tools/backend/internal/testutil/s3test"
)

func manualTransferRequest(t *testing.T, f *subscriptionRunFixture, web bool, flags map[string]bool, want int) {
	t.Helper()
	if web {
		data := map[string]any{"item": "pttransfer"}
		for k, v := range flags {
			data[k] = v
		}
		body, _ := json.Marshal(map[string]any{"cmd": "sch", "data": data})
		r := nativeJSONRequest(f.handler, "POST", "/do", f.token, string(body))
		if r.Code != want {
			t.Fatal(r.Code, r.Body.String())
		}
	} else {
		v := url.Values{"item": {"pttransfer"}}
		for key, yes := range flags {
			if yes {
				v.Set(key, "true")
			}
		}
		r := performFormRequest(f.handler, manualServicePath, f.token, v)
		if r.Code != want {
			t.Fatal(r.Code, r.Body.String())
		}
	}
	waitManualService(f)
}

func TestManualDownloadTransfer(t *testing.T)          { testDownloadTransfer(t, false) }
func TestDownloadMonitorReplacesExisting(t *testing.T) { testDownloadTransfer(t, true) }

func testDownloadTransfer(t *testing.T, automatic bool) {
	for _, tc := range []struct {
		kind, mode string
		modern     bool
	}{
		{"qbittorrent", "copy", false}, {"qbittorrent", "move", false}, {"transmission", "link", false},
		{"transmission", "move", true}, {"aria2", "softlink", false}, {"aria2", "move", false},
		{"qbittorrent", "rclonecopy", false}, {"transmission", "rclone", true},
		{"qbittorrent", "miniocopy", false}, {"aria2", "minio", false},
	} {
		for _, previous := range []bool{false, true} {
			if automatic && !previous || previous && tc.mode == "softlink" {
				continue
			}
			name := tc.kind + "_" + tc.mode
			if previous {
				name += "_replace"
			}
			t.Run(name, func(t *testing.T) {
				f, source, target, wire := downloadMonitorFixture(t, tc.kind, tc.mode, tc.modern)
				cfg := config.Config{ApplicationConfigPath: f.path, DisableLegacy: true}
				restart := func() {
					t.Helper()
					var err error
					f.handler, err = buildHandler(cfg, f.transport, &f.runner)
					if err != nil {
						t.Fatal(err)
					}
				}
				var s3 *s3test.Server
				switch organization.RemoteDriver(tc.mode) {
				case "minio":
					s3, cfg = minioHTTP(t, f)
				case "rclone":
					api, _, physical := remoteAutomationHTTP(t, f)
					target = physical
					cfg.RcloneBinary, cfg.RcloneConfigFile = api.rclone.Binary, api.rclone.ConfigFile
					restart()
				}
				var oldMedia, oldSubtitle string
				if previous {
					if err := config.NewStore(f.path).Update(map[string]any{"media.filesize_cover": true}); err != nil {
						t.Fatal(err)
					}
					review, failure := f.runner.organizer.planDownload(t.Context(), downloadCompletionInput{"1", downloadTaskID(tc.kind)}, "admin")
					if failure != nil || len(review.Plans) != 1 {
						t.Fatal(failure)
					}
					for _, e := range review.Plans[0].definition.Entries {
						oldPath := e.Target
						if e.Kind == "media" {
							if organization.MoveMode(tc.mode) {
								oldPath = strings.TrimSuffix(oldPath, filepath.Ext(oldPath)) + ".mp4"
							}
							oldMedia = oldPath
						} else {
							oldSubtitle = oldPath
						}
						if s3 != nil {
							s3.Put("bucket/library/"+oldPath, []byte("old"))
						} else {
							organizationFile(t, target, oldPath)
							if err := os.WriteFile(filepath.Join(target, oldPath), []byte("old"), 0600); err != nil {
								t.Fatal(err)
							}
						}
					}
				}
				wire.manualPause = !automatic
				move := organization.MoveMode(tc.mode)
				if move && tc.kind == "qbittorrent" {
					wire.batch.opts.state = "stalledUP"
				}
				if move && tc.kind == "transmission" {
					wire.batch.opts.state = "seeding"
				}
				flags := map[string]bool{"confirmOldExecutorsStopped": true, "confirmPauseTasks": move && tc.kind != "aria2",
					"confirmSourceRemoval": move, "confirmTaskRemoval": move || tc.kind == "aria2", "confirmExclusiveLabels": tc.kind == "transmission" && !move,
					"confirmRemoteExclusive": organization.RemoteMode(tc.mode), "confirmRemoteRecoveryCopy": organization.RemoteMode(tc.mode)}
				var now time.Time
				if automatic {
					now = observeLibraryDownload(t, f, restart, false)
				} else {
					for key, needed := range flags {
						if needed {
							flags[key] = false
							manualTransferRequest(t, f, false, flags, 409)
							flags[key] = true
						}
					}
					manualTransferRequest(t, f, tc.modern, flags, 200)
				}
				b, err := f.runner.organizer.jobs.FindDownloadBatch(t.Context(), "1", downloadTaskID(tc.kind))
				if err != nil || b.State != "completed" || b.Origin.Manual == automatic || b.Origin.UseLibraryPolicy != automatic || (b.Origin.MonitorGeneration != "") != automatic || len(b.Jobs) != 1 {
					t.Fatal(b, err)
				}
				job, err := f.runner.organizer.jobs.Get(t.Context(), b.Jobs[0])
				if err != nil || len(job.Items) != 2 {
					t.Fatal(job, err)
				}
				if previous {
					if job.Definition.Entries[0].Previous == nil || job.Definition.Entries[0].Previous.Name != filepath.Base(oldMedia) {
						t.Fatal("missing reviewed edition", job.Definition.Entries)
					}
					if s3 != nil {
						if data, ok := s3.Get("bucket/library/" + oldSubtitle); !ok || string(data) != "old" {
							t.Fatal(oldSubtitle)
						}
						if _, ok := s3.Get("bucket/library/" + oldMedia); move && ok {
							t.Fatal(oldMedia)
						}
					} else {
						assertOrganizationMoveBytes(t, filepath.Join(target, oldSubtitle), "old")
						if _, err := os.Lstat(filepath.Join(target, oldMedia)); move && !os.IsNotExist(err) {
							t.Fatal(oldMedia, err)
						}
					}
				}
				for _, item := range job.Items {
					if s3 != nil {
						if data, ok := s3.Get("bucket/library/" + item.Target); !ok || string(data) != "original-media" {
							t.Fatal(item.Target)
						}
					} else {
						assertOrganizationMoveBytes(t, filepath.Join(target, item.Target), "original-media")
					}
					if move {
						if _, err := os.Lstat(filepath.Join(source, item.Source)); !os.IsNotExist(err) {
							t.Fatal(item.Source, err)
						}
					}
				}
				restart()
				if automatic {
					downloadMonitorTick(t, f, now.Add(75*time.Second))
				} else {
					manualTransferRequest(t, f, !tc.modern, flags, 200)
				}
				if wire.batch.markCalls+wire.batch.removeCalls != 1 || (wire.pauseCalls == 1) != flags["confirmPauseTasks"] {
					t.Fatal("duplicate or missing write", wire)
				}
			})
		}
	}
}

func TestManualDownloadLostPauseIsNotRepeated(t *testing.T) {
	f, source, _, wire := downloadMonitorFixture(t, "qbittorrent", "move", false)
	wire.manualPause, wire.lostPause = true, true
	wire.batch.opts.state = "stalledUP"
	flags := map[string]bool{"confirmOldExecutorsStopped": true, "confirmPauseTasks": true, "confirmSourceRemoval": true, "confirmTaskRemoval": true}
	manualTransferRequest(t, f, false, flags, 200)
	monitorRebuild(t, f)
	manualTransferRequest(t, f, true, flags, 200)
	b, err := f.runner.organizer.jobs.FindDownloadBatch(t.Context(), "1", completionHash)
	if err != nil || b.State != "needs_review" || wire.pauseCalls != 1 || wire.batch.removeCalls != 0 {
		t.Fatal(b, err, wire)
	}
	assertOrganizationMoveBytes(t, filepath.Join(source, "Movie.2026.1080p.mkv"), "original-media")
}

func TestManualDownloadTransferUIRequiresNativeExecutor(t *testing.T) {
	mixed, err := newHandler(config.Config{LegacyBackendURL: "http://legacy.invalid"}, roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("unexpected legacy request %s", r.URL)
		return nil, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	const path = "/api/v1/organization/downloads/run"
	r := performFormRequest(mixed, path, "test", url.Values{"item": {"pttransfer"}})
	if r.Code != 409 {
		t.Fatal(r.Code, r.Body.String())
	}
	f, _, _, _ := downloadMonitorFixture(t, "qbittorrent", "copy", false)
	r = performFormRequest(f.handler, path, "", url.Values{})
	if r.Code != 401 {
		t.Fatal(r.Code, r.Body.String())
	}
	guard, err := f.runner.organizer.jobs.AcquireJob(t.Context(), "native-download-monitor")
	if err != nil {
		t.Fatal(err)
	}
	r = performFormRequest(f.handler, path, f.token, url.Values{"confirmOldExecutorsStopped": {"true"}})
	guard.Close()
	if r.Code != 409 {
		t.Fatal(r.Code, r.Body.String())
	}
	r = performFormRequest(f.handler, path, f.token, url.Values{"confirmOldExecutorsStopped": {"true"}})
	waitManualService(f)
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	b, err := f.runner.organizer.jobs.FindDownloadBatch(t.Context(), "1", completionHash)
	if err != nil || b.State != "completed" {
		t.Fatal(b, err)
	}
}

func TestManualDownloadChangedEditionAfterPause(t *testing.T) {
	testDownloadChangedEditionAfterPause(t, false)
}
func TestDownloadMonitorChangedEditionAfterPause(t *testing.T) {
	testDownloadChangedEditionAfterPause(t, true)
}

func testDownloadChangedEditionAfterPause(t *testing.T, automatic bool) {
	f, source, target, wire := downloadMonitorFixture(t, "qbittorrent", "move", false)
	if err := config.NewStore(f.path).Update(map[string]any{"media.filesize_cover": true}); err != nil {
		t.Fatal(err)
	}
	review, failure := f.runner.organizer.planDownload(t.Context(), downloadCompletionInput{"1", completionHash}, "admin")
	if failure != nil || len(review.Plans) != 1 {
		t.Fatal(failure)
	}
	slot := review.Plans[0].definition.Entries[0].Target
	old := strings.TrimSuffix(slot, filepath.Ext(slot)) + ".mp4"
	organizationFile(t, target, old)
	writeOld := func(data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(target, old), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeOld("abc")
	wire.manualPause = !automatic
	wire.batch.opts.state = "stalledUP"
	wire.onPause = func() { writeOld("xyz") }
	if automatic {
		now := observeLibraryDownload(t, f, func() { monitorRebuild(t, f) }, true)
		downloadMonitorTick(t, f, now.Add(time.Minute))
		if _, err := f.runner.organizer.jobs.FindDownloadBatch(t.Context(), "1", completionHash); !errors.Is(err, organization.ErrNotFound) {
			t.Fatal(err)
		}
		if events := downloadMonitorEvents(t, f); len(events) != 1 || events[0].State != "needs_review" {
			t.Fatal(events)
		}
		if wire.pauseCalls != 1 || wire.batch.markCalls+wire.batch.removeCalls != 0 {
			t.Fatal(wire)
		}
		assertOrganizationMoveBytes(t, filepath.Join(target, old), "xyz")
		assertOrganizationMoveBytes(t, filepath.Join(source, wire.batch.files[0]), "original-media")
		return
	}
	flags := map[string]bool{"confirmOldExecutorsStopped": true, "confirmSourceRemoval": true, "confirmTaskRemoval": true, "confirmPauseTasks": true}
	for i := 0; i < 2; i++ {
		manualTransferRequest(t, f, i == 1, flags, 200)
		b, err := f.runner.organizer.jobs.FindDownloadBatch(t.Context(), "1", completionHash)
		if err != nil || b.State != "needs_review" || wire.pauseCalls != 1 || wire.batch.removeCalls != 0 || wire.batch.markCalls != 0 {
			t.Fatal(b, err, wire)
		}
		assertOrganizationMoveBytes(t, filepath.Join(target, old), "xyz")
		assertOrganizationMoveBytes(t, filepath.Join(source, "Movie.2026.1080p.mkv"), "original-media")
		if _, err := os.Lstat(filepath.Join(target, slot)); !os.IsNotExist(err) {
			t.Fatal(slot, err)
		}
		if i == 0 {
			monitorRebuild(t, f)
		}
	}
}

func TestManualDownloadConflictDoesNotSelectAnotherLibrary(t *testing.T) {
	f, source, target, wire := downloadMonitorFixture(t, "qbittorrent", "copy", false)
	second := t.TempDir()
	if err := config.NewStore(f.path).Update(map[string]any{"media.filesize_cover": true, "media.movie_path": []string{target, second}}); err != nil {
		t.Fatal(err)
	}
	api := *f.runner.organizer
	api.manualDownload = true
	review, failure := api.planDownload(t.Context(), downloadCompletionInput{"1", completionHash}, "admin")
	canonicalTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	if failure != nil || len(review.Plans) != 1 || review.Plans[0].definition.TargetRoot != canonicalTarget {
		t.Fatal(failure, review.Plans)
	}
	file := review.Plans[0].definition.Entries[0].Target
	for _, ext := range []string{".mkv", ".mp4"} {
		organizationFile(t, target, strings.TrimSuffix(file, filepath.Ext(file))+ext)
	}
	manualTransferRequest(t, f, false, map[string]bool{"confirmOldExecutorsStopped": true}, 200)
	if _, err := api.jobs.FindDownloadBatch(t.Context(), "1", completionHash); !errors.Is(err, organization.ErrNotFound) {
		t.Fatal(err)
	}
	files, err := os.ReadDir(second)
	if err != nil || len(files) != 0 || wire.batch.markCalls+wire.batch.removeCalls != 0 {
		t.Fatal(files, err, wire)
	}
	assertOrganizationMoveBytes(t, filepath.Join(source, "Movie.2026.1080p.mkv"), "original-media")
}

func TestManualDownloadResumeRemoteEditionReservation(t *testing.T) {
	testDownloadResumeRemoteEditionReservation(t, false)
}
func TestDownloadMonitorResumeRemoteEditionReservation(t *testing.T) {
	testDownloadResumeRemoteEditionReservation(t, true)
}

func testDownloadResumeRemoteEditionReservation(t *testing.T, automatic bool) {
	f, _, _, _ := downloadMonitorFixture(t, "qbittorrent", "miniocopy", false)
	s3, cfg := minioHTTP(t, f)
	if err := config.NewStore(f.path).Update(map[string]any{"media.filesize_cover": true}); err != nil {
		t.Fatal(err)
	}
	api := *f.runner.organizer
	actor := "admin"
	api.manualDownload = !automatic
	if automatic {
		c := enableDownloadMonitorScope(t, f, downloadMonitorInput{IDs: []string{"1"}, IncludeExisting: true, UseLibraryPolicy: true})
		api.editionGeneration = c.Lease.Generation
		actor = "monitor:" + c.Lease.Actor
	}
	input := downloadCompletionInput{"1", completionHash}
	review, failure := api.planDownload(t.Context(), input, actor)
	if failure != nil || len(review.Plans) != 1 {
		t.Fatal(failure)
	}
	key := "bucket/library/" + review.Plans[0].definition.Entries[0].Target
	s3.Put(key, []byte("old"))
	review, failure = api.planDownload(t.Context(), input, actor)
	if failure != nil || len(review.Plans) != 1 {
		t.Fatal(failure)
	}
	b, _, err := api.jobs.BeginDownloadBatch(t.Context(), review.Fingerprint, review.origin, []organization.Definition{review.Plans[0].definition}, review.Omitted)
	if err != nil {
		t.Fatal(err)
	}
	if automatic {
		if err := api.jobs.PauseDownloadMonitor(t.Context(), "fixture interruption"); err != nil {
			t.Fatal(err)
		}
	}
	f.handler, err = buildHandler(cfg, f.transport, &f.runner)
	if err != nil {
		t.Fatal(err)
	}
	code, r, body := downloadReservationReviewHTTP(t, f, b, "resume the saved manual task")
	if code != 200 || len(r.Missing) != 1 {
		t.Fatal(code, body)
	}
	code, b, body = downloadBatchActionHTTP(t, f, b, "recover-reservation", reservationConsent(r))
	if code != 200 || len(b.Jobs) != 1 {
		t.Fatal(code, body)
	}
	action := nativeJSONRequest(f.handler, "POST", "/api/v1/organization/jobs/"+b.Jobs[0]+"/execute", f.token, remoteConfirmJSON)
	if action.Code != 200 {
		t.Fatal(action.Code, action.Body.String())
	}
	j, err := api.jobs.Get(t.Context(), b.Jobs[0])
	if err != nil || j.State != "completed" {
		t.Fatal(j, err)
	}
	if data, ok := s3.Get(key); !ok || string(data) != "original-media" {
		t.Fatal(key, string(data))
	}
}
