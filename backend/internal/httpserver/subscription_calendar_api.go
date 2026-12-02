package httpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/0xforee/nas-tools/backend/internal/bus"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"github.com/0xforee/nas-tools/backend/internal/siteconfig"
	"github.com/0xforee/nas-tools/backend/internal/systemconfig"
)

func (s subscriptionService) calendarResponse(w http.ResponseWriter, r *http.Request, cmd string, in calendarRecord, form bool) {
	result, err := s.calendarAction(r.Context(), cmd, in)
	if err != nil {
		writeAPIError(w, 502, 502, "无法读取订阅日历或详情")
		return
	}
	if form {
		code := result["code"]
		msg := text(result["retmsg"])
		delete(result, "code")
		delete(result, "retmsg")
		writeJSON(w, 200, calendarRecord{"code": code, "success": code == 0, "message": msg, "data": result})
		return
	}
	if cmd == calendarEvents && s.images != nil && in["posters"] == true {
		for _, event := range result["result"].([]calendarRecord) {
			event["image"] = s.images.rewrite(text(event["poster"]))
		}
	}
	writeJSON(w, 200, result)
}
func (s subscriptionService) calendarForm(cmd string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
		if err := r.ParseForm(); err != nil {
			writeAPIError(w, 400, 400, "订阅请求格式无效")
			return
		}
		var keys []string
		switch cmd {
		case subDetail:
			keys = []string{"rssid", "type"}
		case movieDates:
			keys = []string{"id"}
		case tvDates:
			keys = []string{"id", "season", "name"}
		}
		in := calendarRecord{}
		for _, key := range keys {
			if !r.PostForm.Has(key) {
				if key == "name" {
					continue
				}
				writeAPIError(w, 400, 400, "缺少订阅参数 "+key)
				return
			}
			raw := r.PostForm.Get(key)
			if key == "season" || key == "rssid" {
				number, err := strconv.ParseInt(raw, 10, 64)
				if err != nil {
					writeAPIError(w, 400, 400, "无效订阅参数 "+key)
					return
				}
				in[key] = number
			} else {
				in[key] = raw
			}
		}
		s.calendarResponse(w, r, cmd, in, true)
	}
}
func calendarLine(b *strings.Builder, line string) {
	width := 0
	for _, r := range line {
		n := utf8.RuneLen(r)
		if width+n > 75 {
			b.WriteString("\r\n ")
			width = 1
		}
		b.WriteRune(r)
		width += n
	}
	b.WriteString("\r\n")
}
func calendarText(s string) string {
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(s)
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' {
			return -1
		}
		return r
	}, s)
	return strings.NewReplacer("\\", "\\\\", "\n", "\\n", ",", "\\,", ";", "\\;").Replace(s)
}
func (s subscriptionService) writeCalendar(ctx context.Context, out io.Writer, remind bool) error {
	result, err := s.calendarAction(ctx, calendarEvents, nil)
	if err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//NAS Tools//Subscription Calendar//ZH\r\n")
	stamp := time.Now().UTC().Format("20060102T150405Z")
	for _, item := range result["result"].([]calendarRecord) {
		date, err := time.Parse("2006-01-02", text(item["start"]))
		if err != nil {
			continue
		}
		title := text(item["type"]) + "：" + text(item["title"])
		b.WriteString("BEGIN:VEVENT\r\n")
		calendarLine(&b, "UID:"+bus.Hash([]any{item["id"], item["rssid"], title})+"@nas-tools")
		calendarLine(&b, "DTSTAMP:"+stamp)
		calendarLine(&b, "SUMMARY:"+calendarText(title))
		fmt.Fprintf(&b, "DTSTART:%sT080000\r\nDTEND:%sT090000\r\n", date.Format("20060102"), date.Format("20060102"))
		if remind {
			b.WriteString("BEGIN:VALARM\r\nACTION:DISPLAY\r\nTRIGGER:PT30M\r\n")
			calendarLine(&b, "DESCRIPTION:"+calendarText(title))
			b.WriteString("END:VALARM\r\n")
		}
		b.WriteString("END:VEVENT\r\n")
	}
	b.WriteString("END:VCALENDAR\r\n")
	_, err = io.WriteString(out, b.String())
	return err
}
func (s subscriptionService) serveCalendarFile(w http.ResponseWriter, r *http.Request) {
	settings, err := s.configStore.Snapshot()
	if err != nil {
		writeAPIError(w, 503, 503, "无法读取日历配置")
		return
	}
	sec := objectValue(settings["security"])
	if v := sec["check_apikey"]; v != nil && v != false && !(siteService{configStore: s.configStore}).requireSiteAPIKey(w, r) {
		return
	}
	var content strings.Builder
	if err := s.writeCalendar(r.Context(), &content, r.URL.Query().Get("remind") != ""); err != nil {
		writeAPIError(w, 502, 502, "无法生成订阅日历")
		return
	}
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=nastool.ics")
	w.Header().Set("Cache-Control", "private, no-store")
	io.WriteString(w, content.String())
}

func SubscriptionCalendarCommand(ctx context.Context, path, catalog, cmd string, in io.Reader, out io.Writer) error {
	fields, err := decodeBrushFields(in)
	if err != nil {
		return err
	}
	s := subscriptionService{configStore: config.NewStore(path), databasePath: (config.Application{Path: path}).UserDatabasePath(), catalogPath: catalog, client: &http.Client{}}
	if cmd == subDetail {
		s.sites, err = siteconfig.Open(s.databasePath)
		if err != nil {
			return err
		}
		defer s.sites.Close()
		s.systemConfig, err = systemconfig.Open(s.databasePath)
		if err != nil {
			return err
		}
		defer s.systemConfig.Close()
	}
	if cmd == "ical" {
		return s.writeCalendar(ctx, out, truthy(fields["remind"]))
	}
	result, err := s.calendarAction(ctx, cmd, fields)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}
