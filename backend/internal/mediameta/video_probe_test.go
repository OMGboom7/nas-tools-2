package mediameta

import "testing"

func TestVideoLabelsPreserveRecognitionRules(t *testing.T) {
	raw := []byte(`{"streams":[{"codec_type":"audio","codec_name":"aac"},{"codec_type":"video","height":820,"codec_name":"hevc"},{"codec_type":"video","height":2160,"color_space":"Rec.2020","tags":{"handler":"dolby vision"}},{"codec_type":"audio","codec_name":"ac3"}]}`)
	if got := videoLabels(raw); got != "HDR.DV.HEVC.AAC" {
		t.Fatal(got)
	}
	for h, want := range map[int]string{144: "144p", 145: "288p", 360: "360p", 480: "480p", 576: "576p", 720: "720p", 721: "", 959: "", 960: "960p", 1080: "1080p", 1400: "1080p", 1440: "2K", 2160: "4K", 4320: "4K+"} {
		if got := heightLabel(h); got != want {
			t.Fatalf("%d: %s", h, got)
		}
	}
	for title, want := range map[string]string{"film.tar.mkv": "film.tar.720p.mkv", "film": "film.720p.", ".film": ".film.720p.", "...film": "...film.720p.", "dir/.film": "dir/.film.720p.", "片名.mkv": "片名.720p.mkv"} {
		if got := AppendVideoLabels(title, "720p"); got != want {
			t.Errorf("%q: %q", title, got)
		}
	}
}
