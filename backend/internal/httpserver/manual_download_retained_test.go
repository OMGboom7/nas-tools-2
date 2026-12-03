package httpserver

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/organization"
	"github.com/0xforee/nas-tools/backend/internal/testutil/s3test"
)

func TestManualDownloadRetainsExisting(t *testing.T)  { testDownloadRetainsExisting(t, false) }
func TestDownloadMonitorRetainsExisting(t *testing.T) { testDownloadRetainsExisting(t, true) }

func observeLibraryDownload(t *testing.T, f *subscriptionRunFixture, restart func(), lost bool) time.Time {
	t.Helper()
	c := enableDownloadMonitorScope(t, f, downloadMonitorInput{IDs: []string{"1"}, IncludeExisting: true, UseLibraryPolicy: true})
	if !c.Lease.UseLibraryPolicy {
		t.Fatal("library policy not saved")
	}
	now := time.Now()
	downloadMonitorTick(t, f, now)
	restart()
	err := f.runner.organizer.downloadMonitorTick(t.Context(), now.Add(31*time.Second))
	if (err != nil) != lost {
		t.Fatal(err, downloadMonitorEvents(t, f))
	}
	return now
}

func testDownloadRetainsExisting(t *testing.T, automatic bool) {
	for _, tc := range []struct {
		mode, client      string
		disc, cover, lost bool
	}{
		{"copy", "qbittorrent", false, false, true}, {"move", "qbittorrent", false, true, false},
		{"softlink", "transmission", false, true, false}, {"link", "aria2", true, true, false},
		{"rclonecopy", "qbittorrent", false, false, false}, {"rclone", "transmission", true, true, true},
		{"miniocopy", "qbittorrent", true, false, false}, {"minio", "aria2", false, true, true},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			f, source, target, wire := downloadMonitorFixture(t, tc.client, tc.mode, false)
			cfg := config.Config{ApplicationConfigPath: f.path, DisableLegacy: true}
			var s3 *s3test.Server
			switch organization.RemoteDriver(tc.mode) {
			case "minio":
				s3, cfg = minioHTTP(t, f)
			case "rclone":
				api, _, physical := remoteAutomationHTTP(t, f)
				target = physical
				cfg.RcloneBinary, cfg.RcloneConfigFile = api.rclone.Binary, api.rclone.ConfigFile
			}
			if err := config.NewStore(f.path).Update(map[string]any{"media.filesize_cover": tc.cover}); err != nil {
				t.Fatal(err)
			}
			restart := func() {
				t.Helper()
				var err error
				f.handler, err = buildHandler(cfg, f.transport, &f.runner)
				if err != nil {
					t.Fatal(err)
				}
			}
			restart()
			if tc.disc {
				wire.batch.files = organizationDiscTree(t, source, "Movie.2026.1080p")
			}
			input := downloadCompletionInput{"1", downloadTaskID(tc.client)}
			fresh, failure := f.runner.organizer.planDownload(t.Context(), input, "admin")
			if failure != nil || len(fresh.Plans) != 1 {
				t.Fatal(failure, fresh.Plans)
			}
			slot := fresh.Plans[0].definition.Entries[0].Target
			keep := strings.TrimSuffix(slot, filepath.Ext(slot)) + ".mp4"
			if tc.disc {
				keep = filepath.Join(slot, "existing.bdmv")
			}
			bytes := "old"
			if tc.cover && tc.mode != "softlink" {
				bytes = "old version larger than the download"
			}
			if s3 != nil {
				s3.Put("bucket/library/"+keep, []byte(bytes))
			} else {
				organizationFile(t, target, keep)
				if err := os.WriteFile(filepath.Join(target, keep), []byte(bytes), 0600); err != nil {
					t.Fatal(err)
				}
			}
			move := organization.MoveMode(tc.mode)
			wire.manualPause = !automatic
			wire.batch.lostAck = tc.lost
			flags := map[string]bool{"confirmOldExecutorsStopped": true, "confirmSourceRemoval": move, "confirmPauseTasks": move, "confirmTaskRemoval": move || tc.client == "aria2", "confirmExclusiveLabels": tc.client == "transmission", "confirmRemoteExclusive": true, "confirmRemoteRecoveryCopy": true}
			batch := func() organization.DownloadBatch {
				t.Helper()
				b, err := f.runner.organizer.jobs.FindDownloadBatch(t.Context(), "1", input.TaskID)
				if err != nil {
					t.Fatal(err)
				}
				return b
			}
			var now time.Time
			if automatic {
				now = observeLibraryDownload(t, f, restart, tc.lost)
			} else {
				manualTransferRequest(t, f, false, flags, 200)
			}
			b := batch()
			if b.Origin.UseLibraryPolicy != automatic {
				t.Fatal("incorrect policy in batch", b.Origin)
			}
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
			if automatic {
				downloadMonitorTick(t, f, now.Add(75*time.Second))
			} else {
				manualTransferRequest(t, f, true, flags, 200)
			}
			b = batch()
			if b.State != "completed" || b.RetainedFiles != len(wire.batch.files) || len(b.Omitted) != 0 || b.Expected != 0 || len(b.Jobs) != 0 || wire.batch.markCalls+wire.batch.removeCalls != 1 {
				t.Fatal(b, wire)
			}
			for _, file := range wire.batch.files {
				assertOrganizationMoveBytes(t, filepath.Join(source, file), "original-media")
			}
			if s3 != nil {
				if data, ok := s3.Get("bucket/library/" + keep); !ok || string(data) != bytes {
					t.Fatal(keep)
				}
			} else {
				assertOrganizationMoveBytes(t, filepath.Join(target, keep), bytes)
			}
			var count int
			if err := f.db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='TRANSFER_HISTORY'").Scan(&count); err != nil {
				t.Fatal(err)
			}
			if count == 0 {
				return
			}
			if err := f.db.QueryRow("SELECT COUNT(*) FROM TRANSFER_HISTORY WHERE SOURCE='下载完成整理'").Scan(&count); err != nil || count != 0 {
				t.Fatal(count, err)
			}
		})
	}
}

func TestManualDownloadMixedRetainedAndMoved(t *testing.T) {
	testDownloadMixedRetainedAndMoved(t, false)
}
func TestDownloadMonitorMixedRetainedAndMoved(t *testing.T) {
	testDownloadMixedRetainedAndMoved(t, true)
}

func testDownloadMixedRetainedAndMoved(t *testing.T, automatic bool) {
	for _, stem := range []string{"Show.S01E01", "Movie.2026.720p"} {
		t.Run(stem, func(t *testing.T) {
			f, source, target, wire := downloadMonitorFixture(t, "qbittorrent", "move", false)
			input := downloadCompletionInput{"1", completionHash}
			review, fail := f.runner.organizer.planDownload(t.Context(), input, "admin")
			if fail != nil {
				t.Fatal(fail)
			}
			slot := review.Plans[0].definition.Entries[0].Target
			organizationFile(t, target, slot)
			if err := config.NewStore(f.path).Update(map[string]any{"media.tv_path": t.TempDir()}); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{stem + ".mkv", stem + ".en.srt"} {
				organizationFile(t, source, name)
				age := time.Now().Add(-time.Hour)
				if err := os.Chtimes(filepath.Join(source, name), age, age); err != nil {
					t.Fatal(err)
				}
				wire.batch.files = append(wire.batch.files, name)
			}
			flags := map[string]bool{"confirmOldExecutorsStopped": true, "confirmSourceRemoval": true, "confirmTaskRemoval": true, "confirmPauseTasks": true}
			if automatic {
				observeLibraryDownload(t, f, func() { monitorRebuild(t, f) }, false)
			} else {
				manualTransferRequest(t, f, false, flags, 200)
			}
			b, err := f.runner.organizer.jobs.FindDownloadBatch(t.Context(), "1", completionHash)
			if err != nil || b.State != "completed" || b.RetainedFiles != 2 || len(b.Jobs) != 1 || b.Expected != 1 || wire.batch.removeCalls != 1 {
				t.Fatal(b, err)
			}
			for i, file := range wire.batch.files {
				if i < 2 {
					assertOrganizationMoveBytes(t, filepath.Join(source, file), "original-media")
				} else if _, err := os.Stat(filepath.Join(source, file)); !errors.Is(err, os.ErrNotExist) {
					t.Fatal(file, err)
				}
			}
			var n int
			if err := f.db.QueryRow("SELECT COUNT(*) FROM TRANSFER_HISTORY WHERE SOURCE='下载完成整理' AND SOURCE_FILENAME=?", wire.batch.files[0]).Scan(&n); err != nil || n != 0 {
				t.Fatal(n, err)
			}
			if err := f.db.QueryRow("SELECT COUNT(*) FROM TRANSFER_HISTORY WHERE SOURCE='下载完成整理' AND SOURCE_FILENAME=?", stem+".mkv").Scan(&n); err != nil || n != 1 {
				t.Fatal(n, err)
			}
		})
	}
}

func TestManualDownloadRetainedResultDetectsChangedTarget(t *testing.T) {
	f, source, _, wire := downloadMonitorFixture(t, "qbittorrent", "miniocopy", false)
	s3, _ := minioHTTP(t, f)
	api := *f.runner.organizer
	api.manualDownload = true
	ctx := t.Context()
	input := downloadCompletionInput{"1", completionHash}
	review, fail := api.planDownload(ctx, input, "admin")
	if fail != nil {
		t.Fatal(fail)
	}
	key := "bucket/library/" + review.Plans[0].definition.Entries[0].Target
	s3.Put(key, []byte("first"))
	review, fail = api.planDownload(ctx, input, "admin")
	if fail != nil {
		t.Fatal(fail)
	}
	b, err := api.reserveDownload(ctx, review)
	if err != nil {
		t.Fatal(err)
	}
	action := downloadBatchRequest{actor: "admin", Confirm: true, ConfirmOldExecutorsStopped: true, ConfirmRemoteExclusive: true, ConfirmRemoteRecoveryCopy: true}
	if err := api.executeDownloadBatch(ctx, b, action); err != nil {
		t.Fatal(err)
	}
	b, err = api.jobs.GetDownloadBatch(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	r, err := api.reviewDownloadResult(ctx, b, "admin")
	if err != nil {
		t.Fatal(err)
	}
	action.Fingerprint = r.Fingerprint
	s3.Put(key, []byte("other"))
	if err := api.finalizeDownloadBatch(ctx, b, action); err == nil {
		t.Fatal("changed retained object accepted")
	}
	if wire.batch.markCalls+wire.batch.removeCalls != 0 {
		t.Fatal(wire)
	}
	assertOrganizationMoveBytes(t, filepath.Join(source, wire.batch.files[0]), "original-media")
}

func TestManualDownloadRetainedLinkAndReservation(t *testing.T) {
	f, source, target, wire := downloadMonitorFixture(t, "qbittorrent", "softlink", false)
	api := *f.runner.organizer
	api.manualDownload = true
	input := downloadCompletionInput{"1", completionHash}
	ctx := t.Context()
	review, fail := api.planDownload(ctx, input, "admin")
	if fail != nil {
		t.Fatal(fail)
	}
	entry := review.Plans[0].definition.Entries[0]
	link := filepath.Join(target, entry.Target)
	if err := os.MkdirAll(filepath.Dir(link), 0700); err != nil {
		t.Fatal(err)
	}
	realSource, err := filepath.EvalSymlinks(filepath.Join(source, entry.Source))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realSource, link); err != nil {
		t.Fatal(err)
	}
	review, fail = api.planDownload(ctx, input, "admin")
	if fail != nil || len(review.Plans) != 1 {
		t.Fatal(fail)
	}
	d := review.Plans[0].definition
	incomplete := d
	incomplete.Retained = append([]organization.RetainedDownload{}, d.Retained...)
	incomplete.Retained[0].Files = incomplete.Retained[0].Files[:1]
	for _, invalid := range [][]organization.Definition{{incomplete}, {d, d}} {
		if _, _, err := api.jobs.BeginDownloadBatch(ctx, review.Fingerprint, review.origin, invalid, review.Omitted); !errors.Is(err, organization.ErrState) {
			t.Fatal("unaccounted or duplicated file accepted", err)
		}
	}
	b, defs, err := api.jobs.BeginDownloadBatch(ctx, review.Fingerprint, review.origin, []organization.Definition{d}, review.Omitted)
	if err != nil || len(defs) != 0 {
		t.Fatal(b, defs, err)
	}
	monitorRebuild(t, f)
	code, r, body := downloadReservationReviewHTTP(t, f, b, "resume retained edition")
	if code != 200 || len(r.Missing) != 0 {
		t.Fatal(code, body)
	}
	code, b, body = downloadBatchActionHTTP(t, f, b, "recover-reservation", reservationConsent(r))
	if code != 200 || b.Expected != 0 || b.State != "ready" {
		t.Fatal(code, body)
	}
	if err := api.executeDownloadBatch(ctx, b, downloadBatchRequest{actor: "admin", Confirm: true}); err != nil {
		t.Fatal(err)
	}
	b, err = api.jobs.GetDownloadBatch(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	result, err := api.reviewDownloadResult(ctx, b, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(source, wire.batch.files[1]), link); err != nil {
		t.Fatal(err)
	}
	if err := api.finalizeDownloadBatch(ctx, b, downloadBatchRequest{actor: "admin", Confirm: true, Fingerprint: result.Fingerprint}); err == nil || wire.batch.markCalls != 0 {
		t.Fatal("changed library symlink accepted")
	}
}

func TestDownloadMonitorEarlierLeaseKeepsExistingConflictForReview(t *testing.T) {
	f, source, target, wire := downloadMonitorFixture(t, "qbittorrent", "copy", false)
	if err := config.NewStore(f.path).Update(map[string]any{"media.filesize_cover": true}); err != nil {
		t.Fatal(err)
	}
	r, failure := f.runner.organizer.planDownload(t.Context(), downloadCompletionInput{"1", completionHash}, "admin")
	if failure != nil {
		t.Fatal(failure)
	}
	slot := r.Plans[0].definition.Entries[0].Target
	organizationFile(t, target, slot)
	if err := os.WriteFile(filepath.Join(target, slot), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	c := downloadMonitorEnable(t, f, true, false)
	if c.Lease.UseLibraryPolicy {
		t.Fatal("old request expanded scope")
	}
	now := time.Now()
	downloadMonitorTick(t, f, now)
	monitorRebuild(t, f)
	if err := f.runner.organizer.downloadMonitorTick(t.Context(), now.Add(31*time.Second)); err == nil {
		t.Fatal("old lease accepted overwrite")
	}
	if _, err := f.runner.organizer.jobs.FindDownloadBatch(t.Context(), "1", completionHash); !errors.Is(err, organization.ErrNotFound) {
		t.Fatal(err)
	}
	if wire.batch.markCalls+wire.batch.removeCalls != 0 {
		t.Fatal("conflict wrote downloader result")
	}
	assertOrganizationMoveBytes(t, filepath.Join(target, slot), "old")
	assertOrganizationMoveBytes(t, filepath.Join(source, wire.batch.files[0]), "original-media")
}
