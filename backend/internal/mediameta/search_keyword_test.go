package mediameta

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestSearchKeyword(t *testing.T) {
	for _, tc := range []struct {
		input, content, title, year string
		tv                          bool
		season, episode             int // -1 means absent
	}{
		{"", "", "", "", false, -1, -1},
		{"电影电影人生", "电影人生", "电影人生", "", false, -1, -1},
		{"我的电影  动漫社", "我的电影社", "我的电影社", "", true, -1, -1},
		{"电视剧 星 海 第 十一 季 第 2百3 集 (2022)", "星 海 第 十一 季 第 2百3 集 (2022)", "星 海", "2022", true, 11, 230},
		{"星\u3000海\u00a0(２０２３)", "星\u3000海\u00a0(２０２３)", "星 海", "２０２３", false, -1, -1},
		{"(1984)", "(1984)", "1984", "1984", false, -1, -1},
		{"1984", "1984", "1984", "", false, -1, -1},
		{"DB:17", "DB:17", "DB:17", "", false, -1, -1},
		{"Title S02E03", "Title S02E03", "Title S02E03", "", false, -1, -1},
		{"动漫 第0季 第0集", "第0季 第0集", "", "", true, 0, 0},
		{"星 第0季 第十集", "星 第0季 第十集", "星", "", true, 1, 10},
		{"星 第1百23集", "星 第1百23集", "星", "", true, 1, 123},
		{"星 第一百十集", "星 第一百十集", "星", "", true, 1, 100},
		{"星 第10101集", "星 第10101集", "星", "", true, 1, 10101},
		{"剧 第1季 第2季 第三集 第四集", "剧 第1季 第2季 第三集 第四集", "剧", "", true, 1, 3},
		{"星 第零季 第一百零二集", "星 第零季 第一百零二集", "星 第零季", "", true, 1, 102},
		{"片 (2019) 2021 尾", "片 (2019) 2021 尾", "片2021 尾", "2019", false, -1, -1},
	} {
		got, err := ParseSearchKeyword(tc.input)
		number := func(n *int) int {
			if n == nil {
				return -1
			}
			return *n
		}
		if err != nil || got.Content != tc.content || got.Title != tc.title || got.Year != tc.year || got.TV != tc.tv || number(got.Season) != tc.season || number(got.Episode) != tc.episode {
			t.Errorf("%q: %+v, season %d, episode %d, err %v", tc.input, got, number(got.Season), number(got.Episode), err)
		}
	}
}

func TestSearchKeywordCommand(t *testing.T) {
	for _, input := range []string{"剧 第十十集", string([]byte{0xff}), strings.Repeat("X", 1<<20+1)} {
		var out bytes.Buffer
		if SearchKeywordCommand(strings.NewReader(input), &out) == nil || out.Len() != 0 {
			t.Fatal("invalid input produced output")
		}
	}
	var out bytes.Buffer
	if err := SearchKeywordCommand(strings.NewReader("电视剧 好剧 第3十2集"), &out); err != nil {
		t.Fatal(err)
	}
	var got SearchKeyword
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Episode == nil || *got.Episode != 32 || !got.TV {
		t.Fatalf("%s: %v", &out, err)
	}
}

func TestCatalogTitlePreservesMixedAndLargeOrdinals(t *testing.T) {
	for title, want := range map[string]int{"星海 第2百3集": 230, "星海 第一百零一集": 101, "星海 第10101集": 10101, "星海 S02E06": 6} {
		meta, err := ParseCatalogTitle(t.Context(), title, LabelOptions{})
		if err != nil || meta.Title != "星海" || meta.Episodes.Episode == nil || *meta.Episodes.Episode != want {
			t.Fatalf("%q: %+v, %v", title, meta, err)
		}
	}
}
