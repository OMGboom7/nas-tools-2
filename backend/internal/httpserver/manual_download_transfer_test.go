package httpserver

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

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

func TestManualDownloadTransfer(t *testing.T) {
	for _, tc := range []struct {
		kind, mode string
		modern     bool
	}{
		{"qbittorrent", "copy", false}, {"qbittorrent", "move", false}, {"transmission", "link", false},
		{"transmission", "move", true}, {"aria2", "softlink", false}, {"aria2", "move", false},
		{"qbittorrent", "rclonecopy", false}, {"transmission", "rclone", true},
		{"qbittorrent", "miniocopy", false}, {"aria2", "minio", false},
	} {
		t.Run(tc.kind+"_"+tc.mode, func(t *testing.T) {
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
			wire.manualPause = true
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
			for key, needed := range flags {
				if needed {
					flags[key] = false
					manualTransferRequest(t, f, false, flags, 409)
					flags[key] = true
				}
			}
			manualTransferRequest(t, f, tc.modern, flags, 200)
			b, err := f.runner.organizer.jobs.FindDownloadBatch(t.Context(), "1", downloadTaskID(tc.kind))
			if err != nil || b.State != "completed" || b.Origin.MonitorGeneration != "" || len(b.Jobs) != 1 {
				t.Fatal(b, err)
			}
			job, err := f.runner.organizer.jobs.Get(t.Context(), b.Jobs[0])
			if err != nil || len(job.Items) != 2 {
				t.Fatal(job, err)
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
			manualTransferRequest(t, f, !tc.modern, flags, 200)
			if wire.batch.markCalls+wire.batch.removeCalls != 1 || (wire.pauseCalls == 1) != flags["confirmPauseTasks"] {
				t.Fatal("duplicate or missing write", wire)
			}
		})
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
