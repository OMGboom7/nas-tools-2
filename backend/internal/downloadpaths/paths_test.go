package downloadpaths

import (
	"bytes"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSelectionAndPlacement(t *testing.T) {
	root := t.TempDir()
	unmounted := filepath.Join(root, "not-mounted")
	rules := []Rule{
		{Type: "电视剧", Save: "/shows"},
		{Type: "电影", Category: "动画", Save: "/animated"},
		{Type: "电影", Category: "华语", Save: "/films", Local: root, Label: "film"},
		{Save: "/remote", Local: unmounted, Label: "other"},
	}
	q := Request{Rules: rules, Type: "电影", Category: "华语", Size: "1 KiB", FirstFile: "剧名.mkv"}
	want := Plan{Directory: "/films", Container: root, Label: "film", History: filepath.Join(root, "剧名.mkv"), Subtitles: root}
	check := func(want Plan) {
		t.Helper()
		got, err := Select(q)
		if err != nil || got != want {
			t.Fatalf("got %#v, %v; want %#v", got, err, want)
		}
	}
	check(want)
	q.Size = "999,999 PiB"
	check(Plan{Directory: "/remote", Container: unmounted, Label: "other", History: filepath.Join(unmounted, "剧名.mkv"), Subtitles: unmounted})
	q.SkipSizeCheck = true
	check(want)
	q.Folder = "剧名"
	want.History = filepath.Join(root, q.Folder)
	want.Subtitles = want.History
	check(want)
	q.Directory = "/remote/tv"
	want = Plan{Directory: q.Directory, Container: q.Directory, History: filepath.Join(unmounted, "tv", q.Folder), Subtitles: filepath.Join(unmounted, "tv", q.Folder)}
	check(want)
	q.Folder, q.FirstFile = "", ""
	want.History, want.Subtitles = "", filepath.Join(unmounted, "tv")
	check(want)
	q.Folder = "../outside"
	if _, err := Select(q); err == nil {
		t.Fatal("accepted unsafe layout")
	}
	q = Request{Rules: []Rule{{Label: "standalone"}}}
	check(Plan{Label: "standalone"})
	q = Request{Directory: "/downloads"}
	check(Plan{Directory: "/downloads", Container: "/downloads"})
}

func TestOrderedMapping(t *testing.T) {
	rules := []Rule{{Save: "/a", Local: "/local"}, {Save: "/a/b", Local: "/specific"}, {Save: "/same"}, {Save: `C:\Films`, Local: "/film"}}
	for _, test := range []struct {
		path string
		want Location
	}{
		{"/a/b/a/c", Location{"/local/b/a/c", true}}, {"/another", Location{"/another", false}},
		{"/a", Location{"/local", true}}, {"/same/x", Location{"/same/x", true}},
		{`C:\Films\2026`, Location{"/film/2026", true}}, {"", Location{}},
	} {
		got := Map(test.path, rules)
		if filepath.ToSlash(got.Path) != test.want.Path || got.Matched != test.want.Matched {
			t.Fatal(test, got)
		}
	}
}

func TestCompletedClientPaths(t *testing.T) {
	rules := []Rule{{Save: "/data", Local: "/media"}}
	tasks := []Task{
		{ID: "a", Directory: "/data", Tags: "other, NT", Labels: []string{"NT"}, Name: "one", Content: "/data/folder/data/one"},
		{ID: "b", Directory: "/data", Tags: "已整理, NT", Labels: []string{"NT", "已整理"}, Name: "two"},
		{ID: "c", Directory: "/data2", Tags: "NT", Labels: []string{"NT"}, Name: "three"},
		{ID: "d", Directory: "/data", Tags: "NT", Labels: []string{"NT"}, Name: "../outside", Content: "/outside"},
		{ID: "e", Directory: "/data", Tags: "other", Labels: []string{"other"}, Name: "five"},
	}
	for _, tc := range []struct {
		client string
		files  []string
	}{
		{"qbittorrent", []string{"/media/folder/data/one"}},
		{"transmission", []string{"/media/one"}},
		{"aria2", []string{"/media/one", "/media/two", "/media/five"}},
	} {
		got := completedTasks(tc.client, "NT", true, rules, tasks)
		var files []string
		for _, f := range got {
			files = append(files, f.Path)
			if tc.client == "transmission" && (f.Labels == nil || !reflect.DeepEqual(*f.Labels, []string{"NT"})) {
				t.Fatal(f)
			}
		}
		if !reflect.DeepEqual(files, tc.files) {
			t.Fatal(tc.client, files)
		}
	}
	got := completedTasks("qbittorrent", "", false, rules, tasks[2:3])
	if len(got) != 1 || got[0].Path != "/data2/three" {
		t.Fatal(got)
	}
}

func TestClassicSizeFormatsAndCommand(t *testing.T) {
	for text, want := range map[string]float64{"1.5 GiB": 1.5 * (1 << 30), "1.5G": 2, "1024": 1024, "1,024.5 KB": 1024.5 * 1024, "unknown": 0, "": 0} {
		if got := sizeBytes(text); got != want {
			t.Fatal(text, got, want)
		}
	}
	for _, body := range []string{"{}", "null"} {
		var out bytes.Buffer
		if err := Command("map", strings.NewReader(body+" {}"), &out); err == nil || out.Len() != 0 {
			t.Fatal("invalid input accepted")
		}
	}
}
