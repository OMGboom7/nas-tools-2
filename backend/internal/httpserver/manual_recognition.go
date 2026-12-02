package httpserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/organization"
)

var manualSample = regexp.MustCompile(`(?i)[./\s\[]+sample[/.\s\]]+`)

func manualRecognitionMode(r organization.SyncRecord, cfg map[string]any) string {
	if mode, ok := organization.SyncMode(r.Mode); ok {
		return mode
	}
	if r.Mode == "" {
		if mode, ok := organization.SyncMode(text(objectValue(cfg["pt"])["rmt_mode"])); ok {
			return mode
		}
		if text(objectValue(cfg["pt"])["rmt_mode"]) == "" {
			return "copy"
		}
	}
	return ""
}

func (api organizationAPI) checkManualRecognition(ctx context.Context, r organization.SyncRecord) error {
	cfg, err := api.service.configStore.Snapshot()
	if err != nil {
		return err
	}
	mode := manualRecognitionMode(r, cfg)
	if mode == "" || organization.RemoteMode(mode) {
		return organization.ErrSyncNeedsRecognition
	}
	if info, err := os.Stat(r.Source); err == nil && !info.IsDir() {
		leaf, err := os.Lstat(r.Source)
		if err != nil || !leaf.Mode().IsRegular() {
			return organization.ErrPath
		}
	}
	records, err := api.jobs.ListSync(ctx)
	if err != nil {
		return err
	}
	return validateDirectSyncGraph(r, records, objectValue(cfg["media"]))
}

func (api organizationAPI) runManualRecognition(ctx context.Context, path string, r organization.SyncRecord, paths []string) error {
	api.manualRecord = r.ID
	lock, err := api.jobs.AcquireJob(ctx, "manual-directory:"+strconv.FormatInt(r.ID, 10))
	if err != nil {
		return err
	}
	defer lock.Close()
	records, err := api.jobs.ListSync(ctx)
	if err != nil {
		return err
	}
	cfg, err := api.service.configStore.Snapshot()
	if err != nil {
		return err
	}
	media := objectValue(cfg["media"])
	mode := manualRecognitionMode(r, cfg)
	if mode == "" || organization.RemoteMode(mode) {
		return organization.ErrSyncNeedsRecognition
	}
	if err = validateDirectSyncGraph(r, records, media); err != nil {
		return err
	}
	roots, err := api.roots(ctx)
	if err != nil {
		return err
	}
	graph := organization.SyncGraphDigest(records)
	var first error
	for _, scope := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		stat, err := os.Lstat(scope)
		if err != nil {
			return err
		}
		origin := organization.SyncOrigin{Manual: true, Record: r, ScopeIdentity: organization.Identity(stat), GraphDigest: graph, Actor: "manual-directory-sync"}
		// Directory scans emit their children. Only a file selection emits
		// the configured source itself.
		origin.SingleFile = filepath.Clean(scope) == filepath.Clean(r.Source)
		if origin.SingleFile && !stat.Mode().IsRegular() {
			return organization.ErrPath
		}
		origin.Scope, err = filepath.Rel(origin.SourceDirectory(), scope)
		if err != nil || !filepath.IsLocal(origin.Scope) {
			return organization.ErrPath
		}
		err = organization.VisitManualReleases(ctx, path, scope, mode == "move" && !origin.SingleFile, func(file string) (bool, error) {
			if origin.SingleFile && filepath.Clean(file) != filepath.Clean(r.Source) {
				return false, organization.ErrPath
			}
			if manualSample.MatchString(file) {
				return false, nil
			}
			current, err := api.jobs.GetSync(ctx, r.ID)
			if err != nil {
				return false, err
			}
			if organization.Digest(current) != organization.Digest(r) {
				return false, fmt.Errorf("目录配置已变化: %w", organization.ErrState)
			}
			return api.manualRelease(ctx, path, roots, origin, mode, file, media)
		})
		if err != nil {
			if first == nil {
				first = err
			}
			slog.Warn("识别同步未完成", "directory", r.ID, "source", scope, "error", err)
		}
	}
	return first
}

func (api organizationAPI) manualRelease(ctx context.Context, path string, roots organizationRoots, origin organization.SyncOrigin, mode, file string, media map[string]any) (bool, error) {
	r := origin.Record
	rel, err := filepath.Rel(origin.SourceDirectory(), file)
	if err != nil || !filepath.IsLocal(rel) {
		return false, organization.ErrPath
	}
	input := organizationPlanInput{SourceID: subscriptionResourceKey("source:" + filepath.Clean(r.Source) + ":"), Mode: mode, Path: rel, Sync: &origin, LegacyTargetOverride: r.Dest != ""}
	var cause error
	for _, target := range roots.Targets {
		if r.Dest != "" && filepath.Clean(target.Path) != filepath.Clean(r.Dest) || r.Dest == "" && target.Type == "" {
			continue
		}
		input.TargetID = target.ID
		plan, failure := api.plan(ctx, input)
		if failure != nil {
			cause = errors.New(failure.message)
			continue
		}
		for _, item := range plan.Items {
			if item.Source != rel || item.Kind != "media" {
				continue
			}
			switch item.Status {
			case "filtered":
				return false, nil
			case "unrecognized":
				// An upstream failure is a blocked item. Only a completed miss is eligible for the unknown directory.
				return false, api.manualUnknown(ctx, path, plan.definition, item, media)
			}
			if item.Status != "available" {
				cause = errors.New(item.Reason + " (" + item.Status + ")")
				continue
			}
			if r.Dest == "" {
				kind := map[string]string{"MOV": "movie", "TV": "tv", "ANIME": "anime"}[target.Type]
				best, err := classicLibraryRoot(media, classicTargetQuery{Kind: kind, Source: filepath.Join(origin.SourceDirectory(), origin.Scope), Size: item.Size})
				if err != nil {
					return false, err
				}
				if best == "" || filepath.Clean(best) != filepath.Clean(target.Path) {
					continue
				}
			}
			for _, c := range plan.Items {
				if c.Kind != "media" && c.Status != "available" && c.Status != "filtered" {
					return false, errors.New("附件无法安全整理：" + c.Source)
				}
			}
			// Check the entire release before reserving its targets. A recent
			// subtitle must not strand a completed movie and a claimed job.
			for _, entry := range plan.definition.Entries {
				modified, err := strconv.ParseInt(entry.Modified, 10, 64)
				if entry.Disc != nil {
					modified = entry.Disc.LatestModified
				}
				if err != nil || time.Since(time.Unix(0, modified)) < 30*time.Second {
					return false, fmt.Errorf("文件仍在写入或刚更新，请稍后重试: %s", entry.Source)
				}
			}
			job, err := api.jobs.Create(ctx, plan.Fingerprint, plan.definition)
			if err != nil {
				return false, fmt.Errorf("登记整理任务: %w", err)
			}
			_, err = api.runSavedOrganizationJob(ctx, job, mode == "move")
			if err != nil {
				return false, fmt.Errorf("执行整理任务 %s: %w", job, err)
			}
			return true, nil
		}
	}
	if cause == nil {
		cause = errors.New("没有可用的目标媒体库")
	}
	return false, cause
}

func (api organizationAPI) manualUnknown(ctx context.Context, path string, d organization.Definition, item organizationPlanItem, media map[string]any) error {
	r := d.Sync.Record
	target := r.Unknown
	if target == "" {
		var err error
		target, err = classicLibraryRoot(media, classicTargetQuery{Kind: "unknown", Source: filepath.Join(d.Sync.SourceDirectory(), d.Sync.Scope)})
		if err != nil {
			return err
		}
	}
	if target != "" {
		dest, err := configuredSyncPath(target)
		if err != nil {
			return err
		}
		records, err := api.jobs.ListSync(ctx)
		if err != nil {
			return err
		}
		for _, record := range records {
			if record.Enabled == 0 && record.ID != r.ID {
				continue
			}
			source, err := configuredSyncPath(record.Source)
			if err != nil {
				return err
			}
			if insideSyncPath(source, dest) || insideSyncPath(dest, source) {
				return organization.ErrPath
			}
		}
	}
	cfg, err := api.service.configStore.Snapshot()
	if err != nil {
		return err
	}
	if organization.Digest(cfg) != d.ConfigDigest {
		return fmt.Errorf("核对未识别文件配置: %w", organization.ErrState)
	}
	physical, err := filepath.EvalSymlinks(d.Sync.SourceDirectory())
	if err != nil || physical != d.SourceRoot {
		return organization.ErrPath
	}
	root, err := os.Stat(physical)
	if err != nil || organization.Identity(root) != d.SourceIdentity {
		return organization.ErrPath
	}
	files, err := organization.ScanRelease(ctx, physical, item.Source)
	if err != nil {
		return err
	}
	primary := files.Files[0]
	if primary.Identity != item.Identity || primary.Size != item.Size || strconv.FormatInt(primary.Modified, 10) != item.Modified || organization.Digest(primary.DiscInfo) != organization.Digest(item.Disc) {
		return fmt.Errorf("核对未识别文件信息: %w", organization.ErrState)
	}
	if err = api.jobs.RecordManualUnknown(ctx, d, item.Source); err != nil {
		return err
	}
	return organization.TransferManualUnknown(ctx, path, filepath.Join(d.Sync.SourceDirectory(), item.Source), target, d.Mode)
}
