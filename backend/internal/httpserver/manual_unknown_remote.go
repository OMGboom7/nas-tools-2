package httpserver

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/0xforee/nas-tools/backend/internal/organization"
)

func manualUnknownRoot(s organization.SyncOrigin, media map[string]any) (string, error) {
	if s.Record.Unknown != "" {
		return s.Record.Unknown, nil
	}
	return classicLibraryRoot(media, classicTargetQuery{Kind: "unknown", Source: filepath.Join(s.SourceDirectory(), s.Scope)})
}

func (api organizationAPI) transferRemoteUnknown(ctx context.Context, d organization.Definition, primary organization.File, target string) error {
	root, err := logicalRemoteRoot(target)
	if err != nil {
		return err
	}
	origin := *d.Sync
	origin.Unrecognized = primary.Path
	entries, err := origin.UnknownEntries(primary)
	if err != nil {
		return err
	}
	// The media-library probe already bound the provider. An unknown directory
	// on that account can be missing until the first file is published.
	c, err := api.remoteFactory(d.Mode).Open(d.Remote)
	if err != nil {
		return err
	}
	defer c.Close()
	d.Sync = &origin
	d.TargetRoot = root
	d.TargetID = subscriptionResourceKey("unknown:" + root)
	d.TargetIdentity = organization.RemoteTargetIdentityFor(d.Mode, root)
	d.ScraperEnabled = false
	d.Discs = nil
	d.Entries = nil
	for _, e := range entries {
		recorded, err := api.jobs.SyncRecorded(ctx, d, e.Source)
		if err != nil {
			return err
		}
		if recorded {
			continue
		}
		exists, err := c.Existing(ctx, root, filepath.ToSlash(e.Target))
		if err != nil {
			return err
		}
		if !exists {
			d.Entries = append(d.Entries, e)
		}
	}
	if len(d.Entries) == 0 {
		return nil
	}
	ids, err := api.jobs.CreateRemoteUnknownJobs(ctx, d)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := api.runSavedOrganizationJob(ctx, id, api.manualRemote.options.ConfirmSourceRemoval); err != nil {
			return fmt.Errorf("执行未识别文件整理任务 %s: %w", id, err)
		}
	}
	return nil
}
