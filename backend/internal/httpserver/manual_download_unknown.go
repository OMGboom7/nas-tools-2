package httpserver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/organization"
	"github.com/0xforee/nas-tools/backend/internal/remotestore"
)

func downloadUnknownRoot(media map[string]any, o organization.DownloadOrigin, mapped, mode string) (string, error) {
	root, err := classicLibraryRoot(media, classicTargetQuery{Kind: "unknown", Source: o.LookupPath(mapped)})
	if err != nil || root == "" {
		return root, err
	}
	if organization.RemoteMode(mode) {
		return logicalRemoteRoot(root)
	}
	return configuredSyncPath(root)
}

func downloadUnknownAnchor(root string) (string, string, error) {
	for current := root; filepath.Dir(current) != current; current = filepath.Dir(current) {
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.IsDir() {
			return "", "", organization.ErrPath
		}
		return current, organization.Identity(info), nil
	}
	return "", "", organization.ErrPath
}

// Build file entries only from the downloader's verified selected manifest.
// For loose unknown media the classic organizer transfers only the primary.
// Selected sidecars stay at the source. A disc contributes all of its members.
func (api organizationAPI) planDownloadMiss(ctx context.Context, plan organizationPlan, mapped string, covered map[string]bool) (organizationPlan, error) {
	d := plan.definition
	cfg, err := api.service.configStore.Snapshot()
	if err != nil || organization.Digest(cfg) != d.ConfigDigest {
		return organizationPlan{}, organization.ErrState
	}
	dest, err := downloadUnknownRoot(objectValue(cfg["media"]), *d.Download, mapped, d.Mode)
	if err != nil {
		return organizationPlan{}, err
	}
	miss := &organization.DownloadMiss{NoticeLink: classicPageURL(text(objectValue(cfg["app"])["domain"]), "unidentification"), MappedRoot: filepath.Clean(mapped), Destination: dest, LibraryID: d.TargetID}
	d.DownloadMiss = miss
	d.ScraperEnabled = false
	d.Entries = nil
	sourceDiscs := d.Discs
	d.Discs = map[string]organization.DiscManifest{}
	var remote *remotestore.Client
	if dest != "" {
		if d.Remote != nil {
			remote, err = api.remoteFactory(d.Mode).Open(d.Remote)
			if err != nil {
				return organizationPlan{}, err
			}
			defer remote.Close()
			d.TargetRoot, d.TargetIdentity = dest, organization.RemoteTargetIdentityFor(d.Mode, dest)
		} else {
			roots, err := api.roots(ctx)
			if err != nil {
				return organizationPlan{}, err
			}
			for _, s := range roots.Sources {
				physical, err := configuredSyncPath(s.Path)
				if err != nil || insideSyncPath(physical, dest) || insideSyncPath(dest, physical) {
					return organizationPlan{}, organization.ErrPath
				}
			}
			d.TargetRoot, d.TargetIdentity, err = downloadUnknownAnchor(dest)
			if err != nil {
				return organizationPlan{}, err
			}
		}
		d.TargetID = subscriptionResourceKey("unknown:" + dest)
	}
	out := organizationPlan{Mode: d.Mode, Remote: plan.Remote}
	files := map[string]organization.File{}
	for _, file := range d.Download.Files {
		files[file.Path] = file
	}
	targets := map[string]bool{}
	add := func(media, name string, primary bool) error {
		f, ok := files[name]
		if !ok || covered[name] {
			return organization.ErrState
		}
		covered[name] = true
		item := organizationPlanItem{Source: name, Kind: "file", Size: f.Size, Identity: f.Identity, Modified: strconv.FormatInt(f.Modified, 10), Status: "unrecognized"}
		if dest != "" && primary {
			relative, err := organization.UnknownFileName(d.SourceRoot, media, name)
			if err != nil {
				return err
			}
			target, err := filepath.Rel(d.TargetRoot, filepath.Join(dest, relative))
			if err != nil || !filepath.IsLocal(target) || target == "." {
				return organization.ErrPath
			}
			key := strings.ToLower(target)
			item.Target = target
			occupied, err := organization.DownloadMissOccupied(ctx, d.TargetRoot, target, remote)
			if err != nil {
				return err
			}
			if !occupied && !targets[key] {
				targets[key] = true
				e := item.entry()
				if err := organization.ValidateMode(ctx, d, e); err != nil {
					return err
				}
				d.Entries = append(d.Entries, e)
				out.Items = append(out.Items, item)
				return nil
			}
		}
		miss.Preserved = append(miss.Preserved, name)
		item.Status = "keep-unrecognized"
		out.Items = append(out.Items, item)
		return nil
	}
	for _, item := range plan.Items {
		if item.Kind != "media" || item.Status != "unrecognized" {
			continue
		}
		miss.Media = append(miss.Media, item.Source)
		if item.Disc != nil {
			disc := sourceDiscs[item.Source]
			d.Discs[item.Source] = disc
			for _, node := range disc.Nodes {
				if node.Directory {
					continue
				}
				if err := add(item.Source, filepath.Join(item.Source, node.Path), true); err != nil {
					return organizationPlan{}, err
				}
			}
		} else {
			if err := add(item.Source, item.Source, true); err != nil {
				return organizationPlan{}, err
			}
			for _, other := range plan.Items {
				if other.retainedWith == item.Source {
					if err := add(item.Source, other.Source, false); err != nil {
						return organizationPlan{}, err
					}
				}
			}
		}
	}
	out.definition = d
	out.Fingerprint = organization.Digest(d)
	return out, nil
}

func validDownloadUnknownRoot(d organization.Definition, media map[string]any) bool {
	m := d.DownloadMiss
	if m == nil || d.Download == nil || len(d.Download.Files) == 0 {
		return false
	}
	dest, err := downloadUnknownRoot(media, *d.Download, m.MappedRoot, d.Mode)
	if err != nil || dest == "" || dest != m.Destination || d.TargetID != subscriptionResourceKey("unknown:"+dest) {
		return false
	}
	if d.Remote != nil {
		return d.TargetRoot == dest && d.TargetIdentity == organization.RemoteTargetIdentityFor(d.Mode, dest)
	}
	rel, err := filepath.Rel(d.TargetRoot, dest)
	if err != nil || !filepath.IsLocal(rel) {
		return false
	}
	info, err := os.Stat(d.TargetRoot)
	return err == nil && info.IsDir() && organization.Identity(info) == d.TargetIdentity
}
