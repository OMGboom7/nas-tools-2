package httpserver

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/database"
)

func TestBrushRSSTimerClaimsDueOccurrencesAcrossReloads(t *testing.T) {
	dir := t.TempDir()
	if err := database.PrepareApplicationDatabases(dir); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(brushRSSTimerSchema)
	exec(`INSERT INTO SITE_BRUSH_TASK(ID,STATE,INTEVAL) VALUES (1,'Y','1'),(2,'Y','0'),(3,'S','0'),(4,'N','0'),(5,'Y','0 9 * * mon'),(6,'Y','invalid')`)
	loc := time.FixedZone("fixture", 8*3600)
	start := time.Date(2026, 11, 30, 8, 59, 0, 0, loc)
	one, two := brushRSSTimer{db: db, location: loc}, brushRSSTimer{db: db, location: loc}
	tick := func(timer *brushRSSTimer, at time.Time, want ...int64) {
		t.Helper()
		var got []int64
		err := timer.tick(t.Context(), at, func(o brushRSSOccurrence) error {
			got = append(got, o.TaskID)
			if d := time.UnixMilli(o.Deadline).Sub(at); d < 0 || d > time.Second {
				t.Fatalf("deadline %v", d)
			}
			return nil
		})
		if err != nil || len(got) != len(want) {
			t.Fatalf("%v: got %v want %v: %v", at, got, want, err)
		}
		for i, v := range want {
			if got[i] != v {
				t.Fatalf("got %v want %v", got, want)
			}
		}
	}
	tick(&one, start)
	tick(&two, start.Add(100*time.Millisecond))
	tick(&one, start.Add(time.Minute), 1, 2, 5)
	tick(&two, start.Add(time.Minute+100*time.Millisecond)) // same cron instant and staggered intervals
	exec("UPDATE SITE_BRUSH_TASK SET STATE='S' WHERE ID=2")
	tick(&one, start.Add(time.Minute+time.Second))
	exec("UPDATE SITE_BRUSH_TASK SET INTEVAL='0' WHERE ID=1")
	tick(&one, start.Add(time.Minute+2*time.Second))
	tick(&one, start.Add(time.Minute+3*time.Second), 1)
	exec("DELETE FROM SITE_BRUSH_TASK WHERE ID=1")
	tick(&one, start.Add(time.Minute+4*time.Second))
	var claims int
	if err := db.QueryRow("SELECT COUNT(*) FROM GO_BRUSH_RSS_TIMER").Scan(&claims); err != nil || claims != 1 {
		t.Fatal(claims, err)
	}
	// The Cron occurrence on the following Monday is outside the original one-second grace.
	tick(&one, start.AddDate(0, 0, 7).Add(time.Minute+3*time.Second))
}

func TestBrushScheduledScanSkipsChangedRuleBeforeReadingSite(t *testing.T) {
	dir := t.TempDir()
	if err := database.PrepareApplicationDatabases(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.yaml")
	db, err := sql.Open("sqlite", filepath.Join(dir, "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("INSERT INTO SITE_BRUSH_TASK(ID,STATE,INTEVAL) VALUES(1,'Y','15')"); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err = BrushScanCommand(context.Background(), path, "", strings.NewReader(`{"taskID":1,"generation":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","prepare":true,"schedule":"0"}`), &out)
	var result struct {
		Op    string
		Count int
	}
	if err != nil || json.Unmarshal(out.Bytes(), &result) != nil || result.Op != "done" || result.Count != 0 {
		t.Fatal(out.String(), err)
	}
}
