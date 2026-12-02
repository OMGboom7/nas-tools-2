package filetransfer

import (
	"encoding/json"
	"github.com/0xforee/nas-tools/backend/internal/testutil/s3test"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCompanionMinIOStatAndFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	script := `#!/bin/sh
[ "$1" = "--json" ] && [ "$2" = "stat" ] || exit 80
case "$3" in
NASTOOL/bucket/existing.srt) echo '{"status":"success","type":"file","size":37}' ;;
NASTOOL/bucket/missing.srt) echo '{"status":"error","error":{"cause":{"message":"Object does not exist","error":{}}}}' >&2; exit 1 ;;
NASTOOL/bucket/private.srt) echo '{"status":"error","error":{"cause":{"message":"Access Denied"}}}' >&2; exit 1 ;;
*) echo '{"status":"success","type":"folder","size":0}' ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "mc"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"minio", "miniocopy"} {
		for _, tt := range []struct {
			name         string
			size         int64
			exists, fail bool
		}{{"existing", 37, true, false}, {"missing", 0, false, false}, {"private", 0, false, true}, {"dir", 0, false, true}} {
			size, exists, err := CompanionSize(t.Context(), mode, "/bucket/"+tt.name+".srt")
			if size != tt.size || exists != tt.exists || (err != nil) != tt.fail {
				t.Fatalf("%s %s: %d %v %v", mode, tt.name, size, exists, err)
			}
		}
	}
}

func TestCompanionMinIOClient(t *testing.T) {
	if _, err := exec.LookPath("mc"); err != nil {
		t.Skip("MinIO client not installed")
	}
	s := s3test.New(t)
	conf := t.TempDir()
	t.Setenv("MC_CONFIG_DIR", conf)
	t.Setenv("MC_HOST_NASTOOL", "")
	t.Setenv("MC_NO_COLOR", "true")
	store := map[string]string{"url": s.HTTP.URL, "accessKey": s3test.AccessKey, "secretKey": s3test.SecretKey, "api": "S3v4", "path": "on"}
	raw, _ := json.Marshal(map[string]any{"version": "10", "aliases": map[string]any{"NASTOOL": store}})
	if err := os.WriteFile(filepath.Join(conf, "config.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	cas := filepath.Join(conf, "certs", "CAs")
	if err := os.MkdirAll(cas, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cas, "fixture.crt"), s.CA, 0600); err != nil {
		t.Fatal(err)
	}
	s.Put("bucket/known.srt", []byte("known"))
	for _, target := range []string{"missing", "known"} {
		size, exists, err := CompanionSize(t.Context(), "miniocopy", "/bucket/"+target+".srt")
		if err != nil || exists != (target == "known") || exists && size != 5 {
			t.Fatal(target, size, exists, err)
		}
	}
	for _, mode := range []string{"miniocopy", "minio"} {
		src := filepath.Join(t.TempDir(), "clip.srt")
		if err := os.WriteFile(src, []byte("subtitle"), 0600); err != nil {
			t.Fatal(err)
		}
		key := "bucket/" + mode + ".srt"
		if err := TransferCompanion(t.Context(), mode, src, "/"+key, false); err != nil {
			t.Fatal(mode, err)
		}
		data, ok := s.Get(key)
		if !ok || string(data) != "subtitle" {
			t.Fatalf("%s missing %s; fixture keys %q", mode, key, s.Keys())
		}
		_, err := os.Stat(src)
		if (mode == "minio") != os.IsNotExist(err) {
			t.Fatalf("%s source: %v", mode, err)
		}
	}

}

func TestRemotePublishKeepsVersionsOnUncertainReplacement(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX MinIO fixture")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FIXTURE_REMOTE", dir)
	const mc = `#!/bin/sh
set -eu
case "$1" in
--json)
  [ "$2" = stat ]
  object="$FIXTURE_REMOTE/${3#NASTOOL/}"
  if [ -f "$object" ]; then
    size=$(wc -c < "$object")
    echo "{\"status\":\"success\",\"type\":\"file\",\"size\":$size}"
  else
    echo '{"status":"error","error":{"cause":{"error":{"Code":"NoSuchKey"}}}}'
    exit 1
  fi ;;
cat) cat "$FIXTURE_REMOTE/${2#NASTOOL/}" ;;
cp)
  target="$FIXTURE_REMOTE/${3#NASTOOL/}"
  case "$2" in
    NASTOOL/*) source="$FIXTURE_REMOTE/${2#NASTOOL/}" ;;
    *) source="$2" ;;
  esac
  case "$2:$3" in
    NASTOOL/*:NASTOOL/bucket/film.mkv) printf partial > "$target"; exit 31 ;;
  esac
  cp "$source" "$target" ;;
*) exit 90 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "mc"), []byte(mc), 0700); err != nil {
		t.Fatal(err)
	}
	bucket := filepath.Join(dir, "bucket")
	if err := os.Mkdir(bucket, 0700); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(bucket, "film.mkv")
	src := filepath.Join(dir, "input.mkv")
	for p, data := range map[string]string{src: "new", dest: "old"} {
		if err := os.WriteFile(p, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const key = "/bucket/film.mkv"
	prior, err := RemoteFileDigest(t.Context(), "minio", key, 3)
	if err != nil {
		t.Fatal(err)
	}
	err = PublishRemoteFile(t.Context(), "minio", src, key, prior)
	if err == nil {
		t.Fatal("unacknowledged publication succeeded")
	}
	backups, e := filepath.Glob(filepath.Join(bucket, ".nastool-upload-*.previous"))
	if e != nil || len(backups) != 1 || !strings.Contains(err.Error(), filepath.Base(backups[0])) {
		t.Fatal(backups, err, e)
	}
	for p, want := range map[string]string{src: "new", dest: "partial", backups[0]: "old", strings.TrimSuffix(backups[0], ".previous"): "new"} {
		raw, e := os.ReadFile(p)
		if e != nil || string(raw) != want {
			t.Fatal(p, string(raw), e)
		}
	}
}
