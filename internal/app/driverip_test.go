package app

import (
	"context"
	"testing"

	"github.com/mmzim/mkvauto/internal/logs"
)

func TestLogStoreKeepsLinesPerSource(t *testing.T) {
	store := newLogStore()
	store.add(logs.Infof("/dev/sr0", "Scan: Opening Blu-ray disc"))
	store.add(logs.Infof("encode:abc", "Encoding: task 1 of 1, 5%%"))
	store.add(logs.Infof("", "Settings saved"))
	if got := store.lines("/dev/sr0"); len(got) != 1 {
		t.Errorf("drive log = %v, want its one line", got)
	}
	if got := store.lines("encode:abc"); len(got) != 1 {
		t.Errorf("encode log = %v, want its one line", got)
	}
	if got := store.lines(""); len(got) != 3 {
		t.Errorf("all logs = %v, want 3 lines", got)
	}
	store.reset("/dev/sr0")
	if got := store.lines("/dev/sr0"); len(got) != 0 {
		t.Errorf("drive log after reset = %v, want empty", got)
	}
}

func TestDriveRipUserEditBeatsLookup(t *testing.T) {
	lookupCtx, cancel := context.WithCancel(context.Background())
	rip := newDriveRip(cancel)
	rip.setByUser(movieMatch{title: "Heat (1995)", folder: "Heat (1995) [tmdbid-949]"})
	if lookupCtx.Err() == nil {
		t.Error("editing did not stop the lookup")
	}
	rip.lookupDone(movieMatch{title: "Heat (1986)"}) // late lookup result
	if got := rip.await(context.Background()); got.title != "Heat (1995)" {
		t.Fatalf("movie = %q, want the user's choice", got.title)
	}
}
