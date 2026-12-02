package organization

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

func installRequest(t *testing.T, mode, source, target, previous string) map[string]string {
	t.Helper()
	q := map[string]string{"mode": mode, "source": source, "target": target, "previous": previous}
	if previous != "" {
		for key, path := range map[string]string{"revision": previous, "sourceRevision": source} {
			v, err := ClassicFileRevision(path)
			if err != nil {
				t.Fatal(err)
			}
			q[key] = v
		}
	}
	return q
}

func runClassicInstall(t *testing.T, f directFixture, q map[string]string) int {
	t.Helper()
	raw, _ := json.Marshal(q)
	var out bytes.Buffer
	if err := ClassicInstallCommand(t.Context(), f.config, bytes.NewReader(raw), &out); err != nil {
		t.Fatal(err)
	}
	var result struct{ Code int }
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result.Code
}

func TestClassicInstallLocalModes(t *testing.T) {
	for _, mode := range []string{"copy", "link", "softlink", "move"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "softlink" && runtime.GOOS == "windows" {
				t.Skip("symlink privilege")
			}
			f := newDirectFixture(t, mode)
			if err := os.Mkdir(f.dst, 0700); err != nil {
				t.Fatal(err)
			}
			src := f.put(t, "incoming.mkv")
			sub := f.put(t, "incoming.chs.srt")
			target := filepath.Join(f.dst, "Film.mkv")
			prev := ""
			if mode != "softlink" {
				prev = filepath.Join(f.dst, "Film.mp4")
				if err := os.WriteFile(prev, []byte("old"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if code := runClassicInstall(t, f, installRequest(t, mode, src, target, prev)); code != 0 {
				t.Fatal(code)
			}
			for file, want := range map[string]string{target: "incoming.mkv", filepath.Join(f.dst, "Film.chs.srt"): "incoming.chs.srt"} {
				data, err := os.ReadFile(file)
				if err != nil || string(data) != want {
					t.Fatal(file, string(data), err)
				}
			}
			if mode == "link" {
				a, _ := os.Stat(src)
				b, _ := os.Stat(target)
				if !os.SameFile(a, b) {
					t.Fatal("expected hard link")
				}
			}
			if mode == "softlink" {
				if _, err := os.Readlink(target); err != nil {
					t.Fatal(err)
				}
			}
			for _, p := range []string{src, sub} {
				_, err := os.Lstat(p)
				if os.IsNotExist(err) != (mode == "move") {
					t.Fatal(mode, p, err)
				}
			}
			if prev != "" {
				if _, err := os.Stat(prev); !os.IsNotExist(err) {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestClassicInstallFailureRestoresAudioAndRetainsMoveInputs(t *testing.T) {
	f := newDirectFixture(t, "move")
	if err := os.Mkdir(f.dst, 0700); err != nil {
		t.Fatal(err)
	}
	src := f.put(t, "film.mkv")
	f.put(t, "film.flac")
	f.put(t, "film.mka")
	target := filepath.Join(f.dst, "Film.mkv")
	audio := filepath.Join(f.dst, "Film.flac")
	for _, name := range []string{target, audio} {
		if err := os.WriteFile(name, []byte("old version"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Sorted after .flac, so the existing audio has already been replaced.
	if err := os.Mkdir(filepath.Join(f.dst, "Film.mka"), 0700); err != nil {
		t.Fatal(err)
	}
	if code := runClassicInstall(t, f, installRequest(t, "move", src, target, target)); code == 0 {
		t.Fatal("accepted occupied audio slot")
	}
	for _, name := range []string{target, audio} {
		data, err := os.ReadFile(name)
		if err != nil || string(data) != "old version" {
			t.Fatal(name, string(data), err)
		}
	}
	for _, name := range []string{"film.mkv", "film.flac", "film.mka"} {
		data, err := os.ReadFile(filepath.Join(f.src, name))
		if err != nil || string(data) != name {
			t.Fatal(name, err)
		}
	}
	if err := os.Remove(filepath.Join(f.dst, "Film.mka")); err != nil {
		t.Fatal(err)
	}
	if runClassicInstall(t, f, installRequest(t, "move", src, target, target)) != 0 {
		t.Fatal("retry failed")
	}
	entries, err := os.ReadDir(f.dst)
	if err != nil || len(entries) != 3 {
		t.Fatal(entries, err)
	}
}

func TestClassicInstallCompetingPlans(t *testing.T) {
	for _, replace := range []bool{false, true} {
		f := newDirectFixture(t, "copy")
		if err := os.Mkdir(f.dst, 0700); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(f.dst, "Film.mkv")
		other := filepath.Join(f.dst, "Film.mp4")
		prev := ""
		if replace {
			prev, other = target, target
			if err := os.WriteFile(prev, []byte("old"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		a, b := f.put(t, "one/film.mkv"), f.put(t, "two/film.mp4")
		first := installRequest(t, "copy", a, target, prev)
		second := installRequest(t, "copy", b, other, prev)
		var wg sync.WaitGroup
		status := [2]int{99, 99}
		for i, q := range []map[string]string{first, second} {
			wg.Add(1)
			go func() { defer wg.Done(); status[i] = runClassicInstall(t, f, q) }()
		}
		wg.Wait()
		if (status[0] == 0) == (status[1] == 0) {
			t.Fatal(replace, status)
		}
		entries, err := os.ReadDir(f.dst)
		if err != nil || len(entries) != 1 {
			t.Fatal(entries, err)
		}
		data, err := os.ReadFile(filepath.Join(f.dst, entries[0].Name()))
		want := "one/film.mkv"
		if status[1] == 0 {
			want = "two/film.mp4"
		}
		if err != nil || string(data) != want {
			t.Fatal(string(data), want, err)
		}
	}
}

func TestClassicInstallRejectsChangedSourceAndOldFile(t *testing.T) {
	f := newDirectFixture(t, "move")
	if err := os.Mkdir(f.dst, 0700); err != nil {
		t.Fatal(err)
	}
	src := f.put(t, "incoming.mkv")
	target := filepath.Join(f.dst, "Film.mkv")
	if err := os.WriteFile(target, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{src, target} {
		q := installRequest(t, "move", src, target, target)
		if err := os.WriteFile(path, []byte("changed since planning"), 0600); err != nil {
			t.Fatal(err)
		}
		if runClassicInstall(t, f, q) == 0 {
			t.Fatal("accepted stale plan", path)
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != "changed since planning" {
			t.Fatal(path, err)
		}
	}
}
