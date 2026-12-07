package httpserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/organization"
)

func TestMediaFileRenameEntryPoints(t *testing.T) {
	x := newLibraryHTTPFixture(t, false)
	const base = "/api/v1/organization/files"
	h, token := x.f.handler, x.f.token
	items := recoveryData[[]organizationRoot](t, nativeJSONRequest(h, "GET", base, token, ""))
	var root organizationRoot
	for _, item := range items {
		if item.Path == x.root {
			root = item
		}
	}
	if root.ID == "" {
		t.Fatal(items)
	}
	libraryWriteHTTP(t, x.root, "季 1/样片.mkv", "source")
	libraryWriteHTTP(t, x.root, "季 1/existing.mkv", "existing")
	list := recoveryData[[]organization.RecoveryBrowseEntry](t, nativeJSONRequest(h, "GET", base+"?root="+root.ID+"&path=%E5%AD%A3%201", token, ""))
	if len(list) != 2 {
		t.Fatal(list)
	}
	call := func(route, path, name string, status int) {
		t.Helper()
		var body any = map[string]string{"path": path, "name": name}
		if route == "/do" {
			body = map[string]any{"cmd": "rename_file", "data": body}
		}
		raw, _ := json.Marshal(body)
		r := nativeJSONRequest(h, "POST", route, token, string(raw))
		if r.Code != status {
			t.Fatalf("%s -> %s: %d %s", path, name, r.Code, r.Body.String())
		}
	}
	source := filepath.Join(root.Path, "季 1/样片.mkv")
	call("/do", source, "existing.mkv", 409)
	call(base+"/rename", source, "../outside", 400)
	call(base+"/rename", root.Path, "elsewhere", 400)
	call(base+"/rename", source, ".nastool-copy-hidden", 400)
	call(base+"/rename", source, "新片.mkv", 200)
	call("/do", source, "missing", 404)
	if data, err := os.ReadFile(filepath.Join(root.Path, "季 1/existing.mkv")); err != nil || string(data) != "existing" {
		t.Fatal(string(data), err)
	}
	outside := t.TempDir()
	libraryWriteHTTP(t, outside, "keep.txt", "keep")
	if err := os.Symlink(outside, filepath.Join(root.Path, "outside")); err != nil {
		t.Fatal(err)
	}
	call("/do", filepath.Join(root.Path, "outside", "keep.txt"), "moved.txt", 400)
	call("/do", filepath.Join(outside, "keep.txt"), "moved.txt", 400)
	if data, err := os.ReadFile(filepath.Join(outside, "keep.txt")); err != nil || string(data) != "keep" {
		t.Fatal(string(data), err)
	}
	call("/do", filepath.Join(root.Path, "outside"), "renamed-link", 200)
	if _, err := os.Readlink(filepath.Join(root.Path, "renamed-link")); err != nil {
		t.Fatal(err)
	}
	if r := nativeJSONRequest(h, "POST", base+"/rename", "", "{}"); r.Code != 401 {
		t.Fatal(r.Code)
	}
	in, _ := json.Marshal(map[string]string{"path": filepath.Join(root.Path, "季 1"), "name": "新目录"})
	var out strings.Builder
	if err := LibraryDirectoryCommand(context.Background(), x.f.path, "rename_file", strings.NewReader(string(in)), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "\"code\":0") {
		t.Fatal(out.String())
	}
	if data, err := os.ReadFile(filepath.Join(root.Path, "新目录/新片.mkv")); err != nil || string(data) != "source" {
		t.Fatal(string(data), err)
	}
}

func TestMediaFileRenameRespectsPendingJob(t *testing.T) {
	f, source, _, input, plan := organizationCopyFixture(t)
	organizationCreateJob(t, f, input, plan)
	name := filepath.Join(source, "Movie.2026.1080p.mkv")
	body, _ := json.Marshal(map[string]string{"path": name, "name": "other.mkv"})
	r := nativeJSONRequest(f.handler, "POST", "/api/v1/organization/files/rename", f.token, string(body))
	if r.Code != 409 {
		t.Fatal(r.Code, r.Body.String())
	}
	if _, err := os.Stat(name); err != nil {
		t.Fatal(err)
	}
}
