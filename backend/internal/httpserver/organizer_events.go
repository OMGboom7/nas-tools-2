package httpserver

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strconv"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/bus"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/mediaserver"
	"github.com/0xforee/nas-tools/backend/internal/subtitles"
	"github.com/google/uuid"
)

type organizerMessage struct {
	Operation, Plugin, Generation              string
	Settings                                   map[string]any
	Run, Source, File, Target, Dest, Extension string
	Stem                                       *string
	Ordinal, Count                             int
	Reason, Kind, ID                           string
	Media, Data                                json.RawMessage
	Bluray, Extensions                         bool
}

type organizerEvent struct {
	ID string `json:"id"`
	bus.EventWebhookEnvelope
}

func (m organizerMessage) event(kind string, data any) organizerEvent {
	namespace := uuid.MustParse(m.Run)
	id := uuid.NewSHA1(namespace, []byte(strconv.Itoa(m.Ordinal)+":"+kind))
	// All values are strings, numbers or already decoded JSON.
	payload, _ := json.Marshal(data)
	return organizerEvent{hex.EncodeToString(id[:]), bus.EventWebhookEnvelope{Type: kind, Data: payload}}
}

func (m organizerMessage) events() ([]organizerEvent, error) {
	if m.Operation == "signal" {
		switch m.Kind {
		case "subtitle.download", "transfer.finished", "transfer.fail", "refresh.mediaserver":
			if refreshID(m.ID, 32) && len(m.Data) > 0 && m.Data[0] == '{' {
				return []organizerEvent{{m.ID, bus.EventWebhookEnvelope{Type: m.Kind, Data: m.Data}}}, nil
			}
		}
		return nil, bus.ErrState
	}
	if !refreshID(m.Run, 32) || m.Source == "" {
		return nil, bus.ErrState
	}
	switch m.Operation {
	case "item":
		if m.Ordinal < 1 || m.File == "" || len(m.Media) == 0 || m.Media[0] != '{' {
			return nil, bus.ErrState
		}
		// Field order is observable through the original Webhook GET encoding.
		sub := struct {
			Media  json.RawMessage `json:"media_info"`
			File   *string         `json:"file"`
			Ext    string          `json:"file_ext"`
			Bluray bool            `json:"bluray"`
		}{m.Media, m.Stem, m.Extension, m.Bluray}
		done := struct {
			Source string          `json:"in_path"`
			File   string          `json:"file"`
			Target string          `json:"target_path"`
			Dest   string          `json:"dest"`
			Media  json.RawMessage `json:"media_info"`
		}{m.Source, m.File, m.Target, m.Dest, m.Media}
		return []organizerEvent{m.event("subtitle.download", sub), m.event("transfer.finished", done)}, nil
	case "failure":
		if m.Count < 1 || m.Ordinal != 0 {
			return nil, bus.ErrState
		}
		data := struct {
			Path   string `json:"path"`
			Count  int    `json:"count"`
			Reason string `json:"reason"`
		}{m.Source, m.Count, m.Reason}
		return []organizerEvent{m.event("transfer.fail", data)}, nil
	}
	return nil, bus.ErrState
}

// The refresh service keeps its own timer while subtitle and webhook deliveries run.
type organizerRefresh struct {
	input   *io.PipeWriter
	replies *json.Decoder
	done    chan struct{}
}

func startOrganizerRefresh(ctx context.Context, worker classicRefreshWorker) *organizerRefresh {
	reader, input := io.Pipe()
	replies, writer := io.Pipe()
	r := &organizerRefresh{input, json.NewDecoder(replies), make(chan struct{})}
	go func() {
		defer close(r.done)
		err := worker.serve(ctx, reader, writer)
		reader.CloseWithError(err)
		writer.CloseWithError(err)
	}()
	return r
}
func (r *organizerRefresh) stop() {
	if r != nil {
		r.input.Close()
		<-r.done
	}
}
func (r *organizerRefresh) deliver(e classicRefreshEvent) (string, error) {
	if err := json.NewEncoder(r.input).Encode(e); err != nil {
		return "", err
	}
	var state string
	err := r.replies.Decode(&state)
	return state, err
}

type organizerWorker struct {
	path     string
	db       *sql.DB
	settings map[string]map[string]any
	refresh  *organizerRefresh
}

func (w *organizerWorker) configure(ctx context.Context, m organizerMessage) {
	if m.Plugin == "LibraryRefresh" {
		w.refresh.stop()
		w.refresh = nil
		if m.Settings != nil {
			api := &mediaRefreshAPI{organizer: &organizationAPI{service: subscriptionService{configStore: config.NewStore(w.path)}}, connection: mediaSyncAPI{transport: http.DefaultTransport}}
			w.refresh = startOrganizerRefresh(ctx, classicRefreshWorker{db: w.db, owner: m.Generation, api: api})
		}
	}
	w.settings[m.Plugin] = m.Settings
}

type organizerItem struct {
	Media  map[string]any `json:"media_info"`
	File   string         `json:"file"`
	Ext    string         `json:"file_ext"`
	Bluray bool           `json:"bluray"`
	Target string         `json:"target_path"`
	Dest   string         `json:"dest"`
}

func (i organizerItem) openSubtitle(path, id string) (*classicOpenSubtitle, error) {
	m := i.Media
	e := newClassicOpenSubtitle(path)
	e.Seasons, e.Episodes = []int{}, []int{}
	e.ID, e.File, e.Extension, e.Bluray = id, i.File, i.Ext, i.Bluray
	e.MediaType, e.IMDb, e.Year = text(m["type"]), text(m["imdb_id"]), text(m["year"])
	e.Name = defaultString(text(m["en_name"]), defaultString(text(m["cn_name"]), text(m["title"])))
	for k, dest := range map[string]*[]int{"season": &e.Seasons, "episode": &e.Episodes} {
		if m[k] != nil {
			b, err := json.Marshal(m[k])
			if err != nil {
				return nil, err
			}
			if err = json.Unmarshal(b, dest); err != nil {
				return nil, err
			}
		}
	}
	return e, nil
}
func (w *organizerWorker) deliver(ctx context.Context, plugin string, cfg map[string]any, e organizerEvent) (string, error) {
	if plugin == "Webhook" {
		q := bus.ClassicWebhook{ID: e.ID, EventWebhookEnvelope: e.EventWebhookEnvelope, URL: text(cfg["webhook_url"]), Method: text(cfg["method"])}
		return q.Deliver(ctx, w.db, nil)
	}
	var item organizerItem
	d := json.NewDecoder(bytes.NewReader(e.Data))
	d.UseNumber()
	if err := d.Decode(&item); err != nil {
		return "", err
	}
	m := item.Media
	switch plugin {
	case "OpenSubtitles":
		q, err := item.openSubtitle(w.path, e.ID)
		if err != nil {
			return "", err
		}
		return q.Deliver(ctx, w.db, nil)
	case "ChineseSubFinder":
		q := subtitles.ClassicEvent{ID: e.ID, Settings: cfg, MediaType: text(m["type"]), File: item.File, Extension: item.Ext, Bluray: item.Bluray}
		return q.Deliver(ctx, w.db, nil)
	case "LibraryRefresh":
		q := classicRefreshEvent{ID: e.ID, Type: e.Type, Settings: cfg}
		if len(m) > 0 {
			q.Item = &mediaserver.RefreshItem{Title: text(m["title"]), Year: text(m["year"]), Type: text(m["type"]), Category: text(m["category"]), TMDBID: text(m["tmdb_id"]), TargetRoot: item.Dest, TargetPath: item.Target}
		}
		return w.refresh.deliver(q)
	}
	return "", bus.ErrState
}
func (w *organizerWorker) dispatch(ctx context.Context, e organizerEvent) {
	var plugins []string
	switch e.Type {
	case "subtitle.download":
		plugins = []string{"ChineseSubFinder", "OpenSubtitles", "Webhook"}
	case "transfer.finished", "refresh.mediaserver":
		plugins = []string{"LibraryRefresh", "Webhook"}
	case "transfer.fail":
		plugins = []string{"Webhook"}
	}
	for _, p := range plugins {
		if cfg := w.settings[p]; cfg != nil {
			state, err := w.deliver(ctx, p, cfg, e)
			if err != nil || state == "unconfirmed" || state == "uncertain" || state == "blocked" || state == "invalid" {
				slog.Warn("organizer event delivery not confirmed", "event", e.ID, "plugin", p)
			}
		}
	}
}

type organizerJob struct {
	config  *organizerMessage
	events  []organizerEvent
	applied chan struct{}
}
type organizerReply struct {
	OK     bool             `json:"ok"`
	Events []organizerEvent `json:"events,omitempty"`
}

func (w *organizerWorker) serve(ctx context.Context, in io.Reader, out io.Writer) error {
	jobs := make(chan organizerJob, 8)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { w.refresh.stop() }()
		for j := range jobs {
			if j.config != nil {
				w.configure(ctx, *j.config)
				close(j.applied)
			}
			for _, e := range j.events {
				w.dispatch(ctx, e)
			}
		}
	}()
	defer func() { close(jobs); <-done }()
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 4096), 8<<20)
	enc := json.NewEncoder(out)
	for scanner.Scan() {
		var m organizerMessage
		var reply organizerReply
		d := json.NewDecoder(bytes.NewReader(scanner.Bytes()))
		d.DisallowUnknownFields()
		d.UseNumber()
		if d.Decode(&m) == nil && d.Decode(new(any)) == io.EOF && ctx.Err() == nil {
			if m.Operation == "configure" {
				switch m.Plugin {
				case "ChineseSubFinder", "OpenSubtitles", "LibraryRefresh", "Webhook":
					if refreshID(m.Generation, 32) {
						j := organizerJob{config: &m, applied: make(chan struct{})}
						jobs <- j
						<-j.applied
						reply.OK = true
					}
				}
			} else if events, err := m.events(); err == nil {
				jobs <- organizerJob{events: events}
				reply.OK = true
				if m.Extensions {
					reply.Events = events
				}
			}
		}
		if err := enc.Encode(reply); err != nil {
			return err
		}
	}
	return errors.Join(ctx.Err(), scanner.Err())
}

func OrganizerEventsCommand(ctx context.Context, path string, in io.Reader, out io.Writer) error {
	if flag := os.Getenv("NASTOOL_DISABLE_LEGACY"); flag != "" && flag != "false" {
		return bus.ErrState
	}
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	u := url.URL{Scheme: "file", Path: (config.Application{Path: path}).UserDatabasePath(), RawQuery: "mode=rw&_pragma=busy_timeout(5000)&_txlock=immediate"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	if err = db.PingContext(ctx); err != nil {
		return err
	}
	w := organizerWorker{path: path, db: db, settings: map[string]map[string]any{}}
	return w.serve(ctx, in, out)
}
