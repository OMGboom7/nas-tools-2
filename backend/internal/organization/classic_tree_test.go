package organization

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
)

func treeContents(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != want {
		t.Fatalf("%s: %q, %v", path, data, err)
	}
}

func TestClassicTreeDiscModes(t *testing.T) {
	for _, mode := range []string{"copy", "move", "link", "softlink"} {
		t.Run(mode, func(t *testing.T) {
			f := newDirectFixture(t, mode)
			f.put(t, "disc/BDMV/index.bdmv")
			clip := f.put(t, "disc/BDMV/STREAM/00001.m2ts")
			f.put(t, "disc/cover.jpg")
			excluded := f.put(t, "disc/@eaDir/hidden")
			target := filepath.Join(f.dst, "Film")
			source := filepath.Join(f.src, "disc")
			q := classicTreeRequest{"disc", source, target, mode}
			if err := runClassicTree(t.Context(), f.config, q); err != nil {
				t.Fatal(err)
			}
			newClip := filepath.Join(target, "BDMV", "STREAM", "00001.m2ts")
			treeContents(t, newClip, "disc/BDMV/STREAM/00001.m2ts")
			treeContents(t, filepath.Join(target, "cover.jpg"), "disc/cover.jpg")
			treeContents(t, excluded, "disc/@eaDir/hidden")
			if _, err := os.Stat(filepath.Join(target, "@eaDir")); !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if _, err := os.Stat(clip); os.IsNotExist(err) != (mode == "move") {
				t.Fatal(err)
			}
			if mode == "link" {
				a, _ := os.Stat(clip)
				b, _ := os.Stat(newClip)
				if !os.SameFile(a, b) {
					t.Fatal("not linked")
				}
			}
			if mode == "softlink" {
				if _, err := os.Readlink(newClip); err != nil {
					t.Fatal(err)
				}
			}
			var markers int
			if err := f.db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE name='TRANSFER_BLACKLIST'").Scan(&markers); err != nil || markers != 0 {
				t.Fatal(markers, err)
			}
			if mode != "move" && !errors.Is(runClassicTree(t.Context(), f.config, q), os.ErrExist) {
				t.Fatal("existing disc accepted")
			}
		})
	}
}

func TestClassicTreeUnknownLayoutAndMarkers(t *testing.T) {
	f := newDirectFixture(t, "move")
	a := f.put(t, "release/disc/BDMV/clip.m2ts")
	b := f.put(t, "release/disc/note.txt")
	src := filepath.Join(f.src, "release", "disc")
	target := filepath.Join(f.dst, "release")
	if err := os.MkdirAll(target, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "note.txt"), []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	q := classicTreeRequest{"unknown", src, f.dst, "move"}
	if err := runClassicTree(t.Context(), f.config, q); err != nil {
		t.Fatal(err)
	}
	treeContents(t, filepath.Join(target, "BDMV", "clip.m2ts"), "release/disc/BDMV/clip.m2ts")
	treeContents(t, filepath.Join(target, "note.txt"), "keep")
	treeContents(t, b, "release/disc/note.txt")
	if _, err := os.Stat(a); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	loose := f.put(t, "release/unknown.mkv")
	q.Source = loose
	if err := runClassicTree(t.Context(), f.config, q); err != nil {
		t.Fatal(err)
	}
	treeContents(t, filepath.Join(target, "unknown.mkv"), "release/unknown.mkv")
	var total, expected int
	if err := f.db.QueryRow("SELECT count(*),sum(PATH IN (?,?)) FROM TRANSFER_BLACKLIST", a, loose).Scan(&total, &expected); err != nil || total != 2 || expected != 2 {
		t.Fatal(total, expected, err)
	}
}

func TestClassicTreeUnknownMarkerFailure(t *testing.T) {
	f := newDirectFixture(t, "move")
	src := f.put(t, "release/one.mkv")
	if _, err := f.db.Exec("CREATE TABLE TRANSFER_BLACKLIST(ID INTEGER PRIMARY KEY,PATH TEXT); CREATE TRIGGER reject BEFORE INSERT ON TRANSFER_BLACKLIST BEGIN SELECT RAISE(ABORT,'fixture'); END;"); err != nil {
		t.Fatal(err)
	}
	q := classicTreeRequest{"unknown", src, f.dst, "move"}
	if err := runClassicTree(t.Context(), f.config, q); err == nil {
		t.Fatal("accepted failed marker")
	}
	treeContents(t, src, "release/one.mkv")
	if _, err := os.Lstat(filepath.Join(f.dst, "release", "one.mkv")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if _, err := f.db.Exec("DROP TRIGGER reject"); err != nil {
		t.Fatal(err)
	}
	if err := runClassicTree(t.Context(), f.config, q); err != nil {
		t.Fatal(err)
	}
}

func TestClassicTreeConcurrentDiscsAndOverlap(t *testing.T) {
	f := newDirectFixture(t, "move")
	q := classicTreeRequest{"disc", filepath.Join(f.src, "one"), filepath.Join(f.dst, "Film"), "move"}
	for _, name := range []string{"one", "two"} {
		f.put(t, name+"/BDMV/index.bdmv")
		f.put(t, name+"/BDMV/STREAM/one.m2ts")
	}
	nested := q
	nested.Target = filepath.Join(q.Source, "nested")
	if err := runClassicTree(t.Context(), f.config, nested); err == nil {
		t.Fatal("accepted nested target")
	}
	var wg sync.WaitGroup
	var results [2]error
	for i, name := range []string{"one", "two"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := q
			req.Source = filepath.Join(f.src, name)
			results[i] = runClassicTree(t.Context(), f.config, req)
		}()
	}
	wg.Wait()
	if (results[0] == nil) == (results[1] == nil) {
		t.Fatal(results)
	}
	winner, loser := "one", "two"
	if results[1] == nil {
		winner, loser = loser, winner
	}
	for _, rel := range []string{"BDMV/index.bdmv", "BDMV/STREAM/one.m2ts"} {
		treeContents(t, filepath.Join(q.Target, rel), winner+"/"+rel)
		treeContents(t, filepath.Join(f.src, loser, rel), loser+"/"+rel)
	}
}

func TestClassicTreeRemoteRecovery(t *testing.T) {
	if _, err := exec.LookPath("rclone"); err != nil {
		t.Skip("rclone unavailable")
	}
	f := newDirectFixture(t, "rclone")
	rc := filepath.Join(f.src, "rclone.conf")
	if err := os.WriteFile(rc, []byte("[NASTOOL]\ntype = local\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RCLONE_CONFIG", rc)
	src := f.put(t, "incoming/one.mkv")
	q := classicTreeRequest{"unknown", src, f.dst, "rclone"}
	if _, err := f.db.Exec("CREATE TABLE TRANSFER_BLACKLIST(ID INTEGER PRIMARY KEY,PATH TEXT); CREATE TRIGGER reject BEFORE INSERT ON TRANSFER_BLACKLIST BEGIN SELECT RAISE(ABORT,'fixture'); END;"); err != nil {
		t.Fatal(err)
	}
	if err := runClassicTree(t.Context(), f.config, q); err == nil {
		t.Fatal("accepted failed marker")
	}
	dst := filepath.Join(f.dst, "incoming", "one.mkv")
	treeContents(t, src, "incoming/one.mkv")
	treeContents(t, dst, "incoming/one.mkv")
	var pending int
	if err := f.db.QueryRow("SELECT COUNT(*) FROM GO_CLASSIC_TREE_PENDING").Scan(&pending); err != nil || pending != 1 {
		t.Fatal(pending, err)
	}
	if _, err := f.db.Exec("DROP TRIGGER reject"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, bytes.Repeat([]byte("x"), len("incoming/one.mkv")), 0644); err != nil {
		t.Fatal(err)
	}
	if err := runClassicTree(t.Context(), f.config, q); err == nil {
		t.Fatal("accepted mismatched remote content")
	}
	treeContents(t, src, "incoming/one.mkv")
	if err := os.WriteFile(dst, []byte("incoming/one.mkv"), 0644); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(q)
	var out bytes.Buffer
	if err := ClassicTreeCommand(t.Context(), f.config, bytes.NewReader(raw), &out); err != nil {
		t.Fatal(err)
	}
	var result struct {
		Code    int
		Message string
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.Code != 0 {
		t.Fatal(result, err)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := f.db.QueryRow("SELECT COUNT(*) FROM GO_CLASSIC_TREE_PENDING").Scan(&pending); err != nil || pending != 0 {
		t.Fatal(pending, err)
	}
}
