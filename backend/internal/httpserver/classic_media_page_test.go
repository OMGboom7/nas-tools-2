package httpserver

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestClassicMediaPageCommands(t *testing.T) {
	f := newMediaDetailFixture(t)
	call := func(op, data string) map[string]any {
		t.Helper()
		raw := `{"cmd":"` + op + `","data":` + data + `}`
		w := nativeJSONRequest(f.handler, "POST", "/do", f.token, raw)
		var result map[string]any
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || strings.Contains(w.Body.String(), "private-") {
			t.Fatal(op, w.Code, w.Body.String())
		}
		return result
	}
	for op := range mediaPageCommands {
		if w := nativeJSONRequest(f.handler, "POST", "/do", "", `{"cmd":"`+op+`","data":{}}`); w.Code != 401 {
			t.Fatal(op, w.Code)
		}
		if r := call(op, `{}`); r["code"] != float64(1) {
			t.Fatal(op, r)
		}
	}
	movie := objectValue(call("media_detail", `{"type":"电影","tmdbid":100}`)["data"])
	if movie["runtime"] != "2小时0分" || movie["title"] != "Movie" || movie["tmdbid"] != float64(100) || movie["fav"] != "2" || !strings.HasPrefix(text(movie["item_url"]), "https://play.example/") || len(slice(movie["background"])) != 2 || objectValue(slice(movie["crews"])[0])["Director"] != "Director" || f.calls["tmdb.test/3/movie/100/credits"] != 0 || objectValue(slice(movie["actors"])[0])["role"] != "Role" {
		t.Fatal(movie)
	}
	if _, err := f.db.Exec("INSERT INTO RSS_TVS(ID,NAME,YEAR,TMDBID) VALUES(41,'Series','2025','200')"); err != nil {
		t.Fatal(err)
	}
	tv := objectValue(call("media_detail", `{"type":"TV","tmdbid":"200"}`)["data"])
	seasons := slice(tv["seasons"])
	if tv["rssid"] != float64(41) || tv["fav"] != "1" || tv["runtime"] != "45分钟" || len(seasons) != 2 || objectValue(seasons[0])["state"] != false || objectValue(seasons[1])["state"] != true {
		t.Fatal(tv)
	}
	options := slice(call("get_tvseason_list", `{"tmdbid":200,"title":"Series S02E01"}`)["seasons"])
	if len(options) != 1 || objectValue(options[0])["text"] != "第2季" {
		t.Fatal(options)
	}
	options = slice(call("get_tvseason_list", `{"tmdbid":"BG:300"}`)["seasons"])
	if len(options) != 2 || objectValue(options[0])["text"] != "第二季" {
		t.Fatal(options)
	}
	episodes := slice(call("get_season_episodes", `{"tmdbid":200,"title":"Series","year":2025}`)["episodes"])
	if len(episodes) != 101 || objectValue(episodes[0])["episode_number"] != float64(101) || objectValue(episodes[0])["state"] != false || objectValue(episodes[100])["state"] != true {
		t.Fatal(episodes)
	}
	special := slice(call("get_season_episodes", `{"tmdbid":200,"season":0,"title":"Series"}`)["episodes"])
	if len(special) != 1 || objectValue(special[0])["episode_number"] != float64(0) || objectValue(special[0])["state"] != true {
		t.Fatal(special)
	}
	for _, op := range []string{"media_similar", "media_recommendations"} {
		r := slice(call(op, `{"tmdbid":"100","type":"MOV","page":"2"}`)["data"])
		if len(r) != 1 || objectValue(r[0])["title"] != "Related Movie" || objectValue(r[0])["type"] != "MOV" || len(slice(objectValue(r[0])["vote"])) != 1 {
			t.Fatal(r)
		}
		r = slice(call(op, `{"tmdbid":200,"page":1}`)["data"])
		if len(r) != 1 || objectValue(r[0])["orgid"] != float64(201) || objectValue(r[0])["media_type"] != "电视剧" {
			t.Fatal(r)
		}
	}
	f.mode = "wrong-show"
	w := nativeJSONRequest(f.handler, "POST", "/do", f.token, `{"cmd":"get_season_episodes","data":{"tmdbid":200}}`)
	if w.Code != 502 {
		t.Fatal(w.Code, w.Body.String())
	}
	var out bytes.Buffer
	if err := SearchTitlesCommand(t.Context(), filepath.Join(filepath.Dir(f.path), "config.yaml"), "get_tvseason_list", strings.NewReader(`{"tmdbid":200,"title":"Series S02E01"}`), &out); err != nil || !strings.Contains(out.String(), "第2季") {
		t.Fatal(out.String(), err)
	}
}
