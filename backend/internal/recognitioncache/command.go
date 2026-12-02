package recognitioncache

import (
	"context"
	"encoding/json"
	"io"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/mediameta"
)

func ExpireEnabled(snapshot map[string]any) bool {
	lab, _ := snapshot["laboratory"].(map[string]any)
	switch value := lab["tmdb_cache_expire"].(type) {
	case bool:
		return value
	case string:
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "true", "y", "yes", "1", "on":
			return true
		}
	case int:
		return value == 1
	}
	return false
}

func Command(ctx context.Context, path, op string, in io.Reader, out io.Writer) error {
	var request Request
	var fields LegacyFields
	var err error
	legacy := IsCacheAction(op)
	var identity *mediameta.FileIdentity
	if op == "file-identity" {
		var parts struct{ File, Parent, Grandparent *mediameta.FileIdentity }
		decoder := json.NewDecoder(io.LimitReader(in, 1<<20))
		decoder.UseNumber()
		if err := decoder.Decode(&parts); err != nil {
			return err
		}
		if parts.File == nil {
			return ErrRequest
		}
		file, err := parts.File.WithDirectories(parts.Parent, parts.Grandparent)
		if err != nil {
			return err
		}
		identity = &file
		request.Key = file.CacheKey()
		if request.Key == "" {
			return json.NewEncoder(out).Encode(map[string]any{"file": file, "key": "", "cache": nil})
		}
		op = "get"
	} else if legacy {
		fields, err = readLegacyFields(in)
	} else {
		request, err = ReadRequest(in)
	}
	if err != nil {
		return err
	}

	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	dbPath := (config.Application{Path: path}).UserDatabasePath()
	if legacy {
		reply, err := RunLegacyAction(ctx, dbPath, op, fields)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(reply)
	}
	expire := false
	if op == "get" || op == "list" {
		snapshot, err := config.NewStore(path).Snapshot()
		if err != nil {
			return err
		}
		expire = ExpireEnabled(snapshot)
	}
	result, err := Run(ctx, dbPath, op, request, expire)
	if err != nil {
		return err
	}
	if identity != nil {
		return json.NewEncoder(out).Encode(map[string]any{"file": identity, "key": request.Key, "cache": result})
	}
	return json.NewEncoder(out).Encode(result)
}
