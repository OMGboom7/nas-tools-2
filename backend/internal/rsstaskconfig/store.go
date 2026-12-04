package rsstaskconfig

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/bus"
	"github.com/0xforee/nas-tools/backend/internal/downloaderconfig"
	"github.com/0xforee/nas-tools/backend/internal/rssreceipt"

	_ "modernc.org/sqlite"
)

var ErrNotFound = rssreceipt.ErrTaskMissing

type Task struct {
	ID, OverEdition, DownloadSetting                                int64
	Name, Address, Parser, Interval, Uses, Include, Exclude, Filter string
	UpdateTime, ProcessCount, State, SavePath, Recognization        string
	Sites, FilterArgs, MediaInfos, Note, FilterName                 string
}

type Store struct{ database *sql.DB }

func Open(path string) (*Store, error) {
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: "_txlock=immediate&_pragma=busy_timeout(5000)"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA busy_timeout = 5000"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("open rss task configuration: %w", err)
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS CONFIG_USER_RSS (
		ID INTEGER PRIMARY KEY, NAME TEXT, ADDRESS TEXT, PARSER TEXT, INTERVAL TEXT, USES TEXT,
		INCLUDE TEXT, EXCLUDE TEXT, FILTER TEXT, UPDATE_TIME TEXT, PROCESS_COUNT TEXT,
		STATE TEXT, SAVE_PATH TEXT, DOWNLOAD_SETTING INTEGER, RECOGNIZATION TEXT,
		OVER_EDITION INTEGER, SITES TEXT, FILTER_ARGS TEXT, MEDIAINFOS TEXT, NOTE TEXT
	)`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ensure rss task table: %w", err)
	}
	for _, statement := range []string{
		rssreceipt.Schema, rssreceipt.DetachDeletedTask,
		`CREATE TABLE IF NOT EXISTS USERRSS_TASK_HISTORY (ID INTEGER PRIMARY KEY, TASK_ID TEXT, TITLE TEXT, DOWNLOADER TEXT, DATE TEXT)`,
		`CREATE TABLE IF NOT EXISTS RSS_TORRENTS (ID INTEGER PRIMARY KEY, TORRENT_NAME TEXT, ENCLOSURE TEXT, TYPE TEXT, TITLE TEXT, YEAR TEXT, SEASON TEXT, EPISODE TEXT)`,
	} {
		if _, err := db.Exec(statement); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("ensure rss history table: %w", err)
		}
	}
	return &Store{database: db}, nil
}

func (store *Store) Close() error { return store.database.Close() }

const selectTasks = `SELECT ID, COALESCE(NAME,''), COALESCE(ADDRESS,''), COALESCE(PARSER,''),
	COALESCE(INTERVAL,''), COALESCE(USES,''), COALESCE(INCLUDE,''), COALESCE(EXCLUDE,''),
	COALESCE(FILTER,''), COALESCE(UPDATE_TIME,''), COALESCE(PROCESS_COUNT,''),
	COALESCE(STATE,''), COALESCE(SAVE_PATH,''), COALESCE(NULLIF(DOWNLOAD_SETTING,''),0),
	COALESCE(RECOGNIZATION,''), COALESCE(NULLIF(OVER_EDITION,''),0), COALESCE(SITES,''),
	COALESCE(FILTER_ARGS,''), COALESCE(MEDIAINFOS,''), COALESCE(NOTE,'') FROM CONFIG_USER_RSS`

func scanTask(rows interface{ Scan(...any) error }) (Task, error) {
	var task Task
	err := rows.Scan(&task.ID, &task.Name, &task.Address, &task.Parser, &task.Interval,
		&task.Uses, &task.Include, &task.Exclude, &task.Filter, &task.UpdateTime,
		&task.ProcessCount, &task.State, &task.SavePath, &task.DownloadSetting,
		&task.Recognization, &task.OverEdition, &task.Sites, &task.FilterArgs,
		&task.MediaInfos, &task.Note)
	return task, err
}

func (store *Store) List(ctx context.Context) ([]Task, error) {
	rows, err := store.database.QueryContext(ctx, selectTasks+` ORDER BY STATE DESC, ID`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]Task, 0)
	for rows.Next() {
		task, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, task)
	}
	return result, rows.Err()
}

func (store *Store) Get(ctx context.Context, id int64) (Task, error) {
	task, err := scanTask(store.database.QueryRowContext(ctx, selectTasks+` WHERE ID=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, ErrNotFound
	}
	return task, err
}

func (store *Store) Upsert(ctx context.Context, task Task) (int64, error) {
	tx, err := store.database.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if task.ID > 0 {
		var note string
		err := tx.QueryRowContext(ctx, "SELECT COALESCE(NOTE,'') FROM CONFIG_USER_RSS WHERE ID=?", task.ID).Scan(&note)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
		if err == nil {
			var original, updates map[string]any
			if json.Unmarshal([]byte(note), &original) != nil || original == nil {
				original = map[string]any{}
			}
			if err := json.Unmarshal([]byte(task.Note), &updates); err != nil && task.Note != "" {
				return 0, err
			}
			for k, v := range updates {
				original[k] = v
			}
			encoded, err := json.Marshal(original)
			if err != nil {
				return 0, err
			}
			task.Note = string(encoded)
			if _, err := tx.ExecContext(ctx, `UPDATE CONFIG_USER_RSS SET
				NAME=?,ADDRESS=?,PARSER=?,INTERVAL=?,USES=?,INCLUDE=?,EXCLUDE=?,FILTER=?,UPDATE_TIME=?,
				STATE=?,SAVE_PATH=?,DOWNLOAD_SETTING=?,RECOGNIZATION=?,OVER_EDITION=?,SITES=?,FILTER_ARGS=?,NOTE=? WHERE ID=?`,
				task.Name, task.Address, task.Parser, task.Interval, task.Uses, task.Include, task.Exclude,
				task.Filter, task.UpdateTime, task.State, task.SavePath, task.DownloadSetting,
				task.Recognization, task.OverEdition, task.Sites, task.FilterArgs, task.Note, task.ID); err != nil {
				return 0, err
			}
			return task.ID, tx.Commit()
		}
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO CONFIG_USER_RSS
		(NAME,ADDRESS,PARSER,INTERVAL,USES,INCLUDE,EXCLUDE,FILTER,UPDATE_TIME,PROCESS_COUNT,
		 STATE,SAVE_PATH,DOWNLOAD_SETTING,RECOGNIZATION,OVER_EDITION,SITES,FILTER_ARGS,NOTE)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		task.Name, task.Address, task.Parser, task.Interval, task.Uses, task.Include, task.Exclude,
		task.Filter, task.UpdateTime, "0", task.State, task.SavePath, task.DownloadSetting,
		task.Recognization, task.OverEdition, task.Sites, task.FilterArgs, task.Note)
	if err != nil {
		return 0, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func (store *Store) Delete(ctx context.Context, id int64) error {
	result, err := store.database.ExecContext(ctx, `DELETE FROM CONFIG_USER_RSS WHERE ID=?`, id)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return ErrNotFound
	}
	return nil
}

type HistoryEntry struct {
	Title      string `json:"title"`
	Downloader string `json:"downloader"`
	Date       string `json:"date"`
}

func (store *Store) History(ctx context.Context, taskID int64) ([]HistoryEntry, error) {
	rows, err := store.database.QueryContext(ctx, `SELECT COALESCE(TITLE,''), COALESCE(DOWNLOADER,''), COALESCE(DATE,'') FROM USERRSS_TASK_HISTORY WHERE TASK_ID=? ORDER BY DATE DESC, ID DESC`, strconv.FormatInt(taskID, 10))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]HistoryEntry, 0)
	for rows.Next() {
		var item HistoryEntry
		if err := rows.Scan(&item.Title, &item.Downloader, &item.Date); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

// IsProcessed uses the same shared enclosure key as the legacy RSS checker.
func (store *Store) IsProcessed(ctx context.Context, uses, title, year, enclosure string) (bool, error) {
	if uses != "D" && uses != "R" && uses != "S" {
		return false, nil
	}
	name := title
	if year != "" {
		name += " " + year
	}
	if uses != "D" {
		enclosure = name
	}
	var exists int
	var err error
	if enclosure != "" {
		err = store.database.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM RSS_TORRENTS WHERE ENCLOSURE=?)`, enclosure).Scan(&exists)
	} else {
		err = store.database.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM RSS_TORRENTS WHERE TORRENT_NAME=?)`, name).Scan(&exists)
	}
	return exists != 0, err
}

// RecordDownload persists a successful manual RSS submission in both legacy
// tables atomically. The external downloader operation must succeed first.
func (store *Store) RecordDownload(ctx context.Context, taskID int64, title, year, enclosure, downloaderName string) error {
	if taskID <= 0 || strings.TrimSpace(title) == "" || strings.TrimSpace(downloaderName) == "" {
		return errors.New("invalid RSS download record")
	}
	transaction, err := store.database.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	if err := recordDownloadTx(ctx, transaction, taskID, title, year, enclosure, downloaderName); err != nil {
		return err
	}
	return transaction.Commit()
}

func recordDownloadTx(ctx context.Context, transaction *sql.Tx, taskID int64, title, year, enclosure, downloaderName string) error {
	item := rssreceipt.Article{TaskID: taskID, Torrent: title, Enclosure: enclosure, Title: &title, Year: &year}
	if err := item.Record(ctx, transaction, downloaderName); err != nil {
		return err
	}
	return bus.EmitData(ctx, transaction, "download_start", bus.Hash([]any{taskID, enclosure, title}), "rss:"+strconv.FormatInt(taskID, 10), title+" 开始下载", "来自：自定义 RSS；下载器："+downloaderName+"；年份："+year, map[string]any{
		"media_info": map[string]any{"title": title, "year": year}, "torrent_file": enclosure, "native_download": map[string]any{"rss_task_id": taskID, "downloader_name": downloaderName},
	})
}

type Article struct {
	Title     string `json:"title"`
	Enclosure string `json:"enclosure"`
	Year      string `json:"year"`
}

func (store *Store) SetArticles(ctx context.Context, taskID int64, flag string, articles []Article) error {
	if flag != "set_finished" && flag != "set_unfinish" {
		return errors.New("invalid article action")
	}
	transaction, err := store.database.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	var uses string
	err = transaction.QueryRowContext(ctx, "SELECT COALESCE(USES,'') FROM CONFIG_USER_RSS WHERE ID=?", taskID).Scan(&uses)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if uses != "D" && uses != "R" && uses != "S" {
		return errors.New("unsupported rss task type")
	}
	for _, article := range articles {
		name := article.Title
		if article.Year != "" {
			name += " " + article.Year
		}
		enclosure := article.Enclosure
		if uses != "D" {
			enclosure = name
		}
		if flag == "set_finished" && uses == "D" && enclosure != "" {
			var pending bool
			if err := transaction.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM GO_RSS_DOWNLOAD_CLAIMS WHERE RESOURCE_KEY=? AND STATE='pending')`, rssreceipt.Key(enclosure)).Scan(&pending); err != nil {
				return err
			}
			if pending {
				return rssreceipt.ErrClaim
			}
		}
		if flag == "set_finished" {
			var exists int
			if enclosure != "" {
				err = transaction.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM RSS_TORRENTS WHERE ENCLOSURE=?)`, enclosure).Scan(&exists)
			} else {
				err = transaction.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM RSS_TORRENTS WHERE TORRENT_NAME=?)`, name).Scan(&exists)
			}
			if err != nil {
				return err
			}
			if exists == 0 {
				_, err = transaction.ExecContext(ctx, `INSERT INTO RSS_TORRENTS (TORRENT_NAME,ENCLOSURE) VALUES (?,?)`, name, enclosure)
				if err != nil {
					return err
				}
			}
			continue
		}
		if uses == "D" && strings.TrimSpace(enclosure) == "" {
			_, err = transaction.ExecContext(ctx, `DELETE FROM RSS_TORRENTS WHERE TORRENT_NAME=?`, name)
		} else if uses == "D" {
			// Download history uses the enclosure as its global identity, even
			// when the feed's display title/year has changed since submission.
			_, err = transaction.ExecContext(ctx, `DELETE FROM RSS_TORRENTS WHERE ENCLOSURE=?`, enclosure)
			if err == nil {
				err = downloaderconfig.ResetCompletedRSSScope(ctx, transaction, rssreceipt.Key(enclosure))
			}
			if err == nil {
				_, err = transaction.ExecContext(ctx, `DELETE FROM GO_RSS_DOWNLOAD_CLAIMS WHERE RESOURCE_KEY=? AND STATE='submitted'`, rssreceipt.Key(enclosure))
			}
		} else {
			_, err = transaction.ExecContext(ctx, `DELETE FROM RSS_TORRENTS WHERE TORRENT_NAME=? AND ENCLOSURE=?`, name, enclosure)
		}
		if err != nil {
			return err
		}
	}
	return transaction.Commit()
}

func (store *Store) SetEnabled(ctx context.Context, ids []int64, enabled bool) error {
	state := "N"
	if enabled {
		state = "Y"
	}
	tx, err := store.database.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if len(ids) == 0 {
		if _, err := tx.ExecContext(ctx, "UPDATE CONFIG_USER_RSS SET STATE=?", state); err != nil {
			return err
		}
	}
	for _, id := range ids {
		result, err := tx.ExecContext(ctx, "UPDATE CONFIG_USER_RSS SET STATE=? WHERE ID=?", state, id)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrNotFound
		}
	}
	return tx.Commit()
}

type Schedule struct {
	ID       int64  `json:"id"`
	Interval string `json:"interval"`
}

// The classic process only needs IDs and intervals to reconcile its timer jobs.
func (store *Store) ActiveSchedules(ctx context.Context) ([]Schedule, error) {
	rows, err := store.database.QueryContext(ctx, `SELECT ID,INTERVAL FROM CONFIG_USER_RSS WHERE STATE IN ('Y','1') AND TRIM(COALESCE(INTERVAL,''))<>'' ORDER BY ID`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	schedules := []Schedule{}
	for rows.Next() {
		var schedule Schedule
		if err := rows.Scan(&schedule.ID, &schedule.Interval); err != nil {
			return nil, err
		}
		schedules = append(schedules, schedule)
	}
	return schedules, rows.Err()
}
