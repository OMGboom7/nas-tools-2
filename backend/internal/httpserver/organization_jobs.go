package httpserver

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
	"github.com/0xforee/nas-tools/backend/internal/organization"
	"github.com/0xforee/nas-tools/backend/internal/remotestore"
)

func (api organizationAPI) jobsAuthorized(w http.ResponseWriter, r *http.Request) bool {
	if !api.authorize(w, r) {
		return false
	}
	if !api.pureGo || api.jobs == nil {
		writeAPIError(w, 501, 501, "native organization execution requires the Python backend to be disabled")
		return false
	}
	return true
}
func writeOrganizationError(w http.ResponseWriter, err error) {
	if errors.Is(err, downloaderconfig.ErrSeedingPolicy) {
		manualSubmissionError(w, err)
		return
	}
	status, message := 503, "organization operation failed; inspect the saved job state"
	if errors.Is(err, organization.ErrNotFound) {
		status, message = 404, "organization job not found"
	}
	if errors.Is(err, organization.ErrState) || errors.Is(err, organization.ErrClaimed) || errors.Is(err, organization.ErrPath) {
		status, message = 409, "organization state or configuration changed; review the job before any retry"
	}
	if errors.Is(err, organization.ErrMode) {
		status, message = 422, "selected organization mode is unavailable on this filesystem or with current permissions; no mode fallback was performed"
	}
	if errors.Is(err, remotestore.ErrChanged) {
		status, message = 409, "reviewed remote configuration or content changed; inspect saved receipts"
	}
	if errors.Is(err, organization.ErrBusy) {
		status, message = 409, "organization operation is already active; refresh its saved state instead of retrying execution"
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		status, message = 504, "organization operation was interrupted; inspect its saved state"
	}
	writeAPIError(w, status, status, message)
}
func (api organizationAPI) serveJobs(w http.ResponseWriter, r *http.Request) {
	if !api.jobsAuthorized(w, r) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	jobs, err := api.jobs.List(ctx)
	if err != nil {
		writeOrganizationError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"code": 0, "success": true, "data": jobs})
}
func (api organizationAPI) serveJob(w http.ResponseWriter, r *http.Request) {
	if !api.jobsAuthorized(w, r) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	job, err := api.jobs.Get(ctx, r.PathValue("id"))
	if err != nil {
		writeOrganizationError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"code": 0, "success": true, "data": job})
}
func (api organizationAPI) serveCreateJob(w http.ResponseWriter, r *http.Request) {
	if !api.jobsAuthorized(w, r) {
		return
	}
	var input struct {
		organizationPlanInput
		Fingerprint string `json:"fingerprint"`
	}
	if !decodeOrganizationRequest(w, r, &input, "invalid organization job request") {
		return
	}
	if !organization.SupportedMode(input.Mode) || len(input.Fingerprint) != 64 {
		writeAPIError(w, 400, 400, "a supported organization mode and the reviewed preview fingerprint are required")
		return
	}
	if input.Path == "" {
		input.Path = "."
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	plan, failure := api.plan(ctx, input.organizationPlanInput)
	if failure != nil {
		writeAPIError(w, failure.status, failure.status, failure.message)
		return
	}
	if plan.Fingerprint != input.Fingerprint {
		writeAPIError(w, 409, 409, "preview changed; generate and review a fresh preview")
		return
	}
	if len(plan.definition.Entries) == 0 {
		writeAPIError(w, 422, 422, "preview contains no available files")
		return
	}
	if plan.definition.Unknown != nil {
		if plan.Skipped != 0 {
			writeAPIError(w, 422, 422, "linked unknown scope contains skipped objects; do not mark a partially handled record complete")
			return
		}
		for _, item := range plan.Items {
			if item.Status != "available" {
				writeAPIError(w, 422, 422, "every media and companion in the linked unknown scope must be available")
				return
			}
		}
	}
	id, err := api.jobs.Create(ctx, plan.Fingerprint, plan.definition)
	if err != nil {
		writeOrganizationError(w, err)
		return
	}
	job, err := api.jobs.Get(ctx, id)
	if err != nil {
		writeOrganizationError(w, err)
		return
	}
	writeJSON(w, 201, map[string]any{"code": 0, "success": true, "data": job})
}

// Revalidate admin configuration before any write, not just the opaque root IDs
// supplied by the browser. Stored destinations never come from client payloads.
func (api organizationAPI) validateJob(ctx context.Context, job organization.Job) error {
	if err := api.jobs.VerifyLegacyMember(ctx, job.Definition); err != nil {
		return err
	}
	if err := api.jobs.VerifyRemoteExecution(ctx, job.Definition); err != nil {
		return err
	}
	if job.Download != nil {
		if err := api.downloadMonitorAuthorized(ctx); err != nil {
			return err
		}
	}
	if api.monitorGeneration != "" {
		if err := api.jobs.VerifyMonitorControl(ctx, api.monitorGeneration); err != nil {
			return err
		}
	}
	if err := api.validateJobConfiguration(ctx, job); err != nil {
		return err
	}
	if err := api.jobs.VerifyDownload(ctx, job); err != nil {
		return err
	}
	if job.Definition.Download != nil {
		if err := api.validateDownloadJob(ctx, job); err != nil {
			return err
		}
	}
	if err := api.jobs.VerifyUnknown(ctx, job); err != nil {
		return err
	}
	if err := api.jobs.VerifyHistory(ctx, job); err != nil {
		return err
	}
	if err := api.jobs.VerifySync(ctx, job); err != nil {
		return err
	}
	if job.Definition.Sync != nil {
		records, err := api.jobs.ListSync(ctx)
		if err != nil {
			return err
		}
		snapshot, err := api.service.configStore.Snapshot()
		if err != nil {
			return err
		}
		return validateDirectSyncGraph(job.Definition.Sync.Record, records, objectValue(snapshot["media"]))
	}
	return nil
}

func (api organizationAPI) validateJobConfiguration(ctx context.Context, job organization.Job) error {
	snapshot, err := api.service.configStore.Snapshot()
	if err != nil {
		return err
	}
	if organization.Digest(snapshot) != job.Definition.ConfigDigest {
		return organization.ErrState
	}
	if s := job.Definition.Sync; s != nil && s.Manual {
		api.manualRecord = s.Record.ID
	}
	roots, err := api.roots(ctx)
	if err != nil {
		return err
	}
	find := func(list []organizationRoot, id, path string, remote bool) bool {
		for _, root := range list {
			// Earlier anime roots shared TV's ID. Preserve existing reviewed jobs
			// at their exact saved physical root, never reinterpret their entries.
			if root.ID == id || root.Type == "ANIME" && subscriptionResourceKey("target:"+root.Path+":TV") == id {
				if remote {
					return filepath.Clean(root.Path) == path
				}
				if s := job.Definition.Sync; s != nil && s.SingleFile && root.ID == job.Definition.SourceID && root.Path == filepath.Clean(s.Record.Source) {
					root.Path = s.SourceDirectory()
				}
				canonical, err := filepath.EvalSymlinks(root.Path)
				return err == nil && canonical == path
			}
		}
		return false
	}
	targetValid := find(roots.Targets, job.Definition.TargetID, job.Definition.TargetRoot, job.Definition.Remote != nil)
	if m := job.Definition.DownloadMiss; m != nil {
		if subscriptionResourceKey("source:"+m.MappedRoot+":") != job.Definition.SourceID {
			return organization.ErrState
		}
		if m.Destination != "" {
			targetValid = validDownloadUnknownRoot(job.Definition, objectValue(snapshot["media"]))
		}
	}
	if s := job.Definition.Sync; s != nil && s.Unrecognized != "" {
		target, err := manualUnknownRoot(*s, objectValue(snapshot["media"]))
		targetValid = err == nil && job.Definition.Remote != nil && filepath.IsAbs(target) && filepath.Clean(target) == job.Definition.TargetRoot && job.Definition.TargetID == subscriptionResourceKey("unknown:"+job.TargetRoot)
	}
	if !find(roots.Sources, job.Definition.SourceID, job.Definition.SourceRoot, false) || !targetValid {
		return organization.ErrState
	}
	if job.Definition.Remote != nil {
		return api.remoteFactory(job.Mode).Validate(*job.Definition.Remote)
	}
	return nil
}

func (api organizationAPI) serveJobAction(w http.ResponseWriter, r *http.Request) {
	if !api.jobsAuthorized(w, r) {
		return
	}
	action := r.PathValue("action")
	if action != "execute" && action != "reconcile" && action != "cancel" && action != "resume-move" && action != "resume-publication" && action != "abandon-unpublished" && action != "reconcile-unknown" && action != "detach-unknown" && action != "restore-source" && action != "close-remote" {
		writeAPIError(w, 404, 404, "organization action not found")
		return
	}
	// Execution requires an explicit confirmation of stable, completed source
	// files. This is a manual action, not proof from the downloader API.
	var input struct {
		Confirm                    bool   `json:"confirm"`
		ConfirmSourceRemoval       bool   `json:"confirmSourceRemoval"`
		ConfirmRestoreSource       bool   `json:"confirmRestoreSource"`
		ConfirmDiscardStaging      bool   `json:"confirmDiscardStaging"`
		ConfirmOldExecutorsStopped bool   `json:"confirmOldExecutorsStopped"`
		ConfirmDetachUnknown       bool   `json:"confirmDetachUnknown"`
		ConfirmRemoteExclusive     bool   `json:"confirmRemoteExclusive"`
		ConfirmRemoteRecoveryCopy  bool   `json:"confirmRemoteRecoveryCopy"`
		ReviewFingerprint          string `json:"reviewFingerprint"`
		Reason                     string `json:"reason"`
	}
	if !decodeOrganizationRequest(w, r, &input, "invalid organization confirmation") {
		return
	}
	if !input.Confirm {
		writeAPIError(w, 400, 400, "explicit confirmation is required")
		return
	}
	if action == "abandon-unpublished" && (!input.ConfirmDiscardStaging || !input.ConfirmOldExecutorsStopped) {
		writeAPIError(w, 400, 400, "separate staging-disposal consent and confirmation that old executors are stopped are required")
		return
	}
	if action == "restore-source" && (!input.ConfirmRestoreSource || !input.ConfirmOldExecutorsStopped || len(input.ReviewFingerprint) != 64 || input.Reason == "" || len(input.Reason) > 512) {
		writeAPIError(w, 400, 400, "reviewed source evidence, separate restoration consent, stopped writers and reason are required")
		return
	}
	if action == "detach-unknown" && (!input.ConfirmDetachUnknown || len(input.ReviewFingerprint) != 64 || input.Reason == "" || len(input.Reason) > 512) {
		writeAPIError(w, 400, 400, "explicit detach confirmation, reviewed snapshot and reason are required")
		return
	}
	if action == "close-remote" && (!input.ConfirmOldExecutorsStopped || input.Reason == "" || len(input.Reason) > 512) {
		writeAPIError(w, 400, 400, "stopped executors and a closure reason are required; no remote objects will be deleted")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), organization.ExecutionTimeout)
	defer cancel()
	job, err := api.jobs.Get(ctx, r.PathValue("id"))
	if err != nil {
		writeOrganizationError(w, err)
		return
	}
	if organization.RemoteMode(job.Mode) && (action == "execute" || action == "reconcile" || action == "resume-move" || action == "resume-publication") {
		if !input.ConfirmRemoteExclusive || !input.ConfirmRemoteRecoveryCopy || !input.ConfirmOldExecutorsStopped {
			writeAPIError(w, 400, 400, "separate exclusive-remote/non-atomic publication, retained recovery-copy and stopped-writer confirmations are required")
			return
		}
		claims, authErr := api.auth.service.VerifyToken(r.Header.Get("Authorization"))
		if authErr != nil {
			writeAPIError(w, 401, 401, "authorization expired")
			return
		}
		api.remoteApproval = organization.RemoteApproval{Actor: claims.Username, Origin: organization.EditionWorkflow(job.Definition), Created: time.Now().UTC().Format(time.RFC3339Nano), Exclusive: true, RecoveryCopy: true}
	}
	if action == "resume-move" && !organization.MoveMode(job.Definition.Mode) {
		writeOrganizationError(w, organization.ErrState)
		return
	}
	if organization.MoveMode(job.Definition.Mode) && (action == "execute" || action == "resume-move" || action == "resume-publication") && !input.ConfirmSourceRemoval {
		writeAPIError(w, 400, 400, "separate source-removal confirmation is required for moving files")
		return
	}
	if job.Download != nil {
		batchGuard, err := api.jobs.AcquireJob(ctx, "download-completion:"+organization.DownloadTaskKey(job.Download.DownloaderID, job.Download.Task.ID))
		if err != nil {
			writeOrganizationError(w, err)
			return
		}
		defer batchGuard.Close()
	}
	if job.LegacyBatch != nil {
		batchGuard, err := api.jobs.AcquireJob(ctx, "legacy-batch:"+job.LegacyBatch.ID)
		if err != nil {
			writeOrganizationError(w, err)
			return
		}
		defer batchGuard.Close()
		batch, err := api.jobs.GetLegacyBatch(ctx, job.LegacyBatch.ID)
		if err != nil {
			writeOrganizationError(w, err)
			return
		}
		negative := action == "cancel" || action == "restore-source" || action == "abandon-unpublished" || action == "close-remote"
		if action == "detach-unknown" || negative && batch.State != "closing" || !negative && action != "reconcile-unknown" && (batch.State == "closing" || batch.State == "closed") {
			writeAPIError(w, 409, 409, "use the full legacy batch to stop/review its scope before disposition; individual actions cannot release sibling claims")
			return
		}
	}
	guard, err := api.jobs.AcquireJob(ctx, job.ID)
	if err != nil {
		writeOrganizationError(w, err)
		return
	}
	defer guard.Close()
	// The first read only established consent requirements. Reload under the
	// guard so a competing completed/cancelled operation cannot leave stale state.
	job, err = api.jobs.Get(ctx, job.ID)
	if err != nil {
		writeOrganizationError(w, err)
		return
	}
	if action == "restore-source" {
		claims, authErr := api.auth.service.VerifyToken(r.Header.Get("Authorization"))
		if authErr != nil {
			writeAPIError(w, 401, 401, "authorization expired")
			return
		}
		err = api.jobs.RestoreSource(ctx, job, input.ReviewFingerprint, claims.Username, input.Reason, func() error { return api.validateSourceRestoreConfiguration(ctx, job, claims.Username) })
	} else if action == "close-remote" {
		claims, authErr := api.auth.service.VerifyToken(r.Header.Get("Authorization"))
		if authErr != nil {
			writeAPIError(w, 401, 401, "authorization expired")
			return
		}
		err = api.validateSourceRestoreConfiguration(ctx, job, claims.Username)
		if err == nil {
			err = api.jobs.CloseRemoteJob(ctx, job, claims.Username, input.Reason)
		}
	} else if action == "cancel" {
		err = api.jobs.Cancel(ctx, job.ID)
	} else if action == "reconcile-unknown" {
		err = api.resolveUnknown(ctx, job)
	} else if action == "detach-unknown" {
		claims, authErr := api.auth.service.VerifyToken(r.Header.Get("Authorization"))
		if authErr != nil {
			writeAPIError(w, 401, 401, "authorization token is invalid or expired")
			return
		}
		err = api.jobs.DetachUnknown(ctx, job, input.ReviewFingerprint, claims.Username, input.Reason)
	} else if action == "abandon-unpublished" {
		if job.Remote != nil {
			writeOrganizationError(w, organization.ErrMode)
			return
		}
		err = api.validateJobConfiguration(ctx, job)
		if err == nil {
			err = api.jobs.AbandonUnpublished(ctx, job, func() error { return api.validateJobConfiguration(ctx, job) })
		}
	} else {
		err = api.validateJob(ctx, job)
		if err == nil {
			if job.State == "abandoning" || job.State == "abandoned" || job.State == organization.SourceRestoring || job.State == organization.SourceRestored || job.State == "remote_closed" {
				err = organization.ErrState
			} else if organization.RemoteMode(job.Mode) {
				err = api.runRemoteJob(ctx, job, action)
			} else if action == "resume-move" {
				err = api.resumeMove(ctx, job)
			} else if action == "resume-publication" {
				err = api.resumePublication(ctx, job)
			} else {
				err = api.runJob(ctx, job, action == "reconcile")
			}
		}
	}
	if err == nil && action != "cancel" && action != "abandon-unpublished" && action != "detach-unknown" && action != "restore-source" && action != "close-remote" {
		err = api.resolveUnknown(ctx, job)
	}
	if err != nil {
		writeOrganizationError(w, err)
		return
	}
	job, err = api.jobs.Get(ctx, job.ID)
	if err != nil {
		writeOrganizationError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"code": 0, "success": true, "data": job})
}

func (api organizationAPI) runJob(ctx context.Context, job organization.Job, reconcile bool) error {
	if organization.RemoteMode(job.Mode) {
		action := "execute"
		if reconcile {
			action = "reconcile"
		}
		return api.runRemoteJob(ctx, job, action)
	}
	finish := api.progress.begin(job.ID)
	defer finish()
	ctx, close, err := api.guardSeedingMove(ctx, job)
	if err != nil {
		return err
	}
	defer close()
	if !organization.SupportedMode(job.Definition.Mode) || job.State == "cancelled" || job.State == organization.SourceRestoring || job.State == organization.SourceRestored {
		return organization.ErrState
	}
	for _, item := range job.Items {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if item.State == "completed" {
			continue
		}
		if reconcile {
			// A published target alone does not prove source disposition. This
			// action must never rename or remove any source/recovery objects.
			if job.Definition.Mode == "move" {
				continue
			}
			if item.State != "prepared" {
				continue
			}
			if err := organization.VerifyPublished(ctx, job.Definition, item.Entry, item.Proof); err != nil {
				continue
			}
			if err := api.jobs.Complete(ctx, job, item); err != nil {
				return err
			}
			_ = organization.Cleanup(job.Definition, item.Entry, item.Proof)
			continue
		}
		// An uncertain item is held forever, never re-copied because a request
		// disconnected or a process restarted. Only positive proof completes it.
		if item.State != "planned" {
			return organization.ErrState
		}
		claimed, err := api.jobs.Claim(ctx, job.ID, item.Index)
		if err != nil {
			return err
		}
		if !claimed {
			return organization.ErrState
		}
		// A stop/configuration change may race the claim. Recheck before the
		// transfer creates even an empty destination or private staging anchor.
		if err := api.validateJob(ctx, job); err != nil {
			persist, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = api.jobs.RecordError(persist, job.ID, item.Index)
			cancel()
			return err
		}
		prepare := func(p organization.Proof) error {
			if err := api.validateJob(ctx, job); err != nil {
				return err
			}
			return api.jobs.Prepare(ctx, job.ID, item.Index, p)
		}
		staging := func(p organization.Proof) error {
			if err := api.validateJob(ctx, job); err != nil {
				return err
			}
			return api.jobs.Stage(ctx, job.ID, item.Index, p)
		}
		transfer := organization.TransferJournaled
		if job.Definition.Mode == "move" {
			transfer = organization.PrepareMoveTargetJournaled
		}
		proof, err := transfer(ctx, job.Definition, item.Entry, organization.TempName(job.ID, item.Index), staging, prepare)
		if err == nil {
			item.Proof = proof
			if job.Definition.Mode == "move" {
				item.State = "prepared"
				err = api.finishMove(ctx, job, item)
			} else {
				err = organization.VerifyPublished(ctx, job.Definition, item.Entry, proof)
			}
		}
		if err == nil && job.Definition.Mode != "move" {
			err = api.jobs.Complete(ctx, job, item)
		}
		if err != nil {
			persist, persistCancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = api.jobs.RecordError(persist, job.ID, item.Index)
			persistCancel()
			return err
		}
		if job.Definition.Mode != "move" {
			_ = organization.Cleanup(job.Definition, item.Entry, proof)
		}
	}
	return nil
}

func (api organizationAPI) finishMove(ctx context.Context, job organization.Job, item organization.JobItem) error {
	ctx, close, err := api.guardSeedingMove(ctx, job)
	if err != nil {
		return err
	}
	defer close()
	if err := api.validateJob(ctx, job); err != nil {
		return err
	}
	if item.State == "prepared" {
		p, err := organization.PrepareMove(ctx, job.Definition, item.Entry, item.Proof, organization.MoveHoldName(job.ID, item.Index))
		if err != nil {
			return err
		}
		if err = api.jobs.BeginMove(ctx, job.ID, item.Index, p); err != nil {
			return err
		}
		item.Proof, item.State = p, "moving"
	}
	if item.State != "moving" && item.State != "quarantined" {
		return organization.ErrState
	}
	if err := organization.ContinueMove(ctx, job.Definition, item.Entry, item.Proof, item.State == "quarantined", func() error {
		if err := api.validateJob(ctx, job); err != nil {
			return err
		}
		return api.jobs.MarkQuarantined(ctx, job.ID, item.Index, item.Proof)
	}); err != nil {
		return err
	}
	if err := api.validateJob(ctx, job); err != nil {
		return err
	}
	if err := api.jobs.Complete(ctx, job, item); err != nil {
		return err
	}
	// Reload the receipt, including when another confirmed request committed
	// history first. Never infer cleanup from a stale in-memory item.
	current, err := api.jobs.Get(ctx, job.ID)
	if err != nil {
		return err
	}
	return api.cleanupMove(ctx, current, current.Items[item.Index])
}

func (api organizationAPI) cleanupMove(ctx context.Context, job organization.Job, item organization.JobItem) error {
	ctx, close, err := api.guardSeedingMove(ctx, job)
	if err != nil {
		return err
	}
	defer close()
	if item.State != "completed" {
		return organization.ErrState
	}
	if item.Reason == "" {
		return nil
	}
	if err := api.validateJob(ctx, job); err != nil {
		return err
	}
	if item.Reason == organization.MoveSourceCleanupPending {
		if err := organization.CleanupMovedSource(ctx, job.Definition, item.Entry, item.Proof); err != nil {
			return err
		}
		if err := api.jobs.AdvanceMoveCleanup(ctx, job.ID, item.Index, item.Proof, true); err != nil {
			return err
		}
		item.Reason = organization.MoveTargetCleanupPending
	}
	if item.Reason != organization.MoveTargetCleanupPending {
		return organization.ErrState
	}
	if err := organization.CleanupMoveTarget(ctx, job.Definition, item.Entry, item.Proof); err != nil {
		return err
	}
	return api.jobs.AdvanceMoveCleanup(ctx, job.ID, item.Index, item.Proof, false)
}

func (api organizationAPI) resumeMove(ctx context.Context, job organization.Job) error {
	if !organization.MoveMode(job.Definition.Mode) || job.State == "cancelled" || job.State == "remote_closed" {
		return organization.ErrState
	}
	for _, item := range job.Items {
		if err := ctx.Err(); err != nil {
			return err
		}
		if item.State == "planned" {
			// Never start new items from recovery.
			continue
		}
		var err error
		if item.State == "completed" {
			err = api.cleanupMove(ctx, job, item)
		} else {
			err = api.finishMove(ctx, job, item)
		}
		if err != nil {
			persist, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = api.jobs.RecordError(persist, job.ID, item.Index)
			cancel()
			return err
		}
	}
	return nil
}

func (api organizationAPI) resumePublication(ctx context.Context, job organization.Job) error {
	ctx, close, err := api.guardSeedingMove(ctx, job)
	if err != nil {
		return err
	}
	defer close()
	if !organization.SupportedMode(job.Definition.Mode) || job.State == "cancelled" {
		return organization.ErrState
	}
	for _, item := range job.Items {
		if err := ctx.Err(); err != nil {
			return err
		}
		if item.State == "planned" || item.State == "completed" {
			continue
		}
		if item.State != "prepared" {
			return organization.ErrState
		}
		err := organization.PublishPrepared(ctx, job.Definition, item.Entry, item.Proof, func() error {
			if err := api.validateJob(ctx, job); err != nil {
				return err
			}
			return api.jobs.VerifyPrepared(ctx, job.ID, item.Index, item.Proof)
		})
		if err == nil {
			if job.Definition.Mode == "move" {
				var current organization.Job
				current, err = api.jobs.Get(ctx, job.ID)
				if err == nil {
					latest := current.Items[item.Index]
					if latest.State == "completed" {
						err = api.cleanupMove(ctx, current, latest)
					} else {
						err = api.finishMove(ctx, current, latest)
					}
				}
			} else {
				if err = api.validateJob(ctx, job); err == nil {
					err = api.jobs.Complete(ctx, job, item)
				}
				if err == nil {
					_ = organization.Cleanup(job.Definition, item.Entry, item.Proof)
				}
			}
		}
		if err != nil {
			persist, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = api.jobs.RecordError(persist, job.ID, item.Index)
			cancel()
			return err
		}
	}
	return nil
}
