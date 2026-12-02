package httpserver

import (
	"context"
	"path/filepath"

	"github.com/0xforee/nas-tools/backend/internal/mediameta"
	"github.com/0xforee/nas-tools/backend/internal/wordconfig"
)

// organizationDirectoryNames includes the configured root but never its ancestors.
func organizationDirectoryNames(root, relative string) []string {
	if relative == "." || !filepath.IsLocal(relative) {
		return nil
	}
	var names []string
	for dir := filepath.Dir(relative); len(names) < 2; dir = filepath.Dir(dir) {
		if dir == "." {
			if base := filepath.Base(root); base != "." && base != string(filepath.Separator) {
				names = append(names, base)
			}
			break
		}
		names = append(names, filepath.Base(dir))
	}
	return names
}

func parsedFileIdentity(meta mediameta.Metadata) mediameta.FileIdentity {
	cn, en := mediameta.TitleNames(meta.Title)
	file := mediameta.FileIdentity{CN: cn, EN: en, Year: meta.Year, Kind: "电影"}
	if meta.Episodes.TV {
		file.Kind = "电视剧"
	}
	if meta.Episodes.Season != nil {
		file.Season = *meta.Episodes.Season
	}
	return file
}

func completeFileIdentity(ctx context.Context, meta *mediameta.Metadata, names []string, words []wordconfig.Word, options mediameta.LabelOptions) error {
	var dirs [2]*mediameta.FileIdentity
	for index, name := range names[:min(len(names), len(dirs))] {
		processed, err := wordconfig.ProcessWords(ctx, name, words)
		if err != nil {
			return err
		}
		parsed, err := mediameta.ParseWithOptions(ctx, processed.Title, "", options)
		if err != nil {
			return err
		}
		dir := parsedFileIdentity(parsed)
		dirs[index] = &dir
		if !dir.NeedsDirectory() {
			break
		}
	}
	file, err := parsedFileIdentity(*meta).WithDirectories(dirs[0], dirs[1])
	if err != nil {
		return err
	}
	if meta.Title == "" {
		meta.Title = mediameta.LookupName(file.CN, file.EN)
	}
	meta.Year, _ = file.Year.(string)
	meta.Episodes.TV = file.Kind == "电视剧"
	if season, ok := file.Season.(int); ok {
		meta.Episodes.Season = &season
	} else {
		meta.Episodes.Season = nil
	}
	return nil
}
