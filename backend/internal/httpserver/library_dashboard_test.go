package httpserver

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xforee/nas-tools/backend/internal/systemconfig"
)

func TestLibraryDashboardModulesAndCommands(t *testing.T) {
	seenResume := 0
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "emby.test" || r.Header.Get("X-Emby-Token") != "fixture-secret" {
			t.Fatalf("unexpected request %s", r.URL.Path)
		}
		switch r.URL.Path {
		case "/emby/Items/Counts":
			return jsonResponse(r, `{"MovieCount":1250,"SeriesCount":8,"EpisodeCount":0,"SongCount":9}`), nil
		case "/emby/Users/Query":
			return jsonResponse(r, `{"TotalRecordCount":3}`), nil
		case "/Users", "/emby/Users":
			return jsonResponse(r, `[{"Id":"viewer","Name":"admin","Policy":{"IsAdministrator":true}}]`), nil
		case "/emby/Users/viewer/Views":
			return jsonResponse(r, `{"Items":[{"Id":"films","Name":"电影库","CollectionType":"movies"},{"Id":"shows","Name":"剧集库","CollectionType":"tvshows"}],"TotalRecordCount":2}`), nil
		case "/emby/System/Info":
			return jsonResponse(r, `{"Id":"machine"}`), nil
		case "/Users/viewer/Items/Resume":
			seenResume++
			return jsonResponse(r, `{"Items":[{"Id":"3","Type":"Movie","Name":"续看影片","UserData":{"PlayedPercentage":42}},{"Id":"4","Type":"Movie","Name":"另一部"}]}`), nil
		case "/Users/viewer/Items/Latest":
			return jsonResponse(r, `[]`), nil
		default:
			t.Fatal(r.URL.Path)
			return nil, nil
		}
	})
	h, tok, path := nativeServicesFixture(t, "media:\n  media_server: emby\nemby:\n  host: https://emby.test\n  api_key: fixture-secret\n", nil, transport)
	store, e := systemconfig.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	if e = store.Set(t.Context(), "SyncLibrary", `["films"]`); e != nil {
		t.Fatal(e)
	}
	check := func(method, path, body string) map[string]any {
		t.Helper()
		w := nativeJSONRequest(h, method, path, tok, body)
		var v map[string]any
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil || strings.Contains(w.Body.String(), "fixture-secret") {
			t.Fatal(w.Code, w.Body.String())
		}
		return v
	}
	for op := range dashboardCommands {
		w := nativeJSONRequest(h, "POST", "/do", "", `{"cmd":"`+op+`","data":{}}`)
		if w.Code != 401 {
			t.Fatal(op, w.Code)
		}
	}
	r := check("POST", "/do", `{"cmd":"get_library_spacesize"}`)
	if r["UsedSapce"] != float64(0) {
		t.Fatal(r)
	}
	r = check("POST", "/do", `{"cmd":"get_library_mediacount"}`)
	if r["Movie"] != "1,250" || r["Episodes"] != "" || r["User"] != float64(3) {
		t.Fatal(r)
	}
	r = check("POST", "/do", `{"cmd":"get_library_resume","data":{"num":"1","username":"someone else"}}`)
	list := slice(r["list"])
	if len(list) != 1 || objectValue(list[0])["percent"] != float64(42) || !strings.HasPrefix(text(objectValue(list[0])["image"]), "/api/v1/dashboard/image?") {
		t.Fatal(r)
	}
	r = objectValue(check("GET", "/api/v1/dashboard", "")["data"])
	libs := slice(r["libraries"])
	if len(libs) != 1 || objectValue(libs[0])["name"] != "电影库" || !strings.Contains(text(objectValue(libs[0])["link"]), "parentId=films") {
		t.Fatal(r)
	}
	old := seenResume
	r = check("POST", "/do", `{"cmd":"start_mediaDisplayModuleSync","data":{"selected":["{'id': 0, 'name': '我的媒体库', 'selected': False}"],"unselected":[{"id":1,"name":"正在观看"},{"id":2,"name":"最新入库"}]}}`)
	if r["code"] != float64(0) {
		t.Fatal(r)
	}
	r = objectValue(check("GET", "/api/v1/dashboard", "")["data"])
	if seenResume != old || len(slice(r["resume"])) != 0 || len(slice(r["modules"])) != 3 {
		t.Fatal(r)
	}
	saved, _ := store.Get(t.Context(), libraryDisplayKey)
	invalid := check("PUT", "/api/v1/dashboard/modules", `{"selected":[{"id":1,"name":"正在观看"}],"unselected":[{"id":1,"name":"正在观看"}]}`)
	if invalid["code"] != float64(1) {
		t.Fatal(invalid)
	}
	raw, _ := store.Get(t.Context(), libraryDisplayKey)
	if raw != saved {
		t.Fatal("invalid save changed display settings")
	}
	r = check("PUT", "/api/v1/dashboard/modules", `{"selected":[],"unselected":[]}`)
	if objectValue(slice(r["modules"])[1])["selected"] != true {
		t.Fatal(r)
	}
}

func TestClassicDashboardArtworkAcrossHelpers(t *testing.T) {
	var calls int
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("X-Emby-Token") != "fixture-secret" || r.URL.Query().Get("api_key") != "" {
			t.Error("missing protected header")
		}
		switch r.URL.Path {
		case "/Users":
			io.WriteString(w, `[{"Name":"viewer","Id":"v"}]`)
		case "/emby/System/Info":
			io.WriteString(w, `{"Id":"server"}`)
		case "/Users/v/Items/Resume":
			io.WriteString(w, `{"Items":[{"Id":"movie","Type":"Movie","Name":"旧版海报"}]}`)
		case "/Items/movie/Images/Primary":
			w.Header().Set("Content-Type", "image/png")
			w.Write([]byte("fixture-artwork"))
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer mock.Close()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("emby:\n  host: "+mock.URL+"\n  api_key: fixture-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := LibraryDashboardCommand(t.Context(), path, "get_library_resume", strings.NewReader(`{"username":"viewer","artwork_key":"`+strings.Repeat("34", 32)+`"}`), &b); err != nil {
		t.Fatal(err)
	}
	var data struct{ List []struct{ Image string } }
	if json.Unmarshal(b.Bytes(), &data) != nil || len(data.List) != 1 {
		t.Fatal(b.String())
	}
	u, err := url.Parse(data.List[0].Image)
	if err != nil || u.Path != "/library-artwork" {
		t.Fatal(data)
	}
	q := map[string]string{"artwork_key": strings.Repeat("34", 32)}
	for k, vs := range u.Query() {
		q[k] = vs[0]
	}
	run := func() error {
		b.Reset()
		raw, _ := json.Marshal(q)
		return LibraryDashboardCommand(t.Context(), path, "artwork", bytes.NewReader(raw), &b)
	}
	if err = run(); err != nil || b.String() != "\"image/png\"\nfixture-artwork" {
		t.Fatal(b.String(), err)
	}
	before := calls
	q["signature"] = "invalid"
	if run() == nil || calls != before {
		t.Fatal("invalid artwork reached media server")
	}
}

func TestDashboardUsesSelectedPlexAccountForListsAndArtwork(t *testing.T) {
	logins := 0
	tr := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Hostname() {
		case "plex.tv":
			switch r.URL.Path {
			case "/users/sign_in.json":
				logins++
				if r.ParseForm() != nil || r.Form.Get("user[password]") != "private-password" {
					t.Fatal("unexpected account")
				}
				return jsonResponse(r, `{"user":{"authentication_token":"private-account"}}`), nil
			case "/api/resources":
				return jsonResponse(r, `<MediaContainer><Device name="Home" provides="server" clientIdentifier="machine" accessToken="private-resource"><Connection protocol="https" uri="https://server.test"/></Device></MediaContainer>`), nil
			}
		case "server.test":
			if r.Header.Get("X-Plex-Token") != "private-resource" {
				t.Fatal("wrong server credential")
			}
			switch r.URL.Path {
			case "/":
				return jsonResponse(r, `{"MediaContainer":{"machineIdentifier":"machine"}}`), nil
			case "/hubs/continueWatching/items":
				return jsonResponse(r, `{"MediaContainer":{"Metadata":[{"key":"/library/metadata/1","type":"movie","title":"续看","art":"/art"}]}}`), nil
			case "/art":
				resp := jsonResponse(r, "image")
				resp.Header.Set("Content-Type", "image/png")
				return resp, nil
			}
		}
		t.Fatal(r.URL)
		return nil, nil
	})
	h, tok, _ := nativeServicesFixture(t, "media: {media_server: plex}\nplex: {username: owner, password: private-password, servername: Home}\n", nil, tr)
	for i := 0; i < 2; i++ {
		w := nativeJSONRequest(h, "POST", "/do", tok, `{"cmd":"get_library_resume","data":{"num":101}}`)
		var out struct {
			List []struct{ Image, Name string }
		}
		if json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out.List) != 1 || out.List[0].Name != "续看" || strings.Contains(w.Body.String(), "private-") {
			t.Fatal(w.Body.String())
		}
		img := nativeJSONRequest(h, "GET", out.List[0].Image, "", "")
		if img.Code != 200 || img.Body.String() != "image" {
			t.Fatal(img.Code, img.Body.String())
		}
	}
	if logins != 1 {
		t.Fatal("account login was repeated", logins)
	}
}
