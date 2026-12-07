package httpserver

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
	"github.com/0xforee/nas-tools/backend/internal/downloadhistory"
	"github.com/0xforee/nas-tools/backend/internal/mediameta"
)

func classicOrdinalRange(prefix string, nums []int) string {
	if len(nums) == 0 {
		return ""
	}
	v := fmt.Sprintf("%s%02d", prefix, nums[0])
	if len(nums) > 1 {
		v += fmt.Sprintf("-%s%02d", prefix, nums[len(nums)-1])
	}
	return v
}

func (a classicWebDownloads) media(ctx context.Context, i classicWebItem, user string, cfg map[string]any) (map[string]any, downloadhistory.Notice, downloaderconfig.ClassicAcknowledgement, error) {
	n := downloadhistory.Notice{Source: "WEB", User: user, Site: i.Site, Size: i.Size, Torrent: i.Title, Seeders: i.seeders, Promotion: i.Promotion(), Description: i.Description}
	var h downloaderconfig.ClassicAcknowledgement
	r := a.recognition
	if r.service.words == nil {
		return nil, n, h, errors.New("word configuration unavailable")
	}
	recognitionTitle := i.Title
	if i.prepared != nil && strings.HasSuffix(strings.ToLower(recognitionTitle), ".torrent") {
		recognitionTitle = recognitionTitle[:len(recognitionTitle)-len(".torrent")]
	}
	processed, err := r.service.words.Process(ctx, recognitionTitle)
	if err != nil {
		return nil, n, h, err
	}
	sub, err := r.service.words.Process(ctx, i.Description)
	if err != nil {
		return nil, n, h, err
	}
	labels, err := mediameta.ReadLabelOptions(ctx, r.service.systemConfig)
	if err != nil {
		return nil, n, h, err
	}
	meta, err := mediameta.ParseWithOptions(ctx, processed.Title, sub.Title, labels)
	if err != nil {
		return nil, n, h, err
	}
	info, _ := classicLocalTitle(i.Title, processed, meta)
	info["site"], info["enclosure"], info["page_url"], info["size"] = brushOptionalText(i.Site), i.Enclosure, brushOptionalText(i.PageURL), i.Size
	info["seeders"], info["upload_volume_factor"], info["download_volume_factor"] = i.seeders, classicScalar(i.UploadFactor), classicScalar(i.DownloadFactor)
	info["description"], info["subtitle"] = i.Description, sub.Title
	name, year := meta.Title, meta.Year
	season := strings.TrimSpace(classicOrdinalRange("S", info["season"].([]int)) + " " + classicOrdinalRange("E", info["episode"].([]int)))
	if info["type"] == "电影" {
		season = ""
	}
	app := objectValue(cfg["app"])
	if meta.Title == "" || text(app["rmt_tmdbkey"]) == "" {
		return nil, n, h, errors.New("media identity unavailable")
	}
	match, failure := r.recognizeKind(ctx, recognitionTitle, i.Description, "")
	if failure != nil {
		return nil, n, h, errors.New(failure.message)
	}
	if match != nil {
		d := match.data
		detail := match.detail.Attributes
		name, year = text(d["title"]), text(d["year"])
		info["title"], info["year"], info["type"], info["category"] = name, year, d["type"], d["category"]
		info["id"], info["tmdb_id"], info["media_type"], info["vote"] = d["tmdbid"], d["tmdbid"], d["type"], detail["vote_average"]
		info["overview"], info["link"] = detail["overview"], d["tmdblink"]
		poster := tmdbImageURL(classicImageBase(cfg), text(detail["poster_path"]))
		backdrop := strings.Replace(tmdbImageURL(classicImageBase(cfg), text(detail["backdrop_path"])), "/w500/", "/original/", 1)
		fanartID := text(d["tmdbid"])
		if match.kind == "tv" {
			fanartID = text(objectValue(detail["external_ids"])["tvdb_id"])
		}
		thumb := ""
		if numericTMDBID(fanartID) {
			art, e := lookupFanartImages(ctx, a.service.configStore, match.kind, fanartID, a.service.client.Transport)
			if e == nil {
				thumb = art.Images["thumb"]
				if poster == "" {
					poster = art.Images["poster"]
				}
			}
		}
		info["poster"], info["backdrop"] = poster, backdrop
		h.Image = backdrop
		if h.Image == "" {
			h.Image = poster
		}
		if thumb != "" {
			h.Image = thumb
		}
		vote := number(detail["vote_average"])
		if vote > 0 && vote <= 10 {
			n.Stars = "评分：" + strings.Repeat("★", int(vote))
		}
		h.Media = downloadhistory.Media{}
		for key, v := range map[string]any{"TITLE": name, "YEAR": year, "TYPE": d["type"], "TMDBID": d["tmdbid"], "SE": season, "VOTE": detail["vote_average"], "POSTER": poster, "OVERVIEW": detail["overview"], "TORRENT": i.Title, "ENCLOSURE": i.Enclosure, "SITE": info["site"], "DESC": i.Description} {
			if v == nil {
				h.Media[key] = nil
			} else {
				s := text(v)
				h.Media[key] = &s
			}
		}
	}
	if name == "" {
		name = i.Title
	}
	n.Title = name
	if year != "" {
		n.Title += " (" + year + ")"
	}
	if season != "" {
		n.Title += " " + season
	}
	edition := meta.ClassicEdition()
	for _, v := range []string{edition.Source, edition.Effect, meta.Resolution} {
		if v != "" {
			n.Quality += " " + v
		}
	}
	if _, err := strconv.ParseUint(i.Size, 10, 64); err == nil {
		n.Size = brushFileSize(i.Size)
	}
	if domain := strings.TrimRight(text(app["domain"]), "/"); domain != "" {
		if !strings.HasPrefix(domain, "http") {
			domain = "http://" + domain
		}
		h.Link = domain + "?next=downloading"
	}
	return info, n, h, nil
}
