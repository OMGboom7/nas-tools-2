//go:build linux || darwin

package organization

import (
	"path"
	"testing"
)

func TestRemoteEditionInterruptedPublication(t *testing.T) {
	for _, scenario := range []string{"same-name", "different-extension", "old-changed", "late-sibling", "backup-changed"} {
		t.Run(scenario, func(t *testing.T) {
			d, e := copyFixture(t)
			old := e.Target
			if scenario == "different-extension" {
				old = companionStem(e.Target) + ".mp4"
			}
			x := remoteLibraryFixture(t, "minio", "no_force", map[string]string{old: "old"})
			d.Mode, d.TargetRoot, d.TargetIdentity, d.Remote = "miniocopy", x.d.Root.Path, x.d.Root.Identity, x.d.Remote
			d.Sync = &SyncOrigin{Manual: true, Record: SyncRecord{Rename: 1}}
			ctx := t.Context()
			_, status, prior, err := ManualRemoteEditionStatus(ctx, x.c, d, e, false)
			if err != nil || status != "keep-existing" || prior != nil {
				t.Fatal(status, prior, err)
			}
			_, status, prior, err = ManualRemoteEditionStatus(ctx, x.c, d, e, true)
			if err != nil || status != "available" || prior == nil {
				t.Fatal(status, prior, err)
			}
			e.Previous = prior
			approval := remoteApprovalTest()
			approval.Origin = "manual-directory"
			p, err := BuildRemoteProof(ctx, d, e, TempName("edition", 0), approval)
			if err != nil {
				t.Fatal(err)
			}
			current := func() error { return nil }
			if err := UploadRemoteStage(ctx, x.c, d, e, p, current); err != nil {
				t.Fatal(err)
			}
			if err := CheckRemotePublicationSlot(ctx, x.c, d, e); err != nil {
				t.Fatal(err)
			}
			p.Incomplete = false
			p.Remote.StageReady, p.Remote.PublicationIntent = true, true
			saved := path.Join(p.Remote.Stage, "previous")
			if x.get(t, saved) != "old" {
				t.Fatal("old recovery copy")
			}
			switch scenario {
			case "same-name":
				x.cloud.FailNextWrite("bucket/library/"+e.Target, false, 503)
			case "different-extension":
				x.cloud.FailNextDelete("bucket/library/"+old, 503)
			case "old-changed":
				x.put(t, old, "bad")
			case "late-sibling":
				x.put(t, companionStem(e.Target)+".avi", "neighbor")
			case "backup-changed":
				x.put(t, saved, "bad")
			}
			if err := PublishRemote(ctx, x.c, d, e, p, current); err == nil {
				t.Fatal("unexpected publication acknowledgement")
			}
			assertMoveBytes(t, path.Join(d.SourceRoot, e.Source), "original")
			if scenario == "same-name" || scenario == "different-extension" {
				if err := PublishRemote(ctx, x.c, d, e, p, current); err != nil {
					t.Fatal(err)
				}
				if err := VerifyRemotePublication(ctx, x.c, d, e, p); err != nil {
					t.Fatal(err)
				}
				if x.get(t, e.Target) != "original" || x.get(t, saved) != "old" {
					t.Fatal("recovery contents")
				}
				// A lost acknowledgement must not repeat the same write or removal.
				writes := 0
				for _, r := range x.cloud.Requests() {
					if r.Key == "bucket/library/"+e.Target && r.Method == "PUT" || old != e.Target && r.Key == "bucket/library/"+old && r.Method == "DELETE" {
						writes++
					}
				}
				want := 1
				if old != e.Target {
					want++
				}
				if writes != want {
					t.Fatal("target mutations", writes, want)
				}
			} else {
				expected := "old"
				if scenario == "old-changed" {
					expected = "bad"
				}
				if x.get(t, old) != expected {
					t.Fatal("unexpected overwrite")
				}
				if err := VerifyRemotePublication(ctx, x.c, d, e, p); err == nil {
					t.Fatal("credited an incomplete replacement")
				}
			}
		})
	}
}
