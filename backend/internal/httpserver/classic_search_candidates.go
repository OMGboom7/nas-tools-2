package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/externalindexer"
	"github.com/0xforee/nas-tools/backend/internal/filterconfig"
	"github.com/0xforee/nas-tools/backend/internal/mediameta"
	"github.com/0xforee/nas-tools/backend/internal/searchresults"
	"github.com/0xforee/nas-tools/backend/internal/siteconfig"
	"github.com/0xforee/nas-tools/backend/internal/wordconfig"
)

type classicSearchBatch struct {
	api         classicSearchAPI
	identity    *resourceSearchIdentity
	target      *classicKeywordMedia
	settings    map[string]any
	args        map[string]any
	scope       filterconfig.ReleaseScope
	words       []wordconfig.Word
	labels      mediameta.LabelOptions
	groups      []filterconfig.GroupInfo
	sites       map[string]siteconfig.Site
	localTarget *filterconfig.LocalTitleTarget
	choices     []filterconfig.TitleChoice
}

func (a classicSearchAPI) prepareBatch(ctx context.Context, target *classicKeywordMedia, settings map[string]any) (*classicSearchBatch, error) {
	b := &classicSearchBatch{api: a, target: target, settings: settings, sites: map[string]siteconfig.Site{}}
	var err error
	_, b.words, err = a.catalog.service.words.List(ctx)
	if err != nil {
		return nil, err
	}
	b.labels, err = mediameta.ReadLabelOptions(ctx, a.search.system)
	if err != nil {
		return nil, err
	}
	b.groups, err = a.catalog.service.filters.List(ctx)
	if err != nil {
		return nil, err
	}
	if target != nil {
		parsed, _, _, err := b.parse(ctx, target.Original, "")
		if err != nil {
			return nil, err
		}
		cn, en := mediameta.TitleNames(parsed.Title)
		label, original := "电影", "original_title"
		if text(target.TMDB["media_type"]) == "tv" {
			label, original = "电视剧", "original_name"
			for _, id := range slice(target.TMDB["genre_ids"]) {
				if text(id) == "16" {
					label = "动漫"
					break
				}
			}
		}
		ep := parsed.Episodes
		if ep.Season == nil && len(target.Season) > 0 {
			ep.Season = &target.Season[0]
			if len(target.Season) > 1 {
				ep.EndSeason = &target.Season[len(target.Season)-1]
			}
		}
		if ep.Episode == nil && len(target.Episode) > 0 {
			ep.Episode = &target.Episode[0]
			if len(target.Episode) > 1 {
				ep.EndEpisode = &target.Episode[len(target.Episode)-1]
			}
		}
		if truthy(objectValue(settings["laboratory"])["quick_search"]) {
			local := filterconfig.LocalTitleTarget{
				Movie: label == "电影", ID: text(target.TMDB["id"]), Input: target.Original,
				Original: text(target.TMDB[original]), Year: text(target.Year),
				Seasons: int(number(target.TMDB["number_of_seasons"])),
			}
			field, aliases := "name", "results"
			if local.Movie {
				field, aliases = "title", "titles"
			}
			local.CatalogName = text(target.TMDB[field])
			for _, raw := range slice(objectValue(target.TMDB["alternative_titles"])[aliases]) {
				alias := objectValue(raw)
				local.Aliases = append(local.Aliases, struct{ Country, Title string }{text(alias["iso_3166_1"]), text(alias["title"])})
			}
			for _, raw := range slice(target.TMDB["seasons"]) {
				local.AirDates = append(local.AirDates, text(objectValue(raw)["air_date"]))
			}
			b.localTarget = &local
		}
		b.identity = &resourceSearchIdentity{
			Title: text(target.Title), Chinese: cn, English: en, Kind: label, ID: text(target.TMDB["id"]),
			Year: target.Year, Language: text(target.TMDB["original_language"]), Original: text(target.TMDB[original]),
			Season: ep.Season, EndSeason: ep.EndSeason, Episode: ep.Episode, EndEpisode: ep.EndEpisode,
		}
	}
	return b, nil
}

func (b *classicSearchBatch) parse(ctx context.Context, title, description string) (mediameta.Metadata, string, string, error) {
	revised, err := wordconfig.ProcessWords(ctx, title, b.words)
	if err != nil {
		return mediameta.Metadata{}, "", "", err
	}
	sub, err := wordconfig.ProcessWords(ctx, description, b.words)
	if err != nil {
		return mediameta.Metadata{}, "", "", err
	}
	meta, err := mediameta.ParseWithOptions(ctx, revised.Title, sub.Title, b.labels)
	return meta, revised.Title, sub.Title, err
}

func classicScalar[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

func (b *classicSearchBatch) candidate(ctx context.Context, r externalindexer.Resource) (*searchresults.Candidate, error) {
	if truthy(b.args["seeders"]) && !r.Public && r.Seeders != nil && *r.Seeders == 0 {
		return nil, nil
	}
	m, title, sub, err := b.parse(ctx, r.Title, strings.TrimSpace(r.Labels+" "+r.Description))
	if err != nil || m.Title == "" {
		return nil, err
	}
	order, rule := 100, text(b.args["rule"])
	if site, ok := b.sites[r.IndexerID]; ok {
		if site.Priority != "" {
			priority, err := strconv.Atoi(site.Priority)
			if err != nil {
				return nil, err
			}
			order -= priority
		}
		if rule == "" {
			options, _, err := indexerSiteSettings(site.Note, nil)
			if err != nil {
				return nil, err
			}
			rule = text(options["rule"])
		}
	}
	group := int64(0)
	if rule != "" {
		group, err = strconv.ParseInt(rule, 10, 64)
		if err != nil {
			return nil, err
		}
	}
	edition := m.ClassicEdition()
	ep := m.Episodes
	f := filterconfig.ResourceFilter{
		Group: group,
		Metadata: filterconfig.TorrentMetadata{
			Title: title, Subtitle: sub, SizeBytes: float64(r.Size), Movie: !ep.TV, Episodes: ep.Count,
			RequireKnown: true, UploadFactor: r.UploadFactor, DownloadFactor: r.DownloadFactor,
		},
		Original: r.Title, Edition: edition.String(), Pixels: m.Resolution,
		ReleaseGroup: m.Team, Separator: b.labels.ReleaseSeparator,
		Quality: text(b.args["restype"]), Resolution: text(b.args["pix"]), Team: text(b.args["team"]),
		Promotion: text(b.args["sp_state"]), Include: text(b.args["include"]), Exclude: text(b.args["exclude"]),
		Keyword: text(b.args["key"]), Upload: r.UploadFactor, Download: r.DownloadFactor,
	}
	decision, err := f.Evaluate(ctx, b.groups)
	if err != nil || !decision.Matched {
		return nil, err
	}
	if decision.Team != "" {
		m.Team = decision.Team
	}
	scope := b.scope
	scope.Year = m.Year
	kind := "电影"
	if ep.TV {
		kind = "电视剧"
	}
	if b.target != nil {
		matched, err := b.matchesTarget(ctx, r, m)
		if err != nil || !matched {
			return nil, err
		}
		scope.Year = text(b.target.Year)
		kind = b.identity.Kind
	}
	scope.Seasons = brushEpisodeList(ep.Season, ep.EndSeason)
	if kind != "电影" && len(scope.Seasons) == 0 {
		scope.Seasons = []int{1}
	}
	scope.Episodes = brushEpisodeList(ep.Episode, ep.EndEpisode)
	if !scope.Matches() {
		return nil, nil
	}
	row := &searchresults.Candidate{
		Source: &searchresults.Source{IndexerID: r.IndexerID, MinimumSeedTime: r.MinimumSeedTime, MinimumRatio: r.MinimumRatio, HitAndRun: r.HitAndRun},
		Kind:   kind, Original: r.Title, Enclosure: r.DownloadURL, PageURL: r.PageURL,
		Description: r.Description, Labels: brushOptionalText(r.Labels), Size: r.Size,
		Site: r.Indexer, SiteOrder: order, ResourceOrder: decision.Order,
		Seeders: classicScalar(r.Seeders), Peers: classicScalar(r.Peers),
		UploadFactor: classicScalar(r.UploadFactor), DownloadFactor: classicScalar(r.DownloadFactor),
		Quality: brushOptionalText(edition.Source), Pixels: brushOptionalText(m.Resolution), Effect: brushOptionalText(edition.Effect),
		Video: brushOptionalText(m.ClassicVideoCodec()), Team: brushOptionalText(m.Team), Poster: "", Image: "",
	}
	if v := b.target; v != nil {
		row.Title, row.Year, row.TMDBID, row.Vote, row.Overview = v.Title, v.Year, v.TMDB["id"], math.RoundToEven(number(v.TMDB["vote_average"])*10)/10, v.TMDB["overview"]
		row.Season, row.EndSeason, row.Episode, row.EndEpisode = classicScalar(ep.Season), classicScalar(ep.EndSeason), classicScalar(ep.Episode), classicScalar(ep.EndEpisode)
		base := classicImageBase(b.settings)
		row.Poster = tmdbImageURL(base, text(v.TMDB["poster_path"]))
		row.Image = strings.Replace(tmdbImageURL(base, text(v.TMDB["backdrop_path"])), "/w500/", "/original/", 1)
	}
	return row, nil
}

func (b *classicSearchBatch) matchesTarget(ctx context.Context, r externalindexer.Resource, m mediameta.Metadata) (bool, error) {
	if b.identity.Kind == "电影" && m.Episodes.TV {
		return false, nil
	}
	imdb := text(objectValue(b.target.TMDB["external_ids"])["imdb_id"])
	if b.localTarget != nil {
		q := filterconfig.LocalTitleMatch{Target: *b.localTarget, Name: m.Title, Release: r.Title, Description: r.Description, Year: m.Year, Choices: b.choices}
		if m.Episodes.Season != nil {
			q.Season = *m.Episodes.Season
		}
		if m.Episodes.EndSeason != nil {
			q.EndSeason = *m.Episodes.EndSeason
		}
		decision := q.Decide()
		if decision.Lookup != "" {
			client, closeClient, err := recognitionAPIClient(b.settings, b.api.search.transport)
			if err != nil {
				return false, err
			}
			defer closeClient()
			rows, err := searchTMDBTitles(ctx, client, b.settings, titleQuery{Title: decision.Lookup, Kind: text(b.target.TMDB["media_type"]), Page: 1})
			if err != nil {
				return false, err
			}
			b.choices = []filterconfig.TitleChoice{}
			for _, row := range rows {
				var info struct {
					ID           int64
					Title, Name  string
					OriginalName string `json:"original_name"`
				}
				if err := json.Unmarshal(row.Info, &info); err != nil {
					return false, err
				}
				b.choices = append(b.choices, filterconfig.TitleChoice{ID: strconv.FormatInt(info.ID, 10), Title: info.Title, Name: info.Name, OriginalName: info.OriginalName})
			}
			q.Choices = b.choices
			decision = q.Decide()
		}
		return decision.Match, nil
	}
	if imdb != "" && imdb == r.IMDbID {
		return true, nil
	}
	if truthy(objectValue(b.settings["laboratory"])["simplify_library_notification"]) {
		hasTitle := func(name string) bool {
			return name != "" && (strings.Contains(r.Title, name) || strings.Contains(r.Description, name))
		}
		year := text(b.target.Year)
		if (hasTitle(b.target.Original) || hasTitle(b.identity.Original)) && (year == "" || hasTitle(year)) {
			return true, nil
		}
	}
	recognizer := *b.api.search.recognition
	recognizer.service = b.api.catalog.service
	result, fail := recognizer.recognizeKind(ctx, r.Title, r.Description, "")
	if fail != nil {
		return false, errors.New(fail.message)
	}
	return result != nil && result.kind == text(b.target.TMDB["media_type"]) && strconv.FormatInt(result.detail.ID, 10) == b.identity.ID, nil
}
