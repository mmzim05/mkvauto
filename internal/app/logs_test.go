package app

import (
	"testing"

	"github.com/mmzim/mkvauto/internal/logs"
)

func TestRecordedEntriesReachThePageTheStoreAndTheCardsLog(t *testing.T) {
	a, events := recordingApp()
	a.recordLog(logs.Errorf("encode:abc", "Encoding failed: %v", "disk full"))
	if got := events(); len(got) != 1 || got[0] != "log" {
		t.Fatalf("events %v; want one log event", got)
	}
	entries := a.GetLogs("encode:abc")
	if len(entries) != 1 || entries[0].Level != logs.Error || entries[0].Time.IsZero() {
		t.Fatalf("entries %+v; want one error entry with a time", entries)
	}
	if lines := a.logs.lines("encode:abc"); lines[0] != "[encode:abc] Encoding failed: disk full" {
		t.Errorf("line %q", lines[0])
	}
}
