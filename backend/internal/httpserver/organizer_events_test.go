package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestOrganizerPublicationProtocol(t *testing.T) {
	const run = "00000000000000000000000000000001"
	item := `{"operation":"item","run":"` + run + `","ordinal":12,"source":"/in","file":"/in/movie.mkv","target":"/out/movie.mkv","dest":"/out","stem":"/out/movie","extension":".mkv","media":{"year":2026,"tmdb_id":9007199254740993},"extensions":true}`
	failure := `{"operation":"failure","run":"` + run + `","count":1,"source":"/in","reason":"example","extensions":true}`
	signal := `{"operation":"signal","kind":"refresh.mediaserver","id":"` + run + `","data":{},"extensions":true}`
	input := strings.Join([]string{item, failure, signal, strings.Replace(item, `"extensions":true`, `"extensions":false`, 1), strings.Replace(signal, "refresh.mediaserver", "unrelated", 1), strings.Replace(item, run, "x", 1), strings.Replace(failure, `"count":1`, `"count":0`, 1), `{"operation":"configure","plugin":"Other","generation":"` + run + `"}`}, "\n")
	var out bytes.Buffer
	w := organizerWorker{settings: map[string]map[string]any{}}
	if err := w.serve(context.Background(), strings.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(&out)
	next := func(ok bool, n int) []organizerEvent {
		t.Helper()
		var r organizerReply
		if err := decoder.Decode(&r); err != nil || r.OK != ok || len(r.Events) != n {
			t.Fatalf("reply %#v, %v", r, err)
		}
		return r.Events
	}
	pair := next(true, 2)
	if pair[0].Type != "subtitle.download" || pair[0].ID != "f49d84ed2f915a57893df7ca74483905" || pair[1].Type != "transfer.finished" || pair[1].ID != "1aa74f0ef1df5c0c924ad56a8fbd23f5" {
		t.Fatal(pair)
	}
	if string(pair[0].Data) != `{"media_info":{"year":2026,"tmdb_id":9007199254740993},"file":"/out/movie","file_ext":".mkv","bluray":false}` || string(pair[1].Data) != `{"in_path":"/in","file":"/in/movie.mkv","target_path":"/out/movie.mkv","dest":"/out","media_info":{"year":2026,"tmdb_id":9007199254740993}}` {
		t.Fatal(pair)
	}
	if fail := next(true, 1)[0]; fail.ID != "623a9ee531fc5139b38af65cc346a8bc" || fail.Type != "transfer.fail" {
		t.Fatal(fail)
	}
	if event := next(true, 1)[0]; event.Type != "refresh.mediaserver" || event.ID != run {
		t.Fatal(event)
	}
	next(true, 0)
	for range 4 {
		next(false, 0)
	}
}
