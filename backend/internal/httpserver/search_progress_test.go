package httpserver

import "testing"

func TestSearchProgressOverlappingAndSeparateAccounts(t *testing.T) {
	var progress searchActivity
	first := progress.begin("1:viewer")
	second := progress.begin("1:viewer")
	first(false)
	if got := progress.detail("1:viewer"); got["state"] != "running" || got["enable"] != true {
		t.Fatal(got)
	}
	if got := progress.detail("2:viewer"); got["state"] != "idle" {
		t.Fatal(got)
	}
	second(true)
	if got := progress.detail("1:viewer"); got["state"] != "failed" || got["enable"] != false {
		t.Fatal(got)
	}
	finish := progress.begin("1:viewer")
	finish(true)
	if got := progress.detail("1:viewer"); got["state"] != "completed" || got["value"] != 100 {
		t.Fatal(got)
	}
}
