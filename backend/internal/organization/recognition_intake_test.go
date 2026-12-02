package organization

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/transfercache"
)

func TestRecognitionIntakeDirectoryAndExplicitSelections(t *testing.T) {
	f := newDirectFixture(t, "copy")
	two := f.put(t, "Show.EP02-EP03.mkv")
	four := f.put(t, "Season/Show.EP04.mkv")
	for _, name := range []string{"Show.EP00.mkv", "Show.EP01.mkv", "Show.EP05.mkv", "extras/Show.EP03.mkv", ".ignore/Show.EP03.mkv", "#recycle/Show.EP03.mkv", "Show.EP03.srt"} {
		f.put(t, name)
	}
	if err := os.Symlink(two, filepath.Join(f.src, "Show.EP03.mkv")); err != nil {
		t.Fatal(err)
	}
	q := intakeRequest{Path: f.src, Minimum: "0"}
	part := "Part A"
	q.Episode.Format, q.Episode.Details, q.Episode.Offset, q.Episode.Part = "Show.{ep}.mkv", "2,4", 1, &part
	ctx := context.Background()
	got, err := recognitionIntake(ctx, f.config, q)
	if err != nil || !got.Success || !slices.Equal(got.Files, []string{two, four}) {
		t.Fatalf("scan: %+v %v", got, err)
	}
	n := got.Episodes[two]
	if n.Start != 3 || n.End == nil || *n.End != 4 || n.Part == nil || *n.Part != part || got.Episodes[four].Start != 5 {
		t.Fatal(got.Episodes)
	}
	q.Minimum = "1"
	if _, err := recognitionIntake(ctx, f.config, q); err == nil {
		t.Fatal("small files matched directory scan")
	}
	q.Files = []string{four, two}
	got, err = recognitionIntake(ctx, f.config, q)
	if err != nil || !slices.Equal(got.Files, q.Files) {
		t.Fatalf("explicit: %+v %v", got, err)
	}
	q.Files = nil
	q.Path = four
	q.Episode.Format = "different.{ep}.mkv"
	q.Episode.Details = "6-8"
	got, err = recognitionIntake(ctx, f.config, q)
	n = got.Episodes[four]
	if err != nil || !slices.Equal(got.Files, []string{four}) || n.Start != 7 || n.End == nil || *n.End != 9 {
		t.Fatalf("single: %+v %v", got, err)
	}

	q.Path = f.src
	q.Files = []string{two, filepath.Join(f.src, "..", "config.yaml")}
	raw, _ := json.Marshal(q)
	var response bytes.Buffer
	if err := RecognitionIntakeCommand(ctx, f.config, "recognition-intake", bytes.NewReader(raw), &response); err != nil {
		t.Fatal(err)
	}
	var failed intakeResult
	if err := json.Unmarshal(response.Bytes(), &failed); err != nil || failed.Success || failed.Message == "" || len(failed.Files) != 0 {
		t.Fatal(response.String())
	}
}

func TestRecognitionIntakeDiscAndHistory(t *testing.T) {
	f := newDirectFixture(t, "copy")
	ctx := context.Background()
	movie := f.put(t, "Movie.mkv")
	disk := filepath.Join(f.src, "Collection")
	var clip string
	for _, vol := range []string{"Disc1", "Disc2"} {
		f.put(t, "Collection/"+vol+"/BDMV/index.bdmv")
		clip = f.put(t, "Collection/"+vol+"/BDMV/STREAM/00001.m2ts")
	}
	for _, p := range []string{disk, filepath.Dir(clip), filepath.Dir(filepath.Dir(clip)), clip, movie, f.src} {
		raw, _ := json.Marshal(intakeRequest{Path: p})
		var b bytes.Buffer
		if err := RecognitionIntakeCommand(ctx, f.config, "locate-disc", bytes.NewReader(raw), &b); err != nil {
			t.Fatal(err)
		}
		var got string
		want := filepath.Join(disk, "Disc2")
		switch p {
		case disk:
			want = disk
		case movie, f.src:
			want = ""
		}
		if err := json.Unmarshal(b.Bytes(), &got); err != nil || got != want {
			t.Fatalf("%s: %q want %q", p, got, want)
		}
	}
	q := intakeRequest{Path: f.src, Minimum: "0", Monitor: true}
	q.Episode.Details = "3"
	got, err := recognitionIntake(ctx, f.config, q)
	if err != nil || !slices.Equal(got.Files, []string{movie, disk}) || !got.Discs[disk] || len(got.Discs) != 1 {
		t.Fatalf("mixed directory: %+v %v", got, err)
	}
	for _, p := range got.Files {
		raw, _ := json.Marshal(map[string]string{"path": p})
		if err := transfercache.Command(ctx, f.config, "record", bytes.NewReader(raw), io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	got, err = recognitionIntake(ctx, f.config, q)
	if err != nil || !got.Success || len(got.Files)+len(got.Episodes)+len(got.Discs) != 0 || got.Message == "" {
		t.Fatalf("history: %+v %v", got, err)
	}
	q.Monitor = false
	q.Files = []string{movie}
	got, err = recognitionIntake(ctx, f.config, q)
	if err != nil || !slices.Equal(got.Files, []string{movie}) {
		t.Fatalf("manual: %+v %v", got, err)
	}
	q.Files = []string{f.put(t, "skip.mkv")}
	got, err = recognitionIntake(ctx, f.config, q)
	if err != nil || !got.Success || len(got.Files) != 0 || got.Message == "" {
		t.Fatalf("ignore: %+v %v", got, err)
	}
	if err := RecognitionIntakeCommand(ctx, f.config, "recognition-intake", strings.NewReader(`{"path":"/","extra":1}`), io.Discard); err == nil {
		t.Fatal("malformed request accepted")
	}
}
