package removalrule

import (
	"testing"
	"time"
)

func TestRemovalBoundariesAndAuxiliarySelection(t *testing.T) {
	r, err := Compile(map[string]any{"size": []int{1, 3}, "ratio": 2, "tags": []string{"keep-scope"}, "seeding_time": 1, "savepath_key": "MEDIA", "qb_state": []string{"pausedUP"}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(5000, 0)
	base := Torrent{ID: "base", Name: "Example", Size: 2 << 30, Added: 100, Ratio: 3, State: "stoppedUP", Directory: "/media", Tags: []string{"NASTOOL", "keep-scope"}}
	aux := base
	aux.ID = "aux"
	aux.Ratio = 2
	outside := base
	outside.ID = "outside"
	outside.Tags = []string{"NOTNASTOOL", "keep-scope"}
	lo := base
	lo.Size = 1 << 30
	hi := base
	hi.Size = 3 << 30
	recent := base
	recent.Name = "recent"
	recent.Done = 1400
	for _, same := range []bool{false, true} {
		got, err := r.Select([]Torrent{base, aux, outside, lo, hi, recent}, "qbittorrent", true, same, now)
		if err != nil || len(got) != map[bool]int{false: 1, true: 2}[same] || got[0].ID != "base" || (same && (got[1].ID != "aux" || !got[1].Auxiliary)) {
			t.Fatal(got, err)
		}
	}
}
