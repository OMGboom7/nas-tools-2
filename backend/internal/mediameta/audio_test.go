package mediameta

import "testing"

func TestReleaseAudio(t *testing.T) {
	for _, test := range []struct{ title, codec string }{
		{"Film.2022.DTS-HD.MA5.1", "DTS-HD MA 5.1"},
		{"Film.2022.DD+7.1.4ch", "DD 7.1.4"},
		{"Film.2022.TrueHD.7.1.Atmos", "TrueHD 7.1 Atmos"},
		{"Film.2022.Atmos.TrueHD.7.1", "Atmos TrueHD 7.1"},
		{"Film.2022.E-AC-3.5.1", "E-AC-3 5.1"},
		{"Film 1080p【5.1】", "5.1"},
		{"Film [5.1]", ""},
		{"Film 2022 DTS [3.4 GB]", "DTS"},
		{"Film 2022 [3.4 GB]", ""},
		{"Film 2022 AAC 48000Hz", "AAC"},
		{"Film 2022 AACidental MyFLAC", ""},
		{"Film 2022 AC3￡Team", ""},
		{"Film 2022 [flac_ac3]", "flac"},
	} {
		t.Run(test.title, func(t *testing.T) {
			m, err := Parse(test.title, "")
			if err != nil || m.AudioCodec != test.codec {
				t.Fatalf("audio = %q, want %q, err=%v", m.AudioCodec, test.codec, err)
			}
		})
	}
}
