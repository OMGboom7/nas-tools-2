package mediameta

import (
	"encoding/json"
	"testing"
)

func TestFileIdentityDirectoryPrecedence(t *testing.T) {
	for _, tc := range []struct {
		name                string
		file, parent, grand FileIdentity
		key                 string
	}{
		{"complete file", FileIdentity{EN: "Film", Year: "2026", Kind: "电影"}, FileIdentity{Kind: "电视剧", Season: 4}, FileIdentity{}, "[电影]Film-2026-None"},
		{"complete parent", FileIdentity{}, FileIdentity{CN: "家园", EN: "Home", Year: "2020", Kind: "电视剧", Season: 1}, FileIdentity{Year: "2000", Season: 4}, "[电视剧]家园-2020-1"},
		{"partial parent", FileIdentity{Kind: "电影", Season: "2"}, FileIdentity{CN: "家园2", Kind: "电视剧", Season: json.Number("3")}, FileIdentity{EN: "Home 2", Kind: "电影", Year: json.Number("2020"), Season: 4}, "[电视剧]Home 2-2020-4"},
		{"keep filename", FileIdentity{EN: "File", Kind: "电影"}, FileIdentity{EN: "Wrong", Kind: "电影"}, FileIdentity{Kind: "电视剧", Year: "2020", Season: 1}, "[电视剧]File-2020-1"},
		{"specials", FileIdentity{EN: "File", Kind: "电视剧", Season: json.Number("0")}, FileIdentity{}, FileIdentity{}, "[电视剧]File-None-0"},
		{"empty year", FileIdentity{EN: "File", Kind: "动漫"}, FileIdentity{Year: ""}, FileIdentity{}, "[动漫]File--None"},
		{"incomplete identity", FileIdentity{}, FileIdentity{Year: "2026"}, FileIdentity{}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.file.WithDirectories(&tc.parent, &tc.grand)
			if err != nil || got.CacheKey() != tc.key {
				t.Fatal(got, err, got.CacheKey())
			}
		})
	}
}
