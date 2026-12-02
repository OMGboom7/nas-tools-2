package filetransfer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"strings"
)

type directoryOutput struct{ data bytes.Buffer }

func (b *directoryOutput) Write(p []byte) (int, error) {
	if len(p) > (16<<20)-b.data.Len() {
		return 0, errors.New("远端目录清单过大")
	}
	return b.data.Write(p)
}

// RemoteEntries lists one level only. Object stores need no directory marker
// for files under a prefix. Never treat access or protocol errors as absence.
func RemoteEntries(ctx context.Context, mode, directory string) (map[string]bool, error) {
	client, key, err := remoteAddress(mode, directory)
	if err != nil {
		return nil, err
	}
	var cmd *exec.Cmd
	if client == "mc" {
		cmd = remoteCommand(ctx, client, "--json", "ls", strings.TrimSuffix(key, "/")+"/")
	} else {
		cmd = remoteCommand(ctx, client, "lsjson", "--no-mimetype", key)
	}
	var out directoryOutput
	cmd.Stdout = &out
	if client == "mc" {
		cmd.Stderr = &out
	}
	err = cmd.Run()
	names := map[string]bool{}
	if client == "rclone" {
		if err != nil {
			var e *exec.ExitError
			if errors.As(err, &e) && (e.ExitCode() == 3 || e.ExitCode() == 4) {
				return names, nil
			}
			return nil, err
		}
		var entries []struct {
			Name  string
			IsDir bool
		}
		if json.Unmarshal(out.data.Bytes(), &entries) != nil || entries == nil {
			return nil, errors.New("远端目录清单无效")
		}
		for _, e := range entries {
			names[e.Name] = e.IsDir
		}
		return names, nil
	}
	dec := json.NewDecoder(&out.data)
	for {
		var e struct {
			Status, Type, Key string
			Error             struct {
				Cause struct {
					Message string
					Error   struct{ Code string }
				}
			}
		}
		if readErr := dec.Decode(&e); readErr == io.EOF {
			break
		} else if readErr != nil {
			return nil, readErr
		}
		if len(names) == 0 && e.Status == "error" && err != nil && (e.Error.Cause.Error.Code == "NoSuchKey" || e.Error.Cause.Error.Code == "NoSuchObject" || e.Error.Cause.Message == "Object does not exist") {
			return names, nil
		}
		if e.Status != "success" || (e.Type != "file" && e.Type != "folder") || e.Key == "" {
			return nil, errors.New("远端目录清单无效")
		}
		names[strings.TrimSuffix(e.Key, "/")] = e.Type == "folder"
	}
	return names, err
}
