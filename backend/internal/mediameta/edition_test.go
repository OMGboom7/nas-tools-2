package mediameta

import "testing"

func TestReleaseEditionAndPart(t *testing.T) {
	for _, tc := range []struct{ name, subtitle, native, classic, part string }{
		{"Film 2025 UHD.Blu-Ray.REMUX.DoVi.UHD", "", "BluRay DoVi REMUX UHD", "BluRay DoVi REMUX UHD", ""},
		{"Film 2025 Blu-Ray", "含DIY字幕", "BluRay DIY", "BluRay DIY", ""},
		{"Film 2025 HDR10+.WEB.DL.SDR", "", "WEB-DL SDR HDR10+", "WEB-DL SDR HDR10", ""},
		{"Film 2025 HDR10.UHD.HDR10+", "", "HDR10+ UHD HDR10", "UHD HDR10", ""},
		{"Film 2025 UHDTV.DoVi", "", "UHDTV DoVi", "UHDTV DoVi", ""},
		{"Film 2025 WEB", "", "WEB-DL", "WEB", ""},
		{"Film 2025 UHDfake.DoVision.DVD2", "", "", "", "DVD2"},
		{"[Group] Show - 02 [WEB-DL HDR10]", "", "WEB-DL HDR10", "", ""},
		{"Film 2025 cd.02.CD02", "", "", "", "cd02"},
		{"Film 2025", "Part.AB", "", "", "PartAB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			meta, err := Parse(tc.name, tc.subtitle)
			native := ReleaseEdition{meta.Source, meta.Effect}
			if err != nil || native.String() != tc.native || meta.ClassicEdition().String() != tc.classic || meta.PartLabel() != tc.part {
				t.Fatalf("native=%q classic=%q part=%q err=%v", native.String(), meta.ClassicEdition().String(), meta.PartLabel(), err)
			}
		})
	}
}
