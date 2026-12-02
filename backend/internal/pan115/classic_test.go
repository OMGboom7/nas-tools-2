package pan115

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestClassicFilteredTasksRetainFieldsAndPaths(t *testing.T) {
	a, b, c := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	pages, lookups := 0, 0
	tr := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Cookie") != "fixture" {
			t.Fatal("cookie missing")
		}
		switch r.URL.Host {
		case "115.com":
			pages++
			if r.ParseForm() != nil {
				t.Fatal("bad form")
			}
			switch r.PostForm.Get("page") {
			case "1":
				return response(200, `{"state":true,"count":4,"page_count":2,"tasks":[{"info_hash":"`+a+`","file_id":321,"status":2,"custom":"保留"},{"info_hash":"`+c+`","file_id":"987","status":0}]}`), nil
			case "2":
				return response(200, `{"state":true,"count":4,"page_count":2,"tasks":[{"info_hash":"`+b+`","status":2,"file_id":"321"},{"info_hash":"`+a+`","status":2,"file_id":"321"}]}`), nil
			}
		case "aps.115.com":
			lookups++
			if r.URL.Query().Get("cid") != "321" {
				t.Fatal("unselected directory queried")
			}
			return response(200, `{"state":true,"path":[{"cid":"0","name":"root"},{"cid":"321","name":"电影"}]}`), nil
		}
		t.Fatal("unexpected request", r.URL)
		return nil, nil
	})
	var out bytes.Buffer
	body := `{"cookie":"fixture","ids":["` + a + `","` + b + `","` + c + `"],"statuses":[2]}`
	if err := ClassicCommand(t.Context(), "tasks", strings.NewReader(body), &out, tr); err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if json.Unmarshal(out.Bytes(), &rows) != nil || len(rows) != 2 || rows[0]["custom"] != "保留" || rows[0]["path"] != "/电影/" || rows[1]["path"] != "/电影/" || pages != 2 || lookups != 1 {
		t.Fatal(rows, pages, lookups)
	}
}

func TestClassicOperationsRejectInvalidArgumentsAndKeepCookieAt115(t *testing.T) {
	hash := strings.Repeat("c", 40)
	tr := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "tracker.invalid" {
			if r.Header.Get("Cookie") != "" {
				t.Fatal("tracker received cloud cookie")
			}
			reply := response(200, "")
			if r.URL.Path == "/magnet" {
				reply.StatusCode = 302
				reply.Header.Set("Location", "magnet:?xt=urn:btih:"+hash)
			}
			return reply, nil
		}
		if r.Header.Get("Cookie") != "fixture" {
			t.Fatal("cookie missing")
		}
		switch r.URL.Host + r.URL.Path {
		case "webapi.115.com/files/index_info":
			return response(200, `{"state":true,"data":{}}`), nil
		case "webapi.115.com/files/getid":
			if r.URL.Query().Get("path") != "/test" {
				t.Fatal(r.URL)
			}
			return response(200, `{"state":true,"id":"701"}`), nil
		case "115.com/web/lixian/":
			if r.ParseForm() != nil {
				t.Fatal("bad form")
			}
			if r.URL.Query().Get("ac") == "task_del" && r.PostForm.Get("hash[0]") == hash {
				return response(200, `{"state":true}`), nil
			}
			if r.URL.Query().Get("ac") == "add_task_urls" && r.PostForm.Get("wp_path_id") == "701" && (r.PostForm.Get("url[0]") == "https://tracker.invalid/file" || r.PostForm.Get("url[0]") == "magnet:?xt=urn:btih:"+hash) {
				return response(200, `{"state":true,"result":[{"info_hash":"`+hash+`"}]}`), nil
			}
		}
		t.Fatal("unexpected account request", r.URL)
		return nil, nil
	})
	for _, tc := range []struct{ op, fields, expected string }{
		{"check", "", "true"},
		{"delete", `,"hash":"` + hash + `"`, "true"},
		{"add", `,"directory":"/test","link":"https://tracker.invalid/file"`, `"` + hash + `"`},
		{"add", `,"directory":"/test","link":"https://tracker.invalid/magnet"`, `"` + hash + `"`},
		{"add", `,"link":"file:///fixture"`, ""},
		{"delete", `,"hash":"bad"`, ""},
	} {
		var out bytes.Buffer
		err := ClassicCommand(t.Context(), tc.op, strings.NewReader(`{"cookie":"fixture"`+tc.fields+`}`), &out, tr)
		if (err != nil) != (tc.expected == "") || strings.TrimSpace(out.String()) != tc.expected {
			t.Fatal(tc, err, out.String())
		}
	}
}
