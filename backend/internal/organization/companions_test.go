package organization

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/wordconfig"
)

func TestClassicCompanionMatchingAndRetries(t *testing.T) {
	f := newDirectFixture(t, "copy")
	if err := os.Mkdir(f.dst, 0755); err != nil {
		t.Fatal(err)
	}
	src := f.put(t, "星光.Star.Light.2024.S01E02.1080p.mkv")
	srcStem := companionStem(filepath.Base(src))
	for _, s := range []string{srcStem + ".chs.SRT", srcStem + ".cht.ass", srcStem + ".MKA", srcStem + ".FLAC", srcStem + ".WAV", srcStem + ".APE", "Alias.S01E02.eng.ssa", "星光.S01E02.简中.srt", "Star.Light.S01E03.srt", "Star.Light.S02E02.srt", "Star.Light.2001.S01E02.srt", "unrelated.srt", "other.flac", "nested/" + srcStem + ".srt"} {
		f.put(t, s)
	}
	if err := os.Symlink(src, filepath.Join(f.src, srcStem+".ssa")); err != nil {
		t.Fatal(err)
	}
	db, err := wordconfig.Open(filepath.Join(filepath.Dir(f.config), "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Save(t.Context(), wordconfig.Word{Type: 2, Enabled: 1, Replaced: "Alias", Replace: "Star.Light", GroupID: -1})
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	q := companionRequest{Source: src, Target: filepath.Join(f.dst, "Renamed.mkv"), Mode: "copy"}
	run := func() {
		t.Helper()
		if err := transferCompanions(t.Context(), f.config, q); err != nil {
			t.Fatal(err)
		}
	}
	run()
	for _, suffix := range []string{".mka", ".flac", ".wav", ".ape", ".chs.SRT", ".cht.ass", ".eng.ssa"} {
		if _, err := os.Stat(filepath.Join(f.dst, "Renamed"+suffix)); err != nil {
			t.Fatal(suffix, err)
		}
	}
	// A case-insensitive disk allocates a numbered .srt alongside .SRT.
	entries, err := os.ReadDir(f.dst)
	if err != nil || len(entries) != 8 {
		t.Fatalf("outputs %v %v", entries, err)
	}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(f.dst, e.Name()))
		if err != nil || strings.Contains(string(b), "S02E02") || strings.Contains(string(b), "S01E03") || strings.Contains(string(b), "2001") || strings.Contains(string(b), "nested/") || strings.Contains(string(b), "unrelated") {
			t.Fatal(e.Name(), string(b), err)
		}
	}
	run()
	again, err := os.ReadDir(f.dst)
	if err != nil || len(again) != len(entries) {
		t.Fatal(again, err)
	}
}

func TestClassicCompanionModesAndOverwrite(t *testing.T) {
	for _, mode := range []string{"move", "copy", "link", "softlink"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "softlink" && runtime.GOOS == "windows" {
				t.Skip("symlink permission")
			}
			f := newDirectFixture(t, mode)
			if err := os.Mkdir(f.dst, 0755); err != nil {
				t.Fatal(err)
			}
			src := f.put(t, "Movie.mkv")
			track := f.put(t, "Movie.FLAC")
			dst := filepath.Join(f.dst, "Name.flac")
			if err := os.WriteFile(dst, []byte("old"), 0644); err != nil {
				t.Fatal(err)
			}
			neighbor := filepath.Join(f.dst, "other.flac")
			if err := os.Link(dst, neighbor); err != nil {
				t.Fatal(err)
			}
			q := companionRequest{Mode: mode, Source: src, Target: filepath.Join(f.dst, "Name.mp4")}
			if err := transferCompanions(t.Context(), f.config, q); err != nil {
				t.Fatal(err)
			}
			q.Overwrite = true
			if err := transferCompanions(t.Context(), f.config, q); err != nil {
				t.Fatal(err)
			}
			for path, want := range map[string]string{dst: "Movie.FLAC", neighbor: "old", src: "Movie.mkv"} {
				b, err := os.ReadFile(path)
				if err != nil || string(b) != want {
					t.Fatal(path, string(b), err)
				}
			}
			srcInfo, err := os.Stat(track)
			if mode == "move" {
				if !os.IsNotExist(err) {
					t.Fatal(err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			dstInfo, err := os.Stat(dst)
			if err != nil || (mode != "copy") != os.SameFile(srcInfo, dstInfo) {
				t.Fatal(mode, err)
			}
			if mode == "softlink" {
				if _, err := os.Readlink(dst); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestClassicCompanionSubtitleSlotsAndConcurrentWriters(t *testing.T) {
	f := newDirectFixture(t, "copy")
	if err := os.Mkdir(f.dst, 0755); err != nil {
		t.Fatal(err)
	}
	src := f.put(t, "Movie.mkv")
	sub := f.put(t, "Movie.eng.srt")
	q := companionRequest{Mode: "copy", Source: src, Target: filepath.Join(f.dst, "Renamed.mkv")}
	for i := 0; i < 5; i++ {
		tag := ".eng"
		if i > 0 {
			tag += fmt.Sprintf(".英文(%d)", i)
		}
		if err := os.WriteFile(filepath.Join(f.dst, "Renamed"+tag+".srt"), []byte("old"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := transferCompanions(t.Context(), f.config, q); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	last := filepath.Join(f.dst, "Renamed.eng.英文(5).srt")
	if data, err := os.ReadFile(last); err != nil || string(data) != "Movie.eng.srt" {
		t.Fatal(string(data), err)
	}
	if err := os.WriteFile(sub, []byte("new content, different size"), 0644); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(q)
	var out bytes.Buffer
	if err := CompanionCommand(t.Context(), f.config, bytes.NewReader(raw), &out); err != nil {
		t.Fatal(err)
	}
	var response struct {
		Code    int
		Message string
	}
	if err := json.Unmarshal(out.Bytes(), &response); err != nil || response.Code == 0 || !strings.Contains(response.Message, "占用") {
		t.Fatal(out.String())
	}
	if data, err := os.ReadFile(last); err != nil || string(data) != "Movie.eng.srt" {
		t.Fatal(string(data), err)
	}
}
