package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/externalindexer"
	"github.com/0xforee/nas-tools/backend/internal/organization"
	"github.com/0xforee/nas-tools/backend/internal/recognitioncache"
	"github.com/0xforee/nas-tools/backend/internal/siteconfig"
	"golang.org/x/net/html/charset"
)

type subscriptionRSSAPI struct {
	runner  *subscriptionSearchRunner
	mu      sync.Mutex
	running bool
}
type subscriptionRSSResult struct {
	Subscriptions int                      `json:"subscriptions"`
	Submitted     int                      `json:"submitted"`
	Completed     int                      `json:"completed"`
	Failed        int                      `json:"failed"`
	Queued        int                      `json:"queued,omitempty"`
	Skipped       int                      `json:"skipped,omitempty"`
	Failures      []subscriptionRSSFailure `json:"failures,omitempty"`
}

type subscriptionRSSFailure struct {
	Type   string `json:"type"`
	ID     int64  `json:"id"`
	Status int    `json:"status"`
}

func (api *subscriptionRSSAPI) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if api.runner == nil || api.runner.planner.runner.download.service.auth == nil {
		writeAPIError(w, 503, 503, "native subscription RSS is unavailable")
		return
	}
	auth := api.runner.planner.runner.download.service.auth
	claims, err := auth.service.VerifyToken(r.Header.Get("Authorization"))
	if err != nil {
		writeAPIError(w, 401, 401, "authorization token is invalid or expired")
		return
	}
	if !auth.service.IsAdministrator(claims.Username) {
		writeAPIError(w, 403, 403, "administrator permission is required")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if r.ParseForm() != nil {
		writeAPIError(w, 400, 400, "invalid subscription RSS request")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	result, failure := api.execute(ctx)
	if failure != nil {
		writeJSON(w, failure.status, map[string]any{"code": failure.status, "success": false, "message": failure.message, "data": result})
		return
	}
	code := 0
	if result.Failed > 0 {
		code = 1
	}
	writeJSON(w, 200, map[string]any{"code": code, "success": code == 0, "data": result})
}

func (api *subscriptionRSSAPI) execute(ctx context.Context) (subscriptionRSSResult, *recognitionFailure) {
	release, failure := api.acquireScan(ctx)
	if failure != nil {
		return subscriptionRSSResult{}, failure
	}
	defer release()
	return api.scan(ctx)
}

func (api *subscriptionRSSAPI) acquireScan(ctx context.Context) (func(), *recognitionFailure) {
	if !api.runner.planner.runner.pureGo {
		return nil, &recognitionFailure{501, "native subscription RSS requires disabled legacy backend"}
	}
	api.mu.Lock()
	if api.running {
		api.mu.Unlock()
		return nil, &recognitionFailure{409, "subscription RSS scan is already running"}
	}
	api.running = true
	api.mu.Unlock()
	release := func() { api.mu.Lock(); api.running = false; api.mu.Unlock() }
	unlock, err := holdRSSScan(ctx, api.runner.planner.runner.recognition.service.databasePath)
	if err != nil {
		release()
		if errors.Is(err, organization.ErrBusy) {
			return nil, &recognitionFailure{409, "subscription RSS scan is already running"}
		}
		return nil, &recognitionFailure{503, "subscription RSS scan lock is unavailable"}
	}
	return func() { unlock(); release() }, nil
}

func (api *subscriptionRSSAPI) scan(ctx context.Context) (subscriptionRSSResult, *recognitionFailure) {
	result := subscriptionRSSResult{}
	fail := func(status int, message string) (subscriptionRSSResult, *recognitionFailure) {
		return result, &recognitionFailure{status, message}
	}
	service := api.runner.planner.runner.recognition.service
	db, err := service.openNativeSubscriptionWriteDatabase()
	if err != nil {
		return fail(503, "subscription database is unavailable")
	}
	_, err = recoverOrdinaryRSS(ctx, db, service.databasePath)
	db.Close()
	if err != nil {
		return fail(503, "ordinary RSS acknowledgements are unavailable")
	}
	jobs, err := api.runner.selectScheduledSubscriptions(ctx, []string{"R"}, true)
	if err != nil {
		return fail(503, "subscription RSS queue is unavailable")
	}
	result.Subscriptions = len(jobs)
	if len(jobs) == 0 {
		return result, nil
	}
	sites, err := api.runner.planner.runner.download.sites.List(ctx)
	if err != nil {
		return fail(503, "subscription RSS sites are unavailable")
	}
	if len(sites) > 100 {
		return fail(422, "subscription RSS site limit exceeded")
	}
	batch := subscriptionRSSBatch{api: api, sites: sites, feeds: map[int64]*subscriptionFeedCache{}}
	groups, err := api.runner.groupSeasonJobs(ctx, jobs)
	if err != nil {
		return fail(503, "subscription RSS season groups could not be verified")
	}
	var executions sync.WaitGroup
	capacity := make(chan struct{}, 4)
	var resultMu sync.Mutex
	for _, group := range groups {
		select {
		case <-ctx.Done():
			executions.Wait()
			return fail(504, "subscription RSS scan was cancelled or timed out")
		case capacity <- struct{}{}:
		}
		if ctx.Err() != nil {
			<-capacity
			executions.Wait()
			return fail(504, "subscription RSS scan was cancelled or timed out")
		}
		executions.Add(1)
		go func(group []scheduledSubscription) {
			defer executions.Done()
			defer func() { <-capacity }()
			completed := map[string]bool{}
			for _, job := range group {
				if completed[strconv.FormatInt(job.id, 10)] {
					resultMu.Lock()
					result.Completed++
					resultMu.Unlock()
					continue
				}
				item, failure := api.runner.executeResources(ctx, job.kind, job.id, "R", batch.resources)
				for _, member := range item.Seasons {
					completed[member.SubscriptionID] = member.Completed
				}
				resultMu.Lock()
				result.Submitted += item.Submitted
				if item.Queued {
					result.Queued++
				}
				if item.Skipped {
					result.Skipped++
				}
				if item.Completed {
					result.Completed++
				}
				if failure != nil {
					result.Failed++
					result.Failures = append(result.Failures, subscriptionRSSFailure{job.kind, job.id, failure.status})
				}
				resultMu.Unlock()
			}
		}(group)
	}
	executions.Wait()
	if ctx.Err() != nil {
		return fail(504, "subscription RSS scan was cancelled or timed out")
	}
	return result, nil
}

type subscriptionFeedCache struct {
	once      sync.Once
	resources []externalindexer.Resource
	err       error
}
type subscriptionRSSBatch struct {
	api     *subscriptionRSSAPI
	sites   []siteconfig.Site
	mu      sync.Mutex
	feeds   map[int64]*subscriptionFeedCache
	details rssDetailCatalog
}

func subscriptionRSSScope(raw map[string]any) ([]string, error) {
	encoded := json.RawMessage(text(raw["RSS_SITES"]))
	var old map[string]any
	if json.Unmarshal([]byte(text(raw["DESC"])), &old) == nil && old != nil {
		if value, exists := old["rss_sites"]; exists {
			var err error
			encoded, err = json.Marshal(value)
			if err != nil {
				return nil, err
			}
		}
	}
	return rssSubscriptionSiteList(encoded)
}

func selectedSubscriptionRSSSites(sites []siteconfig.Site, scope []string) ([]siteconfig.Site, error) {
	return resolveSubscriptionRSSSites(sites, scope, false)
}

func resolveSubscriptionRSSSites(sites []siteconfig.Site, scope []string, skipUnavailable bool) ([]siteconfig.Site, error) {
	enabled := []siteconfig.Site{}
	for _, site := range sites {
		if strings.Contains(site.Include, "D") && strings.TrimSpace(site.RSSURL) != "" {
			enabled = append(enabled, site)
		}
	}
	if len(scope) == 0 {
		return enabled, nil
	}
	selected := []siteconfig.Site{}
	seen := map[int64]bool{}
	for _, value := range scope {
		matches := []siteconfig.Site{}
		for _, site := range enabled {
			if site.Name == value || strconv.FormatInt(site.ID, 10) == value {
				matches = append(matches, site)
			}
		}
		if len(matches) != 1 {
			if skipUnavailable {
				continue
			}
			return nil, errors.New("RSS site scope is unavailable or ambiguous")
		}
		if !seen[matches[0].ID] {
			selected = append(selected, matches[0])
			seen[matches[0].ID] = true
		}
	}
	return selected, nil
}

func subscriptionRSSSiteNote(site siteconfig.Site) (map[string]any, *int64, int, error) {
	note := map[string]any{}
	if len(site.Note) > 64<<10 || site.Note != "" && site.Note != "null" && json.Unmarshal([]byte(site.Note), &note) != nil {
		return nil, nil, 0, errors.New("invalid RSS site configuration")
	}
	if note == nil {
		note = map[string]any{}
	}
	for _, key := range []string{"parse", "proxy", "chrome"} {
		raw := strings.ToLower(strings.TrimSpace(text(note[key])))
		switch raw {
		case "", "n", "y", "true", "false", "1", "0":
		default:
			return nil, nil, 0, errors.New("invalid RSS site flag")
		}
		if raw == "y" || raw == "true" || raw == "1" {
			note[key] = "Y"
		} else {
			note[key] = "N"
		}
	}
	if _, err := siteconfig.ParseRequestPolicy(note); err != nil {
		return nil, nil, 0, err
	}
	var group *int64
	if raw := text(note["rule"]); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < -1 {
			return nil, nil, 0, errors.New("invalid RSS site filter")
		}
		group = &n
	}
	order := 0
	if site.Priority != "" {
		n, err := strconv.Atoi(site.Priority)
		if err != nil || n < -100000 || n > 100000 {
			return nil, nil, 0, errors.New("invalid RSS site priority")
		}
		order = 100 - n
	}
	return note, group, order, nil
}

func (batch *subscriptionRSSBatch) feed(ctx context.Context, site siteconfig.Site, note map[string]any) ([]externalindexer.Resource, error) {
	batch.mu.Lock()
	entry := batch.feeds[site.ID]
	if entry == nil {
		entry = &subscriptionFeedCache{}
		batch.feeds[site.ID] = entry
	}
	batch.mu.Unlock()
	entry.once.Do(func() {
		body, err := batch.api.runner.planner.runner.download.service.siteReader().fetchRSSDocument(ctx, site, site.RSSURL, note, false)
		if err != nil {
			entry.err = err
			return
		}
		if siteFeedExpired(body) {
			entry.err = errExpiredSiteFeed
			return
		}
		entry.resources, entry.err = parseSubscriptionRSS(body)
		feedURL, _ := url.Parse(site.RSSURL)
		for i := range entry.resources {
			entry.resources[i].Title = siteFeedTitle(feedURL.Hostname(), entry.resources[i].Title)
			entry.resources[i].Indexer = site.Name
			entry.resources[i].IndexerID = strconv.FormatInt(site.ID, 10)
		}
	})
	return entry.resources, entry.err
}

func (reader siteBrowser) fetchRSSDocument(ctx context.Context, site siteconfig.Site, raw string, note map[string]any, credentials bool) ([]byte, error) {
	if len(raw) > 4096 || !subscriptionSiteOriginAllowed(site, raw) {
		return nil, errors.New("RSS document is outside configured site")
	}
	transport := reader.transport
	if text(note["proxy"]) == "Y" || truthy(note["proxy"]) {
		configuration, err := reader.config.Snapshot()
		if err != nil {
			return nil, err
		}
		var errProxy error
		transport, errProxy = siteProxyTransport(transport, objectValue(objectValue(configuration["app"])["proxies"]), strings.SplitN(raw, ":", 2)[0])
		if errProxy != nil {
			return nil, errProxy
		}
	}
	client := &http.Client{Transport: transport, Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, err
	}
	ua := strings.TrimSpace(text(note["ua"]))
	if ua == "" && credentials {
		configuration, err := reader.config.Snapshot()
		if err != nil {
			return nil, err
		}
		ua = text(objectValue(configuration["app"])["user_agent"])
	}
	if ua == "" {
		ua = defaultSiteUserAgent
	}
	request.Header.Set("User-Agent", ua)
	if credentials {
		request.Header.Set("Cookie", site.Cookie)
	}
	if err := reader.waitForSite(ctx, site.ID); err != nil {
		return nil, err
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return nil, errors.New("RSS document request failed")
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, (4<<20)+1))
	if err != nil || len(body) > 4<<20 {
		return nil, errors.New("RSS document exceeded size limit")
	}
	if credentials {
		decoded, err := charset.NewReader(bytes.NewReader(body), response.Header.Get("Content-Type"))
		if err != nil {
			return nil, err
		}
		return readSiteFeedBody(decoded)
	}
	return body, nil
}

func (batch *subscriptionRSSBatch) resources(ctx context.Context, raw map[string]any, kind, mediaID string) ([]identifiedSubscriptionResource, *recognitionFailure) {
	fail := func(err error) ([]identifiedSubscriptionResource, *recognitionFailure) {
		status := 502
		if errors.Is(err, errSubscriptionRSSUnsupported) {
			status = 501
		}
		return nil, &recognitionFailure{status, "subscription RSS feed or detail could not be verified"}
	}
	scope, err := subscriptionRSSScope(raw)
	if err != nil {
		return nil, &recognitionFailure{422, "invalid subscription RSS sites"}
	}
	sites, err := selectedSubscriptionRSSSites(batch.sites, scope)
	if err != nil {
		return nil, &recognitionFailure{422, "subscription RSS sites are unavailable or ambiguous"}
	}
	service := batch.api.runner.planner.runner.recognition.service
	db, err := service.openNativeSubscriptionDatabase(ctx)
	if err != nil {
		return fail(err)
	}
	defer db.Close()
	fuzzy := mediaID == "" && truthy(normalizeNativeSubscriptionRow(raw)["fuzzy_match"])
	var fuzzyMatcher *fuzzySubscriptionMatcher
	if fuzzy {
		groups, err := service.filters.List(ctx)
		if err != nil {
			return fail(err)
		}
		code := "MOV"
		if kind == "tv" {
			code = "TV"
		}
		fuzzyMatcher, err = newFuzzyMatcher(raw, code, "", groups)
		if err != nil {
			return fail(err)
		}
	}
	identified := []identifiedSubscriptionResource{}
	count := 0
	for _, site := range sites {
		note, group, order, err := subscriptionRSSSiteNote(site)
		if err != nil {
			return fail(err)
		}
		resources, err := batch.feed(ctx, site, note)
		if err != nil {
			return fail(err)
		}
		count += len(resources)
		if count > 2000 {
			return nil, &recognitionFailure{422, "subscription RSS resource limit exceeded"}
		}
		for _, resource := range resources {
			if ctx.Err() != nil {
				return fail(ctx.Err())
			}
			processed, err := subscriptionRSSProcessed(ctx, db, resource.DownloadURL)
			if err != nil {
				return fail(err)
			}
			if processed {
				continue
			}
			var result *nativeRecognition
			var failure *recognitionFailure
			if fuzzy {
				result, failure = batch.api.runner.planner.runner.recognition.recognizeFuzzy(ctx, resource.Title, resource.Description)
			} else {
				result, failure = batch.api.runner.planner.runner.recognition.recognizeKind(ctx, resource.Title, resource.Description, kind)
			}
			if failure != nil {
				return nil, failure
			}
			if result != nil && result.detail.ID > 0 && result.cacheKey != "" {
				if err := result.rememberRSSIdentity(ctx, service.databasePath); err != nil {
					return fail(err)
				}
			}
			if result == nil || !fuzzy && strconv.FormatInt(result.detail.ID, 10) != mediaID {
				continue
			}
			if fuzzy {
				matched, err := fuzzyMatcher.identity(ctx, identifiedSubscriptionResource{meta: result.meta, revised: text(result.data["rev_string"]), subtitle: result.subtitle})
				if err != nil {
					return fail(err)
				}
				if !matched {
					continue
				}
			}
			if text(note["parse"]) == "Y" || truthy(note["parse"]) {
				resource, err = batch.details.read(ctx, batch.api.runner.planner.runner.download.service.siteReader(), service.catalogPath, site, note, resource, nativeRSSDetail)
				if err != nil {
					return fail(err)
				}
			}
			copySite := site
			normalizedNote, err := json.Marshal(note)
			if err != nil {
				return fail(err)
			}
			copySite.Note = string(normalizedNote)
			identified = append(identified, identifiedSubscriptionResource{resource: resource, meta: result.meta, revised: text(result.data["rev_string"]), subtitle: result.subtitle, site: &copySite, siteOrder: order, siteGroup: group})
		}
	}
	return identified, nil
}

// Save verified feed identities for manual corrections and renew active entries.
// A manual selector in an organization preview never registers a feed identity.
func (result *nativeRecognition) rememberRSSIdentity(ctx context.Context, path string) error {
	if result.cacheHit {
		_, err := recognitioncache.Run(ctx, path, "get", recognitioncache.Request{Key: result.cacheKey}, result.expireCache)
		return err
	}
	entry := recognitioncache.Entry{"id": result.detail.ID, "title": result.data["title"], "type": result.data["type"], "year": result.data["year"], "poster_path": result.detail.Attributes["poster_path"], "backdrop_path": result.detail.Attributes["backdrop_path"]}
	_, err := recognitioncache.Run(ctx, path, "put", recognitioncache.Request{Entries: map[string]recognitioncache.Entry{result.cacheKey: entry}}, result.expireCache)
	return err
}

func subscriptionRSSProcessed(ctx context.Context, r subscriptionRowReader, url string) (bool, error) {
	for _, entry := range []struct{ table, column, value string }{
		{"RSS_TORRENTS", "ENCLOSURE", url}, {"GO_RSS_DOWNLOAD_CLAIMS", "RESOURCE_KEY", subscriptionResourceKey(url)},
	} {
		yes, err := fuzzyTable(ctx, r, entry.table)
		if err != nil {
			return false, err
		}
		if !yes {
			continue
		}
		var found bool
		if err := r.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM "+entry.table+" WHERE "+entry.column+"=?)", entry.value).Scan(&found); err != nil {
			return false, err
		}
		if found {
			return true, nil
		}
	}
	return false, nil
}

func subscriptionTorrentRecorded(ctx context.Context, r subscriptionRowReader, url string) (bool, error) {
	exists, err := fuzzyTable(ctx, r, "RSS_TORRENTS")
	if err != nil || !exists {
		return false, err
	}
	var found bool
	err = r.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM RSS_TORRENTS WHERE ENCLOSURE=?)`, url).Scan(&found)
	return found, err
}
