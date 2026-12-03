package httpserver

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/organization"
	"github.com/0xforee/nas-tools/backend/internal/testutil/s3test"
)

func TestManualDownloadUnknown(t *testing.T) {
	for _, tc := range []struct {
		name, client, mode                       string
		destination, disc, occupied, mixed, lost bool
	}{
		{"register", "qbittorrent", "move", false, false, false, false, true},
		{"existing", "qbittorrent", "copy", true, false, true, false, false},
		{"mixed", "qbittorrent", "move", true, false, false, true, false},
		{"disc", "qbittorrent", "copy", true, true, false, false, false},
		{"link", "transmission", "link", true, false, false, false, false},
		{"softlink", "aria2", "softlink", true, false, false, false, false},
		{"rclone-copy", "qbittorrent", "rclonecopy", true, false, false, false, false},
		{"rclone-move", "transmission", "rclone", true, true, false, false, true},
		{"minio-copy", "qbittorrent", "miniocopy", true, true, false, false, false},
		{"minio-move", "aria2", "minio", true, false, false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, source, _, wire := downloadMonitorFixture(t, tc.client, tc.mode, false)
			cfg := config.Config{ApplicationConfigPath: f.path, DisableLegacy: true}
			dest := ""
			var physical string
			var s3 *s3test.Server
			if tc.destination {
				switch organization.RemoteDriver(tc.mode) {
				case "rclone":
					api, _, lib := remoteAutomationHTTP(t, f)
					cfg.RcloneBinary, cfg.RcloneConfigFile = api.rclone.Binary, api.rclone.ConfigFile
					dest = "/rclone-auto/missed"
					physical = filepath.Join(filepath.Dir(lib), "missed")
				case "minio":
					s3, cfg = minioHTTP(t, f)
					dest = "/bucket/missed"
				default:
					dest = filepath.Join(t.TempDir(), "missing", "inbox")
					physical = dest
				}
				if err := config.NewStore(f.path).Update(map[string]any{"media.unknown_path": dest}); err != nil {
					t.Fatal(err)
				}
			}
			base := f.transport
			f.transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Hostname() == "tmdb.test" && strings.Contains(strings.ToLower(r.URL.Query().Get("query")), "unknown") {
					return jsonResponse(r, `{"results":[]}`), nil
				}
				return base.RoundTrip(r)
			})
			restart := func() {
				t.Helper()
				var err error
				f.handler, err = buildHandler(cfg, f.transport, &f.runner)
				if err != nil {
					t.Fatal(err)
				}
			}
			restart()
			if tc.name == "register" {
				eventHookEnableHTTP(t, f)
			}
			keep := append([]string{}, wire.batch.files...)
			media := "Release/Unknown.2026.mkv"
			if tc.disc {
				media = "Release/Unknown.2026"
				wire.batch.files = organizationDiscTree(t, source, media)
			} else {
				wire.batch.files = []string{media, "Release/Unknown.2026.en.srt"}
				for _, name := range wire.batch.files {
					organizationFile(t, source, name)
					age := time.Now().Add(-time.Hour)
					if err := os.Chtimes(filepath.Join(source, name), age, age); err != nil {
						t.Fatal(err)
					}
				}
			}
			files := append([]string{}, wire.batch.files...)
			if tc.mixed {
				wire.batch.files = append(wire.batch.files, keep...)
			}
			existing := filepath.Join(physical, "Release", "Unknown.2026.mkv")
			if tc.occupied {
				organizationFile(t, physical, "Release/Unknown.2026.mkv")
				if err := os.WriteFile(existing, []byte("old"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			wire.manualPause = true
			wire.batch.lostAck = tc.lost
			move := organization.MoveMode(tc.mode)
			flags := map[string]bool{"confirmOldExecutorsStopped": true, "confirmSourceRemoval": move, "confirmTaskRemoval": true, "confirmPauseTasks": move, "confirmExclusiveLabels": true, "confirmRemoteExclusive": true, "confirmRemoteRecoveryCopy": true}
			manualTransferRequest(t, f, false, flags, 200)
			batch := func() organization.DownloadBatch {
				t.Helper()
				b, err := f.runner.organizer.jobs.FindDownloadBatch(t.Context(), "1", downloadTaskID(tc.client))
				if err != nil {
					t.Fatal(err)
				}
				return b
			}
			b := batch()
			if tc.lost {
				if b.State != "result_pending" {
					t.Fatal(b.State, b.Reason)
				}
				restart()
				code, _, body := downloadBatchActionHTTP(t, f, b, "reconcile-result", downloadBatchRequest{Confirm: true})
				if code != 200 {
					t.Fatal(code, body)
				}
			}
			restart()
			manualTransferRequest(t, f, true, flags, 200)
			b = batch()
			if b.State != "completed" || b.UnknownMedia != 1 || wire.batch.markCalls+wire.batch.removeCalls != 1 || (wire.batch.removeCalls == 1) != (tc.client == "aria2") {
				t.Fatal(b, wire)
			}
			var count int
			if err := f.db.QueryRow("SELECT COUNT(*) FROM TRANSFER_UNKNOWN WHERE PATH=? AND STATE='N' AND MODE=? AND DEST=''", filepath.Join(source, media), organization.ModeLabel(tc.mode)).Scan(&count); err != nil || count != 1 {
				t.Fatal(media, count, err)
			}
			if err := f.db.QueryRow("SELECT COUNT(*) FROM GO_BUSINESS_EVENTS WHERE KIND='transfer_fail' AND REFERENCE=? AND TITLE='【1 个文件入库失败】'", "classic-transfer:"+b.ID+":-1").Scan(&count); err != nil || count != 1 {
				t.Fatal(count, err)
			}
			if tc.name == "register" {
				if err := f.db.QueryRow("SELECT COUNT(*) FROM GO_EVENT_WEBHOOK_OUTBOX WHERE TYPE='transfer.fail' AND REFERENCE=?", b.ID).Scan(&count); err != nil || count != 1 {
					t.Fatal(count, err)
				}
			}
			for _, file := range files {
				published := tc.destination && !tc.occupied && (file == media || tc.disc)
				if published {
					relative, err := organization.UnknownFileName(source, media, file)
					if err != nil {
						t.Fatal(err)
					}
					if s3 != nil {
						data, ok := s3.Get("bucket/missed/" + relative)
						if !ok || string(data) != "original-media" {
							t.Fatal(relative)
						}
					} else {
						assertOrganizationMoveBytes(t, filepath.Join(physical, relative), "original-media")
					}
				}
				if move && published {
					if _, err := os.Lstat(filepath.Join(source, file)); !errors.Is(err, os.ErrNotExist) {
						t.Fatal(file, err)
					}
				} else {
					assertOrganizationMoveBytes(t, filepath.Join(source, file), "original-media")
				}
			}
			if tc.occupied {
				assertOrganizationMoveBytes(t, existing, "old")
			}
			if tc.mixed {
				if err := f.db.QueryRow("SELECT COUNT(*) FROM TRANSFER_HISTORY WHERE SOURCE='下载完成整理'").Scan(&count); err != nil || count != 1 {
					t.Fatal(count, err)
				}
			}
		})
	}
}

func TestManualDownloadUnknownNeedsCompletedLookupAndCurrentSource(t *testing.T) {
	f, source, _, wire := downloadMonitorFixture(t, "qbittorrent", "copy", false)
	base := f.transport
	lookupFailed := true
	f.transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() == "tmdb.test" {
			if lookupFailed {
				return nil, errors.New("temporary fixture outage")
			}
			return jsonResponse(r, `{"results":[]}`), nil
		}
		return base.RoundTrip(r)
	})
	monitorRebuild(t, f)
	flags := map[string]bool{"confirmOldExecutorsStopped": true}
	manualTransferRequest(t, f, false, flags, 200)
	api := *f.runner.organizer
	api.manualDownload = true
	ctx := t.Context()
	if _, err := api.jobs.FindDownloadBatch(ctx, "1", completionHash); !errors.Is(err, organization.ErrNotFound) {
		t.Fatal(err)
	}
	var n int
	if err := f.db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='TRANSFER_UNKNOWN'").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	lookupFailed = false
	input := downloadCompletionInput{"1", completionHash}
	r, fail := api.planDownload(ctx, input, "admin")
	if fail != nil {
		t.Fatal(fail)
	}
	if err := os.WriteFile(filepath.Join(source, wire.batch.files[0]), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := api.reserveDownload(ctx, r); err == nil {
		t.Fatal("changed selected file registered")
	}
	if err := f.db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='TRANSFER_UNKNOWN'").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if wire.batch.removeCalls+wire.batch.markCalls != 0 {
		t.Fatal(wire)
	}
}

func TestManualDownloadUnknownRecoveryAfterReservation(t *testing.T) {
	f, source, _, wire := downloadMonitorFixture(t, "qbittorrent", "copy", false)
	base := f.transport
	f.transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() == "tmdb.test" {
			return jsonResponse(r, `{"results":[]}`), nil
		}
		return base.RoundTrip(r)
	})
	dest := filepath.Join(t.TempDir(), "not-created")
	if err := config.NewStore(f.path).Update(map[string]any{"media.unknown_path": dest}); err != nil {
		t.Fatal(err)
	}
	monitorRebuild(t, f)
	api := *f.runner.organizer
	api.manualDownload = true
	ctx := t.Context()
	r, fail := api.planDownload(ctx, downloadCompletionInput{"1", completionHash}, "admin")
	if fail != nil {
		t.Fatal(fail)
	}
	d := r.Plans[0].definition
	b, _, err := api.jobs.BeginDownloadBatch(ctx, r.Fingerprint, r.origin, []organization.Definition{d}, r.Omitted)
	if err != nil {
		t.Fatal(err)
	}
	monitorRebuild(t, f)
	code, review, body := downloadReservationReviewHTTP(t, f, b, "continue exact unknown files")
	if code != 200 || len(review.Missing) != 1 {
		t.Fatal(code, body)
	}
	code, b, body = downloadBatchActionHTTP(t, f, b, "recover-reservation", reservationConsent(review))
	if code != 200 {
		t.Fatal(code, body)
	}
	if _, err := f.db.Exec("UPDATE TRANSFER_UNKNOWN SET STATE='Y' WHERE PATH=?", filepath.Join(source, wire.batch.files[0])); err != nil {
		t.Fatal(err)
	}
	code, _, _ = downloadBatchActionHTTP(t, f, b, "execute", downloadBatchRequest{Confirm: true})
	if code == 200 {
		t.Fatal("already manually resolved miss accepted")
	}
	if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	assertOrganizationMoveBytes(t, filepath.Join(source, wire.batch.files[0]), "original-media")
	if wire.batch.removeCalls+wire.batch.markCalls != 0 {
		t.Fatal(wire)
	}
}
