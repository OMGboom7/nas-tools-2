package mediameta

import "testing"

func TestEpisodeMetadata(t *testing.T) {
	for _, test := range []struct {
		title, subtitle string
		tv              bool
		count           int
	}{
		{"Movie.2025.1080p", "", false, 0},
		{"Show.S01E01-E10.1080p", "", true, 10},
		{"Show.S01.E02.1080p", "", true, 1},
		{"Show.EP001-003", "", true, 3},
		{"Show.S01.1080p", "", true, 0},
		{"节目 第二季 第十一-二十集", "", true, 10},
		{"节目", "全二十四集", true, 24},
		{"节目", "第两百零一集", true, 1},
		{"节目 二〇集全", "", true, 20},
		{"[Group] Anime - 03v2 [1080p]", "", true, 1},
		{"Show.S01E02", "共24集", true, 1},
		{"Show.S01E01E02E03.1080p", "", true, 3},
		{"Show.EP001EP003", "", true, 3},
		{"[Group] Anime [01-12v2] [1080p]", "", true, 12},
		{"[Group] Anime 【TV 03】 【1080p】", "", true, 1},
		{"[Group] Anime - 01-12v2 [1080p]", "", true, 12},
		{"Show Season 2 Episode 1-10", "", true, 10},
		{"Movie [2025] [1080p]", "", false, 0},
	} {
		result, err := Episodes(test.title, test.subtitle)
		if err != nil || result.TV != test.tv || result.Count != test.count {
			t.Errorf("%q %q => %+v %v", test.title, test.subtitle, result, err)
		}
	}
	for _, input := range []string{"Show.E10-E01", "节目 第十百集", "共0集", "Anime [12-01]", "Show.E03E01", "Show.E01E05E03", "Show.S03-S01", "Show Episode 10-2"} {
		if _, err := Episodes(input, ""); err == nil {
			t.Errorf("invalid metadata accepted: %q", input)
		}
	}
}

func TestEpisodePositionsAndTitlePrecedence(t *testing.T) {
	for _, title := range []string{"Show.S02E01E02E03", "Show Season 2 Episode 1-3", "Show 第2季 第1-3集"} {
		info, err := Episodes(title, "全24集")
		if err != nil || info.Season == nil || *info.Season != 2 || info.Episode == nil || *info.Episode != 1 || info.EndEpisode == nil || *info.EndEpisode != 3 || info.Count != 3 {
			t.Fatalf("%q => %+v err=%v", title, info, err)
		}
	}
	info, err := Episodes("Anime [0001-0012v2] [1080p]", "")
	if err != nil || info.Episode == nil || *info.Episode != 1 || info.EndEpisode == nil || *info.EndEpisode != 12 || info.Count != 12 {
		t.Fatalf("padded anime positions=%+v err=%v", info, err)
	}
}

func TestUnmarkedEpisodeNumbers(t *testing.T) {
	for _, tc := range []struct {
		input, subtitle, title string
		episode, count         int
	}{
		{"[Group] 动画 #13 (BD 1080p)", "", "动画", 13, 1},
		{"Series #03-#05", "", "Series", 3, 3},
		{"Series S02 13-14 2022 1080p", "", "Series", 13, 2},
		{"Series [TV 01-26 Fin]", "", "Series", 1, 26},
		{"西部世界 12.MKV", "", "西部世界", 12, 1},
		{"Series 012.mp4", "", "Series", 12, 1},
		{"西部世界 12.mkv", "Episode 14", "西部世界", 14, 1},
		{"Apollo 13.mkv", "", "Apollo 13", 0, 0},
		{"电影 2.mkv", "", "电影 2", 0, 0},
		{"电影 2024.mkv", "", "电影", 0, 0},
		{"电影 1080p 12.mkv", "", "电影", 0, 0},
		{"Series S02 1080p", "", "Series", 0, 0},
		{"Series S02 5.1 AAC", "", "Series", 0, 0},
		{"电影 12.txt", "", "电影 12 txt", 0, 0},
	} {
		t.Run(tc.input, func(t *testing.T) {
			m, err := Parse(tc.input, tc.subtitle)
			ep := m.Episodes
			if err != nil || m.Title != tc.title || ep.Count != tc.count || (tc.count == 0 && ep.Episode != nil) || (tc.count > 0 && (ep.Episode == nil || *ep.Episode != tc.episode)) {
				t.Fatalf("title=%q episodes=%+v err=%v", m.Title, ep, err)
			}
		})
	}
	for _, input := range []string{"Series S02 14-13 2022", "动画 #12-#10", "Series [TV 12-01 Fin]"} {
		if _, err := Parse(input, ""); err == nil {
			t.Errorf("accepted reversed episode range %q", input)
		}
	}
}
