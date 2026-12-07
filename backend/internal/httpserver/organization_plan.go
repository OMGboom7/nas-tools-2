package httpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/downloadhistory"
	"github.com/0xforee/nas-tools/backend/internal/mediameta"
	"github.com/0xforee/nas-tools/backend/internal/organization"
	"github.com/0xforee/nas-tools/backend/internal/remotestore"
)

type organizationAPI struct {
	progress *transferActivity
	// Only an internally selected classic sync record may expose its disabled roots.
	manualRecord            int64
	manualDownload          bool
	processUnknownDownloads bool
	editionGeneration       string
	manualRemote            *manualRemoteRun

	downloadGeneration string
	monitorGeneration  string
	service            subscriptionService
	auth               *nativeAuthentication
	recognition        mediaNameAPI
	jobs               *organization.Store
	records            *organization.Store
	pureGo             bool
	rclone             remotestore.Factory
	minio              remotestore.Factory
	remoteApproval     organization.RemoteApproval
}
type organizationRoot struct {
	ID    string `json:"id"`
	Path  string `json:"path"`
	Label string `json:"label"`
	Type  string `json:"type"`
}
type organizationRoots struct {
	RecordManagement bool               `json:"recordManagement"`
	Sources          []organizationRoot `json:"sources"`
	Targets          []organizationRoot `json:"targets"`
	ExecutionModes   []string           `json:"executionModes"`
}
type organizationPlanInput struct {
	AllowDiscExpansion    bool                               `json:"allowDiscExpansion,omitempty"`
	Download              *organization.DownloadOrigin       `json:"-"`
	Sync                  *organization.SyncOrigin           `json:"-"`
	LegacyTargetOverride  bool                               `json:"-"`
	LegacyRename          *organization.LegacyRenameOptions  `json:"-"`
	LegacySelection       *organization.LegacyMediaSelection `json:"-"`
	AllowProcessedUnknown bool                               `json:"-"`
	EpisodeSelection      *organization.EpisodeSelection     `json:"episodeSelection,omitempty"`
	HistoryRecord         *organizationHistorySelector       `json:"historyRecord,omitempty"`
	UnknownRecord         *organizationUnknownSelector       `json:"unknownRecord,omitempty"`
	SourceID              string                             `json:"sourceId"`
	TargetID              string                             `json:"targetId"`
	Path                  string                             `json:"path"`
	Mode                  string                             `json:"mode"`
	Assignments           []organizationMediaAssignment      `json:"assignments,omitempty"`
}
type organizationPlanItem struct {
	retainedProof       string
	retainedWith        string
	previous            *organization.PriorEdition
	FromDownloadHistory bool                   `json:"fromDownloadHistory,omitempty"`
	Disc                *organization.DiscInfo `json:"disc,omitempty"`
	PartOverride        *string                `json:"partOverride,omitempty"`
	EpisodeFormat       string                 `json:"episodeFormat,omitempty"`
	EpisodeOffset       int                    `json:"episodeOffset,omitempty"`
	Part                string                 `json:"part,omitempty"`
	Assigned            bool                   `json:"assigned,omitempty"`
	Source              string                 `json:"source"`
	Target              string                 `json:"target,omitempty"`
	Kind                string                 `json:"kind"`
	Size                int64                  `json:"size"`
	Modified            string                 `json:"modified"`
	Status              string                 `json:"status"`
	Reason              string                 `json:"reason,omitempty"`
	TMDBID              string                 `json:"tmdbId,omitempty"`
	Identity            string                 `json:"identity"`
	Title               string                 `json:"title,omitempty"`
	Year                string                 `json:"year,omitempty"`
	MediaType           string                 `json:"mediaType,omitempty"`
	Category            string                 `json:"category,omitempty"`
	SeasonEpisode       string                 `json:"seasonEpisode,omitempty"`
}
type organizationPlan struct {
	OnlyRetained   bool                    `json:"onlyRetained,omitempty"`
	Partitions     []organizationPartition `json:"partitions,omitempty"`
	partitions     []organizationPlan
	Remote         *remotestore.Summary   `json:"remote,omitempty"`
	ScraperEnabled bool                   `json:"scraperEnabled"`
	Items          []organizationPlanItem `json:"items"`
	Mode           string                 `json:"mode"`
	PreviewOnly    bool                   `json:"previewOnly"`
	Skipped        int                    `json:"skipped"`
	Fingerprint    string                 `json:"fingerprint"`
	definition     organization.Definition
}

func (api organizationAPI) authorize(w http.ResponseWriter, r *http.Request) bool {
	if api.auth == nil || api.service.configStore == nil || api.service.downloaders == nil {
		writeAPIError(w, 503, 503, "native organization configuration is unavailable")
		return false
	}
	claims, err := api.auth.service.VerifyToken(r.Header.Get("Authorization"))
	if err != nil {
		writeAPIError(w, 401, 401, "authorization token is invalid or expired")
		return false
	}
	if !api.auth.service.IsAdministrator(claims.Username) {
		writeAPIError(w, 403, 403, "administrator permission is required")
		return false
	}
	return true
}

func (api organizationAPI) serveRoots(w http.ResponseWriter, r *http.Request) {
	if !api.authorize(w, r) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	roots, err := api.roots(ctx)
	if err != nil {
		writeAPIError(w, 503, 503, "configured organization roots are unavailable")
		return
	}
	writeJSON(w, 200, map[string]any{"code": 0, "success": true, "data": roots})
}

func (api organizationAPI) roots(ctx context.Context) (organizationRoots, error) {
	result := organizationRoots{Sources: []organizationRoot{}, Targets: []organizationRoot{}, ExecutionModes: []string{}}
	result.RecordManagement = api.pureGo && api.records != nil
	if api.pureGo && api.jobs != nil && organization.CopySupported {
		result.ExecutionModes = []string{"copy", "link", "softlink", "move"}
		if api.rclone.Available() {
			result.ExecutionModes = append(result.ExecutionModes, "rclonecopy", "rclone")
		}
		if api.minio.Available() {
			result.ExecutionModes = append(result.ExecutionModes, "miniocopy", "minio")
		}
	}
	seen := map[string]bool{}
	add := func(role, path, label, kind string) error {
		if path == "" {
			return nil
		}
		if len(path) > 4096 || !filepath.IsAbs(path) || filepath.Clean(path) == string(filepath.Separator) || strings.ContainsAny(path, "\x00\r\n") {
			return organization.ErrPath
		}
		path = filepath.Clean(path)
		id := subscriptionResourceKey(role + ":" + path + ":" + kind)
		if seen[id] {
			return nil
		}
		seen[id] = true
		if len(seen) > 128 {
			return organization.ErrLimit
		}
		root := organizationRoot{id, path, label, kind}
		if role == "source" {
			result.Sources = append(result.Sources, root)
		} else {
			result.Targets = append(result.Targets, root)
		}
		return nil
	}
	items, err := api.service.downloaders.List(ctx)
	if err != nil {
		return result, err
	}
	for _, item := range items {
		if item.Enabled == 0 || item.DownloadDir == "" {
			continue
		}
		var dirs []struct {
			SavePath      string `json:"save_path"`
			ContainerPath string `json:"container_path"`
		}
		if json.Unmarshal([]byte(item.DownloadDir), &dirs) != nil {
			return result, organization.ErrPath
		}
		for _, dir := range dirs {
			path := dir.SavePath
			if dir.ContainerPath != "" {
				path = dir.ContainerPath
			}
			if err := add("source", path, "下载器："+item.Name, ""); err != nil {
				return result, err
			}
		}
	}
	snapshot, err := api.service.configStore.Snapshot()
	if err != nil {
		return result, err
	}
	media := objectValue(snapshot["media"])
	for _, spec := range []struct{ key, label, kind string }{{"movie_path", "电影媒体库", "MOV"}, {"tv_path", "电视剧媒体库", "TV"}, {"anime_path", "动漫媒体库", "ANIME"}} {
		paths, err := mediaLibraryPaths(media, spec.key)
		if err != nil {
			return result, err
		}
		for _, path := range paths {
			if err := add("target", path, spec.label, spec.kind); err != nil {
				return result, err
			}
		}
	}
	if api.service.databasePath == "" {
		return result, nil
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: api.service.databasePath, RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}).String())
	if err != nil {
		return result, err
	}
	defer db.Close()
	var exists bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='CONFIG_SYNC_PATHS' AND type='table')`).Scan(&exists); err != nil {
		return result, err
	}
	if !exists {
		return result, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT ID,COALESCE(SOURCE,''),COALESCE(DEST,'') FROM CONFIG_SYNC_PATHS WHERE ENABLED=1 OR (ID>0 AND ID=?) ORDER BY ID LIMIT 129`, api.manualRecord)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		count++
		if count > 128 {
			return result, organization.ErrLimit
		}
		var id int64
		var source, dest string
		if err := rows.Scan(&id, &source, &dest); err != nil {
			return result, err
		}
		label := "同步目录：" + strconv.FormatInt(id, 10)
		if err := add("source", source, label, ""); err != nil {
			return result, err
		}
		if err := add("target", dest, label, ""); err != nil {
			return result, err
		}
	}
	return result, rows.Err()
}

func (api organizationAPI) servePlan(w http.ResponseWriter, r *http.Request) {
	if !api.authorize(w, r) {
		return
	}
	var input organizationPlanInput
	if !decodeOrganizationRequest(w, r, &input, "invalid organization preview request") {
		return
	}
	if input.Path == "" {
		input.Path = "."
	}
	if !organization.SupportedMode(input.Mode) {
		writeAPIError(w, 400, 400, "unsupported organization mode")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	plan, failure := api.plan(ctx, input)
	if failure != nil {
		writeAPIError(w, failure.status, failure.status, failure.message)
		return
	}
	writeJSON(w, 200, map[string]any{"code": 0, "success": true, "data": plan})
}

func (api organizationAPI) plan(ctx context.Context, input organizationPlanInput) (organizationPlan, *recognitionFailure) {
	result := organizationPlan{Items: []organizationPlanItem{}, Mode: input.Mode, PreviewOnly: true}
	fail := func(status int, message string) (organizationPlan, *recognitionFailure) {
		return organizationPlan{}, &recognitionFailure{status, message}
	}
	if err := validateLegacySelection(input.LegacySelection); err != nil {
		return fail(422, err.Error())
	}
	if input.LegacySelection != nil && (len(input.Assignments) != 0 || input.EpisodeSelection != nil) {
		return fail(422, "legacy and native identity selections must not be mixed")
	}
	if input.LegacyRename != nil && (input.LegacySelection == nil || input.UnknownRecord == nil && input.HistoryRecord == nil) {
		return fail(422, "legacy rename requires a selected record and identity rules")
	}
	if ctx.Err() != nil {
		return fail(504, "organization preview was cancelled or timed out")
	}
	roots, err := api.roots(ctx)
	if ctx.Err() != nil {
		return fail(504, "organization preview was cancelled or timed out")
	}
	if err != nil {
		return fail(503, "configured organization roots are unavailable")
	}
	unknown, failure := api.bindUnknown(ctx, input, roots)
	if failure != nil {
		return fail(failure.status, failure.message)
	}
	history, failure := api.bindHistory(ctx, input, roots)
	if failure != nil {
		return fail(failure.status, failure.message)
	}
	var source, target organizationRoot
	for _, root := range roots.Sources {
		if root.ID == input.SourceID {
			source = root
		}
	}
	for _, root := range roots.Targets {
		if root.ID == input.TargetID {
			target = root
		}
	}
	if source.ID == "" || target.ID == "" {
		return fail(400, "select configured source and target roots")
	}
	if s := input.Sync; s != nil && s.SingleFile {
		if !s.Manual || s.Record.Rename != 1 || source.Path != filepath.Clean(s.Record.Source) || input.Path != filepath.Base(source.Path) || input.Path != s.Scope {
			return fail(422, "single-file sync selection changed")
		}
		source.Path = s.SourceDirectory()
	}
	sourcePath, e1 := filepath.EvalSymlinks(source.Path)
	var targetPath string
	var e2 error
	if !organization.RemoteMode(input.Mode) {
		targetPath, e2 = filepath.EvalSymlinks(target.Path)
	}
	var remote *remotestore.Client
	if organization.RemoteMode(input.Mode) {
		remote, err = api.remoteRoot(ctx, target.Path, input.Mode)
		if err != nil {
			return fail(422, "reviewed remote provider configuration or target root is unavailable")
		}
		defer remote.Close()
		targetPath, e2 = filepath.Clean(target.Path), nil
		result.Remote = remote.Binding().Summary()
	}
	inside := func(a, b string) bool {
		relative, err := filepath.Rel(a, b)
		return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
	}
	if e1 != nil || e2 != nil {
		return fail(422, "organization roots must be existing directories")
	}
	overlapSource := sourcePath
	if input.Sync != nil && input.Sync.SingleFile {
		overlapSource = filepath.Join(sourcePath, input.Path)
	}
	if remote == nil && (inside(overlapSource, targetPath) || inside(targetPath, overlapSource)) {
		return fail(422, "source and target roots must not overlap")
	}
	if remote == nil {
		root, err := organization.OpenRoot(target.Path)
		if err != nil {
			return fail(422, "target root is unavailable")
		}
		root.Close()
	}
	scanner := organization.Scan
	if input.Sync != nil && input.Sync.Record.Rename == 1 {
		scanner = organization.ScanDirectory
		if input.Sync.Manual {
			scanner = organization.ScanRelease
		}
	}
	var scan organization.ScanResult
	if input.Download != nil {
		if input.Path != "." || input.Download.SourceRoot != sourcePath || input.Download.SourceID != source.ID {
			return fail(422, "download completion source authority changed")
		}
		scan, err = organization.ScanSelected(ctx, sourcePath, input.Download.Files)
	} else {
		scan, err = scanner(ctx, source.Path, input.Path)
	}
	if err != nil {
		if ctx.Err() != nil {
			return fail(504, "organization preview was cancelled or timed out")
		}
		if errors.Is(err, organization.ErrLimit) {
			return fail(422, "organization scan exceeded limits; select a smaller folder")
		}
		return fail(422, "source path is invalid, unsafe or changed")
	}
	if s := input.Sync; s != nil && s.SingleFile {
		if len(scan.Files) == 0 || scan.Files[0].Disc != nil || scan.Files[0].Identity != s.ScopeIdentity {
			return fail(422, "configured source file changed")
		}
	}
	result.Skipped = scan.Skipped
	mediaCount := 0
	for _, file := range scan.Files {
		if file.Kind == "media" {
			mediaCount++
		}
	}
	if mediaCount > 100 {
		return fail(422, "preview is limited to 100 media files; select a smaller folder")
	}
	assignments, failure := organizationAssignments(ctx, input.Assignments, scan.Files)
	if failure != nil {
		return fail(failure.status, failure.message)
	}
	episodeSelection, batchAssignments, dispositions, failure := organizationEpisodeSelection(ctx, input.EpisodeSelection, scan.Files, input.Assignments)
	if failure != nil {
		return fail(failure.status, failure.message)
	}
	for source, assignment := range batchAssignments {
		assignments[source] = assignment
	}
	snapshot, err := api.service.configStore.Snapshot()
	if err != nil {
		return fail(503, "organization configuration is unavailable")
	}
	media := objectValue(snapshot["media"])
	sourceInfo, e1 := os.Stat(sourcePath)
	var syncRules organization.SyncRules
	if input.Sync != nil || input.Download != nil {
		syncRules, err = organization.CompileSyncRules(media)
		if err != nil {
			return fail(422, "invalid sync ignore rule")
		}
	}
	var targetIdentity string
	if remote == nil {
		targetInfo, err := os.Stat(targetPath)
		if err != nil || e1 != nil || !targetInfo.IsDir() || os.SameFile(sourceInfo, targetInfo) {
			return fail(422, "organization roots changed")
		}
		targetIdentity = organization.Identity(targetInfo)
	} else {
		targetIdentity = organization.RemoteTargetIdentityFor(input.Mode, targetPath)
	}
	if e1 != nil || !sourceInfo.IsDir() {
		return fail(422, "organization roots changed")
	}
	result.definition = organization.Definition{SourceRoot: sourcePath, TargetRoot: targetPath, SourceIdentity: organization.Identity(sourceInfo), TargetIdentity: targetIdentity, ConfigDigest: organization.Digest(snapshot), SourceID: source.ID, TargetID: target.ID, Mode: input.Mode, Discs: map[string]organization.DiscManifest{}, AllowDiscExpansion: input.AllowDiscExpansion}
	if remote != nil {
		binding := remote.Binding()
		result.definition.Remote = &binding
	}
	result.ScraperEnabled, _ = media["nfo_poster"].(bool)
	result.definition.ScraperEnabled = result.ScraperEnabled
	result.definition.Unknown = unknown
	result.definition.Sync = input.Sync
	result.definition.Download = input.Download
	result.definition.LegacyTargetOverride = input.LegacyTargetOverride
	result.definition.LegacyRename = input.LegacyRename
	result.definition.LegacySelection = input.LegacySelection
	result.definition.UnknownAllowProcessed = input.AllowProcessedUnknown && unknown != nil && unknown.State == "Y"
	result.definition.EpisodeSelection = episodeSelection
	result.definition.History = history
	if result.definition.ConfigDigest == "" {
		return fail(503, "organization configuration snapshot is unsupported")
	}
	minimumMB, err := organization.MinimumMediaMB(media)
	if err != nil {
		return fail(422, "configured minimum media file size is invalid")
	}
	if input.LegacySelection != nil && input.LegacySelection.MinimumMB != nil {
		minimumMB = *input.LegacySelection.MinimumMB
	}
	selectionRoot, err := organization.OpenRoot(sourcePath)
	if err != nil {
		return fail(422, "source selection changed")
	}
	defer selectionRoot.Close()
	selectedInfo, err := selectionRoot.Lstat(input.Path)
	if err != nil {
		return fail(422, "source selection changed")
	}
	if unknown != nil {
		result.definition.UnknownScope = input.Path
		result.definition.UnknownScopeIdentity = organization.Identity(selectedInfo)
		result.definition.UnknownDirectory = selectedInfo.IsDir()
	}
	historyMatches := make(map[downloadhistory.IdentityScope]*verifiedDownloadIdentity)
	lookupHistory := api.service.databasePath != "" && (input.LegacySelection == nil || (input.LegacySelection.TMDBID == "" && !input.LegacySelection.IgnoreDownloadHistory))
	for _, file := range scan.Files {
		if ctx.Err() != nil {
			return fail(504, "organization preview was cancelled or timed out")
		}
		item := organizationPlanItem{Source: file.Path, Kind: file.Kind, Size: file.Size, Modified: strconv.FormatInt(file.Modified, 10), Identity: file.Identity, Status: "unmatched", Disc: file.DiscInfo}
		if file.Disc != nil {
			result.definition.Discs[file.Path] = *file.Disc
			if file.DiscInfo.Expanded && !input.AllowDiscExpansion {
				return fail(422, "selected object belongs to a Blu-ray disc; explicitly authorize whole-disc expansion and review its full scope")
			}
		}
		if file.Disc != nil && file.DiscInfo.Expanded && unknown != nil {
			return fail(422, "select the whole Blu-ray directory as a new manual task; an individual unknown-record scope cannot silently cover the rest of a disc")
		}
		if input.Sync != nil || input.Download != nil {
			ignored, err := syncRules.Ignored(ctx, filepath.Join(source.Path, file.Path))
			if err == nil && !ignored && file.Disc != nil {
				for _, node := range file.Disc.Nodes {
					ignored, err = syncRules.Ignored(ctx, filepath.Join(source.Path, file.Path, node.Path))
					if err != nil || ignored {
						break
					}
				}
			}
			if err != nil {
				return fail(422, "sync ignore matching failed; no execution")
			}
			if ignored {
				item.Status, item.Reason = "filtered", "source matches explicit sync ignore rules"
				result.Items = append(result.Items, item)
				continue
			}
		}
		if file.Kind != "media" {
			result.Items = append(result.Items, item)
			continue
		}
		if input.Sync != nil && input.Sync.Record.Rename != 0 {
			recorded, err := api.jobs.SyncRecorded(ctx, result.definition, file.Path)
			if err != nil {
				return fail(503, "transfer cache unavailable")
			}
			if recorded {
				item.Status, item.Reason = "filtered", "source already recorded in transfer cache"
				result.Items = append(result.Items, item)
				continue
			}
		}
		if disposition, excluded := dispositions[file.Path]; excluded {
			item.Status, item.Reason = disposition.Status, disposition.Reason
			result.Items = append(result.Items, item)
			continue
		}
		bluray := false
		if !(input.Sync != nil && input.Sync.Manual) && selectedInfo.IsDir() && file.Size < minimumMB*1024*1024 {
			item.Status, item.Reason = "blocked", "file is below the configured minimum media size"
			result.Items = append(result.Items, item)
			continue
		}
		for _, part := range strings.Split(filepath.ToSlash(file.Path), "/") {
			if strings.EqualFold(part, "BDMV") || strings.EqualFold(part, "CERTIFICATE") {
				bluray = true
			}
		}
		if bluray && file.Disc == nil {
			item.Status, item.Reason = "blocked", "Blu-ray directory organization is not migrated"
			result.Items = append(result.Items, item)
			continue
		}
		var recognition *nativeRecognition
		var failure *recognitionFailure
		title := filepath.Base(file.Path)
		if file.Path == "." {
			title = filepath.Base(sourcePath)
		}
		api.recognition.directories = organizationDirectoryNames(sourcePath, file.Path)
		api.recognition.videoLabels = ""
		if truthy(media["ffmpeg_video_meta"]) && file.Disc == nil {
			api.recognition.videoLabels = scannedVideoLabels(ctx, selectionRoot, file)
		}
		var downloadIdentity *verifiedDownloadIdentity
		if _, assigned := assignments[file.Path]; !assigned && lookupHistory {
			scope := organizationHistoryScope(input, source.Path, file.Path, selectedInfo.Mode().IsRegular())
			var checked bool
			if downloadIdentity, checked = historyMatches[scope]; !checked {
				downloadIdentity, err = api.recognition.verifyDownloadIdentity(ctx, scope)
				if err != nil {
					return fail(503, "download history unavailable")
				}
				historyMatches[scope] = downloadIdentity
			}
		}
		api.recognition.downloadHint = downloadIdentity
		if assignment, exists := assignments[file.Path]; exists {
			item.Assigned = true
			item.PartOverride = assignment.PartOverride
			item.EpisodeFormat, item.EpisodeOffset = assignment.EpisodeFormat, assignment.EpisodeOffset
			recognition, failure = api.recognition.recognizeAssigned(ctx, title, assignment)
		} else if input.LegacySelection != nil {
			var filtered bool
			choice := *input.LegacySelection
			if downloadIdentity != nil {
				choice.Kind, choice.TMDBID = downloadIdentity.Kind, downloadIdentity.TMDBID
			}
			recognition, failure, filtered = api.legacySelectedRecognition(ctx, title, &choice)
			item.Assigned = input.LegacySelection.TMDBID != ""
			item.PartOverride = input.LegacySelection.PartOverride
			item.EpisodeFormat, item.EpisodeOffset = input.LegacySelection.EpisodeFormat, input.LegacySelection.EpisodeOffset
			if filtered {
				item.Status, item.Reason = "filtered", "file does not match the explicit legacy episode selection"
				result.Items = append(result.Items, item)
				continue
			}
		} else if downloadIdentity != nil {
			recognition, failure = api.recognition.recognizeSelected(ctx, title, "", downloadIdentity.Kind, downloadIdentity.TMDBID, nil, nil)
		} else {
			recognition, failure = api.recognition.recognize(ctx, title, "")
		}
		if ctx.Err() != nil {
			return fail(504, "organization preview was cancelled or timed out")
		}
		if failure != nil {
			item.Status, item.Reason = "blocked", failure.message
			result.Items = append(result.Items, item)
			continue
		}
		if recognition == nil {
			item.Status, item.Reason = "unrecognized", "media identity could not be verified"
			result.Items = append(result.Items, item)
			continue
		}
		item.FromDownloadHistory = downloadIdentity != nil && !item.Assigned
		item.TMDBID = text(recognition.data["tmdbid"])
		item.Part = recognition.meta.Part
		item.Title, item.Year, item.MediaType, item.SeasonEpisode = text(recognition.data["title"]), text(recognition.data["year"]), text(recognition.data["type"]), text(recognition.data["season_episode"])
		item.Category = text(recognition.data["category"])
		kind, routingErr := mediaTargetType(media, recognition.kind, recognition.detail)
		if routingErr != nil {
			return fail(422, "media library routing configuration is invalid")
		}
		if !input.LegacyTargetOverride && target.Type != "" && target.Type != kind {
			item.Status, item.Reason = "blocked", "media type does not match selected target"
			result.Items = append(result.Items, item)
			continue
		}
		downloadLibraryPolicy := input.Download != nil && organization.EditionWorkflow(result.definition) == "download-batch"
		if downloadLibraryPolicy {
			library := map[string]string{"MOV": "movie", "TV": "tv", "ANIME": "anime"}[kind]
			best, err := classicLibraryRoot(media, classicTargetQuery{Kind: library, Source: filepath.Join(sourcePath, file.Path), Size: file.Size})
			if err != nil {
				return fail(422, "download library routing configuration is invalid")
			}
			if best == "" || filepath.Clean(best) != filepath.Clean(target.Path) {
				item.Status, item.Reason = "blocked", "media belongs to another configured library"
				result.Items = append(result.Items, item)
				continue
			}
		}
		ext := filepath.Ext(file.Path)
		if file.Disc != nil {
			ext = ""
		}
		relative, err := api.targetName(ctx, media, recognition, ext, file.Disc != nil)
		if err == nil {
			relative, err = api.favoriteTarget(ctx, target, relative, recognition, file.Disc != nil, remote)
		}
		if ctx.Err() != nil {
			return fail(504, "organization preview was cancelled or timed out")
		}
		if err != nil {
			item.Status, item.Reason = "blocked", "naming template or season/episode metadata is unsupported"
			result.Items = append(result.Items, item)
			continue
		}
		item.Target = relative
		manualDirectory := input.Sync != nil && input.Sync.Manual && input.Sync.Record.Rename == 1 && api.manualRecord == input.Sync.Record.ID
		if (downloadLibraryPolicy || manualDirectory) && file.Disc == nil {
			cover := truthy(media["filesize_cover"])
			if remote == nil {
				item.Target, item.Status, item.previous, err = organization.ManualEditionStatus(ctx, result.definition, item.entry(), cover)
			} else {
				item.Target, item.Status, item.previous, err = organization.ManualRemoteEditionStatus(ctx, remote, result.definition, item.entry(), cover)
			}
		} else {
			item.Status, err = organizationTargetStatus(ctx, targetPath, relative, remote)
		}
		if err == nil && downloadLibraryPolicy && (item.Status == "keep-existing" || item.Disc != nil && item.Status == "conflict") {
			item.retainedProof, err = organization.RetainedTargetProof(ctx, result.definition, item.Source, item.Target, item.Disc != nil, remote)
			if err == nil {
				item.Status = "keep-existing"
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				return fail(504, "organization preview was cancelled or timed out")
			}
			return fail(422, "target path is unavailable or unsafe")
		}
		if item.Status == "available" && organization.CopySupported && organization.SupportedMode(input.Mode) {
			if err := organization.ValidateMode(ctx, result.definition, item.entry()); err != nil {
				if ctx.Err() != nil {
					return fail(504, "organization preview was cancelled or timed out")
				}
				item.Status, item.Reason = "blocked", "selected mode is unavailable on this filesystem or the target changed"
			}
		}
		result.Items = append(result.Items, item)
	}
	markOrganizationConflicts(result.Items)
	// Sidecars attach only to exactly one named media stem in the same directory.
	// Ambiguous, unrelated and blocked sidecars are never guessed into a target.
	for i := range result.Items {
		item := &result.Items[i]
		if item.Kind == "media" || item.Status == "filtered" {
			continue
		}
		var matches []organizationPlanItem
		for _, video := range result.Items {
			if video.Disc != nil {
				continue
			}
			if video.Kind != "media" || filepath.Dir(video.Source) != filepath.Dir(item.Source) {
				continue
			}
			stem := strings.TrimSuffix(filepath.Base(video.Source), filepath.Ext(video.Source))
			name := filepath.Base(item.Source)
			if name == stem+filepath.Ext(item.Source) || strings.HasPrefix(name, stem+".") {
				matches = append(matches, video)
			}
		}
		if len(matches) == 1 && input.Download != nil && (input.Download.Manual || api.processUnknownDownloads) && matches[0].Status == "unrecognized" {
			item.retainedWith = matches[0].Source
			continue
		}
		if len(matches) == 1 && matches[0].Status == "keep-existing" && matches[0].retainedProof != "" {
			item.Status, item.retainedWith = "keep-existing", matches[0].Source
			continue
		}
		if len(matches) == 1 && matches[0].Status == "filtered" {
			item.Status, item.Reason = "filtered", "companion belongs to an explicitly filtered media file"
			continue
		}
		if len(matches) != 1 || matches[0].Status != "available" {
			item.Reason = "companion has no unique available media target"
			continue
		}
		video := matches[0]
		stem := strings.TrimSuffix(filepath.Base(video.Source), filepath.Ext(video.Source))
		suffix := strings.TrimPrefix(filepath.Base(item.Source), stem)
		item.Target = strings.TrimSuffix(video.Target, filepath.Ext(video.Target)) + suffix
		item.TMDBID = video.TMDBID
		item.Part = video.Part
		item.Assigned = video.Assigned
		item.PartOverride = video.PartOverride
		item.EpisodeFormat, item.EpisodeOffset = video.EpisodeFormat, video.EpisodeOffset
		item.Title, item.Year, item.MediaType, item.Category, item.SeasonEpisode = video.Title, video.Year, video.MediaType, video.Category, video.SeasonEpisode
		if video.previous != nil {
			item.Target, item.Status, item.previous, err = organization.ManualCompanionStatus(ctx, result.definition, item.entry(), remote)
		} else {
			item.Status, err = organizationTargetStatus(ctx, targetPath, item.Target, remote)
		}
		if err != nil {
			if ctx.Err() != nil {
				return fail(504, "organization preview was cancelled or timed out")
			}
			return fail(422, "companion target is unavailable or unsafe")
		}
		if item.Status == "available" && organization.CopySupported && organization.SupportedMode(input.Mode) {
			if err := organization.ValidateMode(ctx, result.definition, item.entry()); err != nil {
				if ctx.Err() != nil {
					return fail(504, "organization preview was cancelled or timed out")
				}
				item.Status, item.Reason = "blocked", "selected mode is unavailable for this companion"
			}
		}
	}
	markOrganizationConflicts(result.Items)
	if ctx.Err() != nil {
		return fail(504, "organization preview was cancelled or timed out")
	}
	for _, item := range result.Items {
		if item.Status == "available" {
			result.definition.Entries = append(result.definition.Entries, item.entry())
		}
	}
	// Publish primary media before companions; a failed media copy must not
	// leave subtitles/audio that appear to belong to an unpublished movie.
	sort.SliceStable(result.definition.Entries, func(i, j int) bool {
		return result.definition.Entries[i].Kind == "media" && result.definition.Entries[j].Kind != "media"
	})
	result.Fingerprint = organization.Digest(struct {
		Definition organization.Definition
		Items      []organizationPlanItem
	}{result.definition, result.Items})
	return result, nil
}

func (item organizationPlanItem) entry() organization.Entry {
	return organization.Entry{Previous: item.previous, Disc: item.Disc, Source: item.Source, Target: item.Target, Kind: item.Kind, Size: item.Size, Modified: item.Modified, Identity: item.Identity, TMDBID: item.TMDBID, Title: item.Title, Year: item.Year, MediaType: item.MediaType, Category: item.Category, SeasonEpisode: item.SeasonEpisode, Assigned: item.Assigned, Part: item.Part, EpisodeFormat: item.EpisodeFormat, EpisodeOffset: item.EpisodeOffset, PartOverride: item.PartOverride}
}

func markOrganizationConflicts(items []organizationPlanItem) {
	for i := range items {
		if items[i].Target == "" {
			continue
		}
		for j := i + 1; j < len(items); j++ {
			retainedSlot := items[i].Kind == "media" && items[j].Kind == "media" && (items[i].retainedProof != "" || items[j].retainedProof != "") &&
				strings.EqualFold(strings.TrimSuffix(items[i].Target, filepath.Ext(items[i].Target)), strings.TrimSuffix(items[j].Target, filepath.Ext(items[j].Target)))
			if retainedSlot || items[i].Target == items[j].Target || items[i].Target != "" && items[j].Target != "" && (items[i].Disc != nil || items[j].Disc != nil) && organization.DiscTargetOverlap(items[i].Target, items[j].Target) {
				items[i].Status, items[j].Status = "conflict", "conflict"
				items[i].Reason, items[j].Reason = "multiple sources share a target", "multiple sources share a target"
			}
		}
	}
}

func (api organizationAPI) targetName(ctx context.Context, media map[string]any, r *nativeRecognition, extension string, directory ...bool) (string, error) {
	format := localNamingTemplate(media, r.kind == "tv")
	disc := len(directory) > 0 && directory[0]
	if disc {
		if i := strings.LastIndex(format, "/"); i > 0 {
			format = format[:i]
		}
	}
	edition := r.meta.ClassicEdition()
	values := map[string]string{"title": localLibraryName(text(r.data["title"]), media), "name": localLibraryName(r.meta.Title, media), "year": text(r.data["year"]), "tmdbid": text(r.data["tmdbid"]), "original_title": localLibraryName(text(r.detail.Attributes["original_title"]), media), "part": r.meta.PartLabel(), "videoFormat": r.meta.Resolution, "videoCodec": r.meta.ClassicVideoCodec(), "audioCodec": r.meta.AudioCodec, "edition": edition.String(), "resourceType": r.meta.Source, "resolution": r.meta.Resolution, "effect": edition.Effect, "season_episode": text(r.data["season_episode"]), "releaseGroup": localLibraryName(r.meta.Team, media), "customization": localLibraryName(r.meta.Customization, media)}
	year, _ := strconv.Atoi(values["year"])
	decade := year / 10 * 10
	values["decade_short"] = strconv.Itoa(decade) + "s"
	values["decade_long"] = strconv.Itoa(decade) + "-" + strconv.Itoa(decade+9)
	if imdb, ok := r.detail.Attributes["imdb_id"]; ok {
		values["imdbid"] = text(imdb)
	}
	if libraryTemplateUsesField(format, "en_title") {
		detail, err := fetchNativeTMDBDetailsLanguage(ctx, api.service.configStore, api.service.client.Transport, r.kind, text(r.data["tmdbid"]), "en")
		if err != nil {
			return "", err
		}
		title := detail.Title
		if r.kind == "tv" {
			title = detail.Name
		}
		if title == "" {
			return "", errLibraryFormat
		}
		values["en_title"] = localLibraryName(title, media)
	}
	if r.kind == "tv" {
		e := r.meta.Episodes
		if e.Season == nil || e.Episode == nil && !disc || e.EndSeason != nil {
			return "", errLibraryFormat
		}
		first := 1
		if e.Episode != nil {
			first = *e.Episode
		}
		last := first
		if e.EndEpisode != nil {
			last = *e.EndEpisode
		}
		verified := false
		for _, season := range r.detail.Seasons {
			if season.Number == *e.Season && season.Episodes != nil && first > 0 && last >= first && last <= *season.Episodes {
				verified = true
			}
		}
		if !verified {
			return "", errLibraryFormat
		}
		values["season"] = strconv.Itoa(*e.Season)
		if e.Episode != nil {
			values["episode"] = strconv.Itoa(*e.Episode)
		}
		if e.EndEpisode != nil {
			values["episode"] += "-" + strconv.Itoa(*e.EndEpisode)
		}
		values["original_title"] = localLibraryName(text(r.detail.Attributes["original_name"]), media)
	}
	relative, err := renderLocalDirectory(format, values)
	if err != nil {
		return "", err
	}
	if category := r.libraryCategory; category != "" {
		if filepath.Base(category) != category || category == "." || category == ".." || strings.ContainsAny(category, "\\\x00") {
			return "", errLibraryFormat
		}
		relative = filepath.Join(category, relative)
	}
	return relative + strings.ToLower(extension), nil
}

func scannedVideoLabels(ctx context.Context, root *os.Root, file organization.File) string {
	matches := func(info os.FileInfo) bool {
		return info.Mode().IsRegular() && organization.Identity(info) == file.Identity && info.Size() == file.Size && info.ModTime().UnixNano() == file.Modified
	}
	info, err := root.Lstat(file.Path)
	if err != nil || !matches(info) {
		return ""
	}
	source, err := root.OpenFile(file.Path, mediameta.ProbeReadFlags, 0)
	if err != nil {
		return ""
	}
	defer source.Close()
	info, err = source.Stat()
	if err != nil || !matches(info) {
		return ""
	}
	labels := mediameta.ProbeLabels(ctx, source)
	info, err = root.Lstat(file.Path)
	if err != nil || !matches(info) {
		return ""
	}
	return labels
}

func organizationHistoryScope(input organizationPlanInput, root, relative string, singleFile bool) downloadhistory.IdentityScope {
	if s := input.Sync; s != nil && s.Manual {
		return downloadhistory.IdentityScope{Path: filepath.Join(root, s.Scope), File: s.Scope == input.Path && singleFile}
	}
	if o := input.Download; o != nil {
		return downloadhistory.IdentityScope{Downloader: o.DownloaderID, Task: o.Task.ID}
	}
	if input.Path == "." && input.LegacySelection == nil && relative != "." {
		// A scheduled or interactive scan can cover an entire shared download
		// root. Treat each top-level file or folder as its own intake source.
		first, _, _ := strings.Cut(relative, string(filepath.Separator))
		return downloadhistory.IdentityScope{Path: filepath.Join(root, first)}
	}
	return downloadhistory.IdentityScope{Path: filepath.Join(root, input.Path), File: singleFile}
}
