package pikpak

import (
	"bytes"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestClassicStatusMatchesOnlyRequestedIDs(t *testing.T) {
	pages := 0
	c, calls := mockClient(t, func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Path != "/drive/v1/tasks" || !strings.Contains(r.URL.Query().Get("filters"), "PHASE_TYPE_COMPLETE") {
			t.Fatal("wrong status lookup", r.URL)
		}
		pages++
		if pages == 1 {
			return reply(r, `{"tasks":[{"id":"ABC","phase":"PHASE_TYPE_RUNNING"},{"id":"A","phase":"PHASE_TYPE_ERROR"}],"next_page_token":"p/2"}`), nil
		}
		if r.URL.Query().Get("page_token") != "p/2" {
			t.Fatal("wrong cursor")
		}
		return reply(r, `{"tasks":[{"id":"Abc","phase":"PHASE_TYPE_COMPLETE"},{"id":"Z","phase":"PHASE_TYPE_PENDING"}]}`), nil
	})
	got, err := c.statusByID(t.Context(), []string{"Z", "Abc", "missing", "ABC", "A", "Abc"})
	want := []taskStatus{{"Z", false}, {"Abc", true}, {"ABC", false}, {"A", false}, {"Abc", true}}
	if err != nil || !reflect.DeepEqual(want, got) || pages != 2 || *calls != 4 {
		t.Fatal(got, err, pages)
	}
}

func TestClassicActivePreservesProviderFieldsAndDiscardsPartialLists(t *testing.T) {
	for _, fail := range []bool{false, true} {
		c, _ := mockClient(t, func(r *http.Request) (*http.Response, error) {
			if r.URL.Query().Get("filters") != `{"phase":{"in":"PHASE_TYPE_RUNNING,PHASE_TYPE_ERROR"}}` {
				t.Fatal("wrong classic scope")
			}
			if r.URL.Query().Get("page_token") == "" {
				return reply(r, `{"tasks":[{"id":"First","phase":"PHASE_TYPE_RUNNING","extra":{"bytes":9007199254740993}}],"next_page_token":"p"}`), nil
			}
			if fail {
				return reply(r, `{"error":"unavailable"}`), nil
			}
			return reply(r, `{"tasks":[{"id":"Done","phase":"PHASE_TYPE_COMPLETE"},{"id":"Queued","phase":"PHASE_TYPE_PENDING"},{"id":"Error","phase":"PHASE_TYPE_ERROR"}]}`), nil
		})
		rows, err := c.classicActive(t.Context())
		if fail {
			if rows != nil || err == nil {
				t.Fatal("partial result")
			}
			continue
		}
		if err != nil || len(rows) != 2 || !bytes.Contains(rows[0], []byte("9007199254740993")) || !bytes.Contains(rows[1], []byte(`"id":"Error"`)) {
			t.Fatal(rows, err)
		}
	}
}

func TestClassicCommandAndURLSubmission(t *testing.T) {
	const source = "https://tracker.invalid/file?key=fixture"
	writes := 0
	proved, calls := mockClient(t, func(r *http.Request) (*http.Response, error) {
		if r.Method != "POST" || r.URL.Path != "/drive/v1/files" {
			t.Fatal(r.URL)
		}
		var data struct {
			URL    struct{ URL string }
			Parent string `json:"parent_id"`
			Folder string `json:"folder_type"`
		}
		if json.NewDecoder(r.Body).Decode(&data) != nil || data.URL.URL != source || data.Parent != "" || data.Folder != "DOWNLOAD" {
			t.Fatal(data)
		}
		writes++
		return reply(r, `{"task":{"id":"Case_Sensitive"}}`), nil
	})
	call := func(op, fields string) (string, error) {
		var out bytes.Buffer
		err := ClassicCommand(t.Context(), op, strings.NewReader(`{"username":"user@example.com","password":"private-password"`+fields+`}`), &out, proved.http.Transport)
		return strings.TrimSpace(out.String()), err
	}
	for _, tc := range []struct{ op, fields, want string }{
		{"status", `,"ids":[]`, "[]"}, {"status", `,"ids":["../file"]`, ""},
		{"add", `,"link":"https://sample.invalid/","directory":"/bad"`, ""},
		{"add", `,"link":"` + source + `"`, `"Case_Sensitive"`}, {"check", "", "true"},
	} {
		got, err := call(tc.op, tc.fields)
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Fatal(tc, got, err)
		}
	}
	if writes != 1 || *calls != 5 {
		t.Fatal(writes, *calls)
	}
}
