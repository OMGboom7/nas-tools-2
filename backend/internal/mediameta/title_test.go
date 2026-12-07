package mediameta

import "testing"

func TestReleaseTitleSelection(t *testing.T) {
	for _, tc := range []struct{ input, title, cn, en string }{
		{"[Group] 第一片名 / 第二片名 漫畫 - 02 [1080p]", "第二片名 漫画", "第二片名 漫画", ""},
		{"[Studio][國漫][標題 第二季][Alternate Name Season 2][02][HDTV]", "Alternate Name", "", "Alternate Name"},
		{"[Studio] 動畫 第三季 Some-Name [09][1080p]", "动画 Some-Name", "动画", "Some-Name"},
		{"[A Name][02][1080p][Group]", "A Name", "", "A Name"},
		{"[Studio] Show 2025 [Other Group][02][1080p]", "Show", "", "Show"},
		{"Series.AKA.Other.Name.2024.WEB-DL", "Series", "", "Series"},
		{"09-1-1.S01E02", "09-1-1", "", "09 1 1"},
		{"2024.2.29.Title.1995.1080p", "Title", "", "Title"},
		{"2024.2.31.Title.1995.1080p", "2024 2 31 Title", "", "2024 2 31 Title"},
		{"2001.A.Space.Odyssey.1968.1080p", "2001 A Space Odyssey", "", "2001 A Space Odyssey"},
	} {
		t.Run(tc.input, func(t *testing.T) {
			m, err := Parse(tc.input, "")
			cn, en := m.TitleNames()
			if err != nil || m.Title != tc.title || cn != tc.cn || en != tc.en {
				t.Fatalf("title=%q Chinese=%q English=%q err=%v", m.Title, cn, en, err)
			}
		})
	}
}
