package mediameta

import "testing"

func TestReleaseVideoFormats(t *testing.T) {
	for _, test := range []struct{ title, native, classic string }{
		{"Film.2022.H.264", "H264", "H264"},
		{"Film.2022.10bit.x265", "X265 10bit", "X265 10bit"},
		{"Film.2022.x265.AAC.10bit", "X265 10bit", "X265 10bit"},
		{"Film 1080p 10bit", "10bit", "10bit"},
		{"10bit Movie", "", ""},
		{"Film.2022.MPEG-2", "MPEG2", "MPEG2"},
		{"Film.2022.AV1", "AV1", "AV1"},
		{"Film.2022.HEVCteam", "", ""},
		{"Film 1080p x265 10bitrate", "X265", "X265"},
		{"[Group] Show - 03v2 [HEVC-10bit AAC]", "HEVC 10bit", ""},
		{"[Group] Show - 03 [HEVC-10bit avc]", "HEVC 10bit", "avc"},
		{"Show S01E03 [HEVC-10bit AAC]", "HEVC 10bit", "HEVC 10bit"},
		{"Show [03][X264 10bit]", "X264 10bit", "X264"},
		{"Show [03][10-bit HEVC]", "HEVC", "10-bit"},
		{"Show 【03】【Hi10P】", "", "Hi10P"},
		{"Show [03][h.264]", "H264", "h.264"},
	} {
		t.Run(test.title, func(t *testing.T) {
			m, err := Parse(test.title, "")
			if err != nil || m.VideoCodec != test.native || m.ClassicVideoCodec() != test.classic {
				t.Fatalf("native=%q classic=%q err=%v", m.VideoCodec, m.ClassicVideoCodec(), err)
			}
		})
	}
}
