package httpserver

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/downloadhistory"
	"github.com/0xforee/nas-tools/backend/internal/mediameta"
	"github.com/0xforee/nas-tools/backend/internal/recognitioncache"
	"github.com/0xforee/nas-tools/backend/internal/wordconfig"
)

type verifiedDownloadIdentity struct {
	downloadhistory.Identity
	detail tmdbMediaDetails
}

func (api mediaNameAPI) verifyDownloadIdentity(ctx context.Context, scope downloadhistory.IdentityScope) (*verifiedDownloadIdentity, error) {
	id, err := downloadhistory.FindIdentity(ctx, api.service.databasePath, scope)
	if err != nil || id == nil {
		return nil, err
	}
	detail, err := fetchNativeTMDBDetails(ctx, api.service.configStore, api.service.client.Transport, id.Kind, id.TMDBID)
	if err != nil {
		// A stale provider ID falls through to ordinary filename recognition.
		return nil, ctx.Err()
	}
	title := detail.Title
	if id.Kind == "tv" {
		title = detail.Name
	}
	if strings.TrimSpace(title) == "" || detail.Attributes["media_type"] != nil && detail.Attributes["media_type"] != id.Kind {
		return nil, nil
	}
	return &verifiedDownloadIdentity{*id, detail}, nil
}

type mediaNameAPI struct {
	directories  []string
	downloadHint *verifiedDownloadIdentity
	videoLabels  string // Optional stream labels from the currently scanned file.
	service      subscriptionService
	categories   mediaCategoryAPI
}

func (api mediaNameAPI) serveAPIKey(response http.ResponseWriter, request *http.Request) {
	if api.service.configStore == nil {
		writeAPIError(response, 503, 503, "native media recognition is unavailable")
		return
	}
	snapshot, err := api.service.configStore.Snapshot()
	if err != nil {
		writeAPIError(response, 500, 500, "security configuration is unavailable")
		return
	}
	expected := text(objectValue(snapshot["security"])["api_key"])
	match := func(value string) bool {
		if expected == "" || value == "" || len(value) > 4096 {
			return false
		}
		wanted, supplied := sha256.Sum256([]byte(expected)), sha256.Sum256([]byte(value))
		return subtle.ConstantTimeCompare(wanted[:], supplied[:]) == 1
	}
	header := request.Header.Get("Authorization")
	if len(header) <= 4096 {
		fields := strings.Fields(header)
		if len(fields) != 0 && match(fields[len(fields)-1]) {
			api.serveHTTP(response, request)
			return
		}
	}
	if match(request.URL.Query().Get("apikey")) {
		api.serveHTTP(response, request)
		return
	}
	writeAPIError(response, 401, 401, "安全认证未通过，请检查ApiKey")
}

func (api mediaNameAPI) serveHTTP(w http.ResponseWriter, r *http.Request) {
	serviceDiagnostic(api.testName).serveForm(w, r)
}

func (api mediaNameAPI) testName(ctx context.Context, form url.Values) (map[string]any, *recognitionFailure) {
	if api.service.words == nil || api.service.configStore == nil || api.service.systemConfig == nil {
		return nil, &recognitionFailure{503, "native media recognition is unavailable"}
	}
	title, subtitle := form.Get("name"), form.Get("subtitle")
	if strings.TrimSpace(title) == "" {
		return map[string]any{"code": -1}, nil
	}
	if len(title) > 64<<10 || len(subtitle) > 64<<10 {
		return nil, &recognitionFailure{400, "media recognition input too large"}
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	result, failure := api.recognizeKind(ctx, title, subtitle, "")
	if failure != nil {
		return nil, failure
	}
	if result == nil {
		return map[string]any{"code": 0, "data": map[string]string{"name": "无法识别"}}, nil
	}
	return map[string]any{"code": 0, "data": result.data}, nil
}

type nativeRecognition struct {
	cacheKey              string
	cacheHit, expireCache bool
	libraryCategory       string
	data                  map[string]any
	meta                  mediameta.Metadata
	detail                tmdbMediaDetails
	kind                  string
	subtitle              string
}

type recognitionFailure struct {
	status  int
	message string
}

func (api mediaNameAPI) recognize(ctx context.Context, title, subtitle string) (*nativeRecognition, *recognitionFailure) {
	return api.recognizeSelected(ctx, title, subtitle, "", "", nil, nil)
}

func (api mediaNameAPI) recognizeKind(ctx context.Context, title, subtitle, forcedKind string) (*nativeRecognition, *recognitionFailure) {
	return api.recognizeMedia(ctx, title, subtitle, forcedKind, "", nil, nil, true)
}

func recognitionKey(meta mediameta.Metadata, kind string) string {
	label := "电影"
	switch kind {
	case "tv":
		label = "电视剧"
	case "anime":
		label = "动漫"
	}
	year, season := meta.Year, "None"
	if year == "" {
		year = "None"
	}
	if meta.Episodes.Season != nil {
		season = strconv.Itoa(*meta.Episodes.Season)
	}
	return fmt.Sprintf("[%s]%s-%s-%s", label, meta.Title, year, season)
}

func (api mediaNameAPI) recognizeSelected(ctx context.Context, title, subtitle, forcedKind, selectedID string, selectedEpisodes *mediameta.EpisodeInfo, selectedPart *string) (*nativeRecognition, *recognitionFailure) {
	return api.recognizeMedia(ctx, title, subtitle, forcedKind, selectedID, selectedEpisodes, selectedPart, false)
}

func (api mediaNameAPI) recognizeMedia(ctx context.Context, title, subtitle, forcedKind, selectedID string, selectedEpisodes *mediameta.EpisodeInfo, selectedPart *string, resource bool) (*nativeRecognition, *recognitionFailure) {
	cacheKind := forcedKind
	if forcedKind == "anime" {
		forcedKind = "tv"
	} // Old ANIME selects TV lookup; TMDB genres decide classification.
	if forcedKind != "" && forcedKind != "movie" && forcedKind != "tv" {
		return nil, &recognitionFailure{422, "invalid media type"}
	}
	if api.service.words == nil || api.service.configStore == nil || api.service.systemConfig == nil {
		return nil, &recognitionFailure{503, "native media recognition is unavailable"}
	}
	_, words, err := api.service.words.List(ctx)
	if err != nil {
		return nil, &recognitionFailure{500, "custom words are unavailable"}
	}
	processed, err := wordconfig.ProcessWords(ctx, title, words)
	if err != nil {
		return nil, &recognitionFailure{400, "invalid media title"}
	}
	processedSubtitle, err := wordconfig.ProcessWords(ctx, subtitle, words)
	if err != nil {
		return nil, &recognitionFailure{400, "invalid media subtitle"}
	}
	options, err := mediameta.ReadLabelOptions(ctx, api.service.systemConfig)
	if err != nil {
		return nil, &recognitionFailure{500, "media label configuration is unavailable"}
	}
	processed.Title = mediameta.AppendVideoLabels(processed.Title, api.videoLabels)
	meta, err := mediameta.ParseWithOptionsAndPart(ctx, processed.Title, processedSubtitle.Title, options, selectedPart)
	if err != nil {
		return nil, &recognitionFailure{400, "invalid media metadata"}
	}
	if selectedID == "" && len(api.directories) > 0 && (meta.Title == "" || meta.Year == "") {
		if err := completeFileIdentity(ctx, &meta, api.directories, words, options); err != nil {
			return nil, &recognitionFailure{400, "invalid directory metadata"}
		}
	}
	if meta.Title == "" && selectedID == "" {
		return nil, nil
	}
	kind, mediaType := "movie", "MOV"
	if forcedKind == "tv" || forcedKind == "" && meta.Episodes.TV {
		kind, mediaType = "tv", "TV"
	}
	if cacheKind == "" {
		cacheKind = kind
	}
	combinedKey := recognitionKey(meta, cacheKind)
	// Old Go versions could cache a bilingual name as a single string.
	// Use the original parser's preferred name for new lookups.
	if cn, en := meta.TitleNames(); cn != "" && en != "" {
		meta.Title = mediameta.LookupName(cn, en)
	}
	key := recognitionKey(meta, cacheKind)
	expireCache := false
	var cached recognitioncache.Entry
	if selectedID == "" && api.service.databasePath != "" {
		snapshot, err := api.service.configStore.Snapshot()
		if err != nil {
			return nil, &recognitionFailure{500, "media configuration is unavailable"}
		}
		expireCache = recognitioncache.ExpireEnabled(snapshot)
		cached, err = recognitioncache.Lookup(ctx, api.service.databasePath, key, expireCache)
		if err == nil && cached == nil && combinedKey != key {
			cached, err = recognitioncache.Lookup(ctx, api.service.databasePath, combinedKey, expireCache)
			if cached != nil {
				key = combinedKey
			}
		}
		if err != nil {
			return nil, &recognitionFailure{500, "recognition cache is unavailable"}
		}
		if cached.ID() == "0" {
			return nil, nil
		}
		if cached != nil {
			cachedKind := ""
			switch cached.Field("type") {
			case "电影":
				cachedKind = "movie"
			case "动漫", "电视剧":
				cachedKind = "tv"
			}
			if !numericTMDBID(cached.ID()) || cachedKind == "" || forcedKind != "" && cachedKind != forcedKind {
				cached = nil
			} else {
				kind = cachedKind
			}
		}
	}
	meta.Episodes.TV = kind == "tv"
	if selectedEpisodes != nil {
		meta.Episodes = *selectedEpisodes
	}
	input := subscriptionUpsertRequest{Name: meta.Title, Year: meta.Year, Type: mediaType}
	id := selectedID
	if cached != nil {
		id = cached.ID()
	}
	if id == "" {
		id, err = api.service.resolveNativeMediaID(ctx, input, true)
	}
	if err == nil && id == "" && !meta.Episodes.TV && forcedKind == "" {
		input.Type, kind = "TV", "tv"
		id, err = api.service.resolveNativeMediaID(ctx, input, true)
	}
	var assisted recognitionMatch
	if resource && id == "" && err == nil && ctx.Err() == nil {
		snapshot, e := api.service.configStore.Snapshot()
		if e != nil {
			return nil, &recognitionFailure{500, "media configuration is unavailable"}
		}
		assisted, e = resourceTitleAssistance(ctx, snapshot, api.service.client.Transport, meta.Title, title, cacheKind, forcedKind)
		if e != nil {
			return nil, &recognitionFailure{502, "media title assistance unavailable"}
		}
		if row := assisted.Row; row != nil {
			kind, id = text(row["media_type"]), text(row["id"])
		}
	}
	if err != nil {
		return nil, &recognitionFailure{502, "media identity lookup failed"}
	}
	if id == "" {
		return nil, nil
	}
	meta.Episodes.TV = kind == "tv"
	var detail tmdbMediaDetails
	if hint := api.downloadHint; hint != nil && hint.Kind == kind && hint.TMDBID == id {
		detail = hint.detail
	} else if assisted.fullDetail {
		raw, marshalErr := json.Marshal(assisted.Row)
		if marshalErr != nil {
			return nil, &recognitionFailure{502, "invalid assisted media details"}
		}
		detail, err = decodeTMDBDetails(raw, id)
	} else {
		detail, err = fetchNativeTMDBDetails(ctx, api.service.configStore, api.service.client.Transport, kind, id)
	}
	if err != nil {
		return nil, &recognitionFailure{502, "media details are unavailable"}
	}
	verifiedTitle, date, typeName := detail.Title, detail.ReleaseDate, "电影"
	if kind == "tv" {
		verifiedTitle, date, typeName = detail.Name, detail.FirstAirDate, "电视剧"
	}
	if strings.TrimSpace(verifiedTitle) == "" {
		return nil, &recognitionFailure{502, "invalid media details"}
	}
	categoryKind := kind
	if kind == "tv" && animationDetail(detail) {
		categoryKind, typeName = "anime", "动漫"
	}
	category, err := api.categories.match(categoryKind, detail.Attributes)
	if err != nil {
		return nil, &recognitionFailure{502, "media category configuration is unavailable"}
	}
	libraryCategory, err := api.recognitionLibraryCategory(kind, detail, category)
	if err != nil {
		return nil, &recognitionFailure{502, "media library category configuration is unavailable"}
	}
	year := meta.Year
	if selectedID != "" {
		year = ""
		meta.Title = verifiedTitle
	}
	if len(date) >= 4 {
		if _, err := strconv.Atoi(date[:4]); err == nil {
			year = date[:4]
		}
	}
	if cached != nil {
		if title := cached.Field("title"); title != "" {
			verifiedTitle = title
			meta.Title = title
		}
		if recorded := cached.Field("year"); recorded != "" {
			year = recorded
			meta.Year = recorded
		}
	}
	link := "https://www.themoviedb.org/" + kind + "/" + id
	seasonEpisode, episodeLink := "", ""
	if meta.Episodes.Season != nil {
		seasonEpisode = fmt.Sprintf("S%02d", *meta.Episodes.Season)
		if meta.Episodes.EndSeason != nil {
			seasonEpisode += fmt.Sprintf("-S%02d", *meta.Episodes.EndSeason)
		}
		episodeLink = link + "/season/" + strconv.Itoa(*meta.Episodes.Season)
	}
	if meta.Episodes.Episode != nil {
		seasonEpisode += fmt.Sprintf("E%02d", *meta.Episodes.Episode)
		if meta.Episodes.EndEpisode != nil {
			seasonEpisode += fmt.Sprintf("-E%02d", *meta.Episodes.EndEpisode)
		}
		if episodeLink != "" {
			episodeLink += "/episode/" + strconv.Itoa(*meta.Episodes.Episode)
		}
	}
	edition := meta.ClassicEdition()
	return &nativeRecognition{cacheKey: key, cacheHit: cached != nil, expireCache: expireCache, libraryCategory: libraryCategory, meta: meta, detail: detail, kind: kind, subtitle: processedSubtitle.Title, data: map[string]any{
		"type": typeName, "name": meta.Title, "title": verifiedTitle, "year": year,
		"season_episode": seasonEpisode, "part": meta.PartLabel(), "tmdbid": detail.ID, "tmdblink": link, "tmdb_S_E_link": episodeLink,
		"category": category, "restype": edition.Source, "effect": edition.Effect, "pix": meta.Resolution,
		"team": meta.Team, "customization": meta.Customization, "video_codec": meta.ClassicVideoCodec(), "audio_codec": meta.AudioCodec,
		"org_string": title, "rev_string": processed.Title, "ignored_words": processed.Ignored, "replaced_words": processed.Replaced, "offset_words": processed.Offsets,
	}}, nil
}
