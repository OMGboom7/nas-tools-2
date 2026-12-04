package httpserver

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/organization"
)

type manualDownloadOptions struct {
	manualSyncOptions
	ConfirmPauseTasks, ConfirmTaskRemoval, ConfirmExclusiveLabels, ConfirmOmitted bool
}

func (jobs *manualSyncJobs) startDownloadTransfer(ctx context.Context, actor string, options manualDownloadOptions) *recognitionFailure {
	jobs.mu.RLock()
	started := false
	defer func() {
		if !started {
			jobs.mu.RUnlock()
		}
	}()
	api := jobs.organizer
	if jobs.parent.Err() != nil || api == nil || !api.pureGo || api.jobs == nil {
		return &recognitionFailure{503, "下载整理服务不可用"}
	}
	// The automatic monitor takes the same process-independent lock before
	// discovering or pausing tasks, including before it has a batch receipt.
	guard, err := api.jobs.AcquireJob(ctx, "native-download-monitor")
	if errors.Is(err, organization.ErrBusy) {
		return &recognitionFailure{409, "下载整理正在运行"}
	}
	if err != nil {
		return &recognitionFailure{503, "无法取得下载整理任务锁"}
	}
	defer func() {
		if !started {
			guard.Close()
		}
	}()
	rows, err := api.service.downloaders.List(ctx)
	if err != nil {
		return &recognitionFailure{503, "无法读取下载器配置"}
	}
	var scopes []downloadMonitorReview
	for _, d := range rows {
		// The two cloud clients have no local transfer queue in the classic service.
		if !manualTransferEnabled(d) {
			continue
		}
		if !options.ConfirmOldExecutorsStopped {
			return &recognitionFailure{409, "请确认其他下载整理程序已停止"}
		}
		scope, failure := api.downloadMonitorScope(ctx, []string{strconv.FormatInt(d.ID, 10)}, false)
		if failure != nil {
			return failure
		}
		if failure := options.check(scope); failure != nil {
			return failure
		}
		scopes = append(scopes, scope)
	}
	started = true
	go func() {
		defer jobs.mu.RUnlock()
		defer guard.Close()
		run, cancel := context.WithTimeout(jobs.parent, 6*time.Hour)
		defer cancel()
		for _, scope := range scopes {
			id := scope.Lease.IDs[0]
			current, failure := api.downloadMonitorScope(run, scope.Lease.IDs, true, scope.Lease.Remote)
			if failure != nil || organization.Digest(current.Lease) != organization.Digest(scope.Lease) {
				slog.Warn("manual download enumeration failed or scope changed", "downloader", id)
				continue
			}
			for _, task := range current.Candidates[id] {
				if run.Err() != nil || !api.auth.service.IsAdministrator(actor) {
					return
				}
				if err := api.transferCompletedTask(run, scope, downloadCompletionInput{id, task}, actor, options, ""); err != nil {
					slog.Warn("manual download transfer requires review", "downloader", id, "task", task, "error", err)
				}
			}
		}
	}()
	return nil
}

func (options manualDownloadOptions) check(scope downloadMonitorReview) *recognitionFailure {
	if !options.ConfirmOldExecutorsStopped {
		return &recognitionFailure{409, "请确认其他下载整理程序已停止"}
	}
	if scope.NeedsSourceRemoval && !options.ConfirmSourceRemoval || scope.NeedsPauseTasks && !options.ConfirmPauseTasks {
		return &recognitionFailure{409, "移动整理需要确认移除源文件，并允许暂停需要停止做种的任务"}
	}
	if scope.NeedsTaskRemoval && !options.ConfirmTaskRemoval || scope.NeedsExclusiveLabels && !options.ConfirmExclusiveLabels {
		return &recognitionFailure{409, "请确认当前下载器所需的任务移除或标签独占写入"}
	}
	if scope.Lease.Remote != nil && (!options.ConfirmRemoteExclusive || !options.ConfirmRemoteRecoveryCopy) {
		return &recognitionFailure{409, "远端下载整理需要确认独占目标并保留恢复副本"}
	}
	return nil
}

func (api organizationAPI) transferCompletedTask(ctx context.Context, scope downloadMonitorReview, input downloadCompletionInput, actor string, options manualDownloadOptions, expectedEvidence string) error {
	api.manualDownload = true
	guard, err := api.jobs.AcquireJob(ctx, "download-completion:"+organization.DownloadTaskKey(input.DownloaderID, input.TaskID))
	if err != nil {
		return err
	}
	defer guard.Close()
	if _, err := api.jobs.FindDownloadBatch(ctx, input.DownloaderID, input.TaskID); !errors.Is(err, organization.ErrNotFound) {
		return err // Existing batches, including uncertain results, are never replayed.
	}
	monitor, err := api.jobs.DownloadMonitorControl(ctx)
	if err != nil {
		return err
	}
	if monitor.Lease.Generation != "" {
		blocked, err := api.jobs.DownloadMonitorScopeBlocked(ctx, organization.DownloadMonitorEvent{DownloaderID: input.DownloaderID, TaskID: input.TaskID})
		if err != nil {
			return err
		}
		if blocked {
			return organization.ErrState
		}
	}
	completion, failure := api.reviewDownloadCompletion(ctx, input, actor)
	if failure != nil {
		return errors.New(failure.message)
	}
	if expectedEvidence != "" && completionEvidence(completion) != expectedEvidence {
		return organization.ErrState
	}
	if !completion.Eligible {
		return nil
	}
	review, failure := api.planReviewedDownload(ctx, completion, actor)
	if failure != nil {
		return errors.New(failure.message)
	}
	if review.origin.ConfigDigest != scope.Lease.Downloaders[input.DownloaderID] || len(review.Omitted) != 0 && !options.ConfirmOmitted {
		return organization.ErrState
	}
	fresh, failure := api.planDownload(ctx, input, actor)
	if failure != nil || fresh.Fingerprint != review.Fingerprint {
		return organization.ErrState
	}
	current, failure := api.downloadMonitorScope(ctx, scope.Lease.IDs, false, scope.Lease.Remote)
	if failure != nil || organization.Digest(current.Lease) != organization.Digest(scope.Lease) {
		return organization.ErrState
	}
	for _, p := range review.Plans {
		d := p.definition
		if organization.RemoteMode(d.Mode) {
			id := d.TargetID
			if d.DownloadMiss != nil {
				id = d.DownloadMiss.LibraryID
			}
			key := organization.RemoteProfileKey(id, organization.RemoteDriver(d.Mode))
			if scope.Lease.Remote == nil || d.Remote == nil || scope.Lease.Remote.Profiles[key].Digest != organization.Digest(*d.Remote) {
				return organization.ErrState
			}
		}
	}
	if review.origin.DownloaderType == "transmission" && !options.ConfirmExclusiveLabels {
		for _, p := range review.Plans {
			if p.definition.DownloadMiss != nil {
				return errors.New("未识别文件需要确认 Transmission 标签独占写入")
			}
		}
	}
	b, err := api.reserveDownload(ctx, review)
	if err != nil {
		return err
	}
	if organization.MoveMode(review.Completion.Mode) && !downloadTaskStopped(b.Origin.DownloaderType, b.Origin.Task.State) {
		// Reserve before the pause so even a lost pause response cannot cause a
		// repeat from this button or the automatic monitor after restart.
		c, err := api.completionOrganizationClient(ctx, b.Origin)
		if err == nil && options.ConfirmPauseTasks && c.stop != nil {
			err = stopCompletedTask(ctx, c, b.Origin.DownloaderType, b.Origin.Task)
		} else if err == nil {
			err = organization.ErrState
		}
		if err != nil {
			api.failDownloadBatch(b, "manual pause unconfirmed; inspect downloader and batch before recovery")
			return err
		}
	}
	action := downloadBatchRequest{actor: actor, Confirm: true, ConfirmOldExecutorsStopped: options.ConfirmOldExecutorsStopped,
		ConfirmSourceRemoval: options.ConfirmSourceRemoval, ConfirmTaskStopped: organization.MoveMode(review.Completion.Mode),
		ConfirmRemoteExclusive: options.ConfirmRemoteExclusive, ConfirmRemoteRecoveryCopy: options.ConfirmRemoteRecoveryCopy,
		ConfirmTaskRemoval: options.ConfirmTaskRemoval, ConfirmExclusiveLabels: options.ConfirmExclusiveLabels}
	if err := api.executeDownloadBatch(ctx, b, action); err != nil {
		return err
	}
	b, err = api.jobs.GetDownloadBatch(ctx, b.ID)
	if err != nil {
		return err
	}
	result, err := api.reviewDownloadResult(ctx, b, actor)
	if err != nil {
		return err
	}
	action.Fingerprint = result.Fingerprint
	return api.finalizeDownloadBatch(ctx, b, action)
}
