package encode

import (
	"path/filepath"
	"testing"
)

// extraQueue holds an extra that was queued before a film, and the film.
func extraQueue(t *testing.T) *Queue {
	t.Helper()
	q := NewQueue(filepath.Join(t.TempDir(), "queue.json"))
	q.Add(&QueueItem{ID: "extra", Extra: true, Movie: "Heat",
		SourcePath: "/lib/Heat/.raw-extras/Making of.mkv",
		DestPath:   "/lib/Heat/extras/Making of.mkv", Status: StatusQueued})
	q.Add(&QueueItem{ID: "film", SourcePath: "/lib/Heat/Heat - Raw.mkv",
		Status: StatusQueued})
	return q
}

func TestAFilmIsHandedOutBeforeAnExtraQueuedEarlier(t *testing.T) {
	q := extraQueue(t)
	if first := q.Claim("", "", 0); first == nil || first.ID != "film" {
		t.Fatalf("first claim = %+v; want the film", first)
	}
	if second := q.Claim("", "", 0); second == nil || second.ID != "extra" {
		t.Fatalf("second claim = %+v; want the extra once no film waits", second)
	}
}

func TestExtrasPendingEndsWhenTheyAreAllDone(t *testing.T) {
	q := extraQueue(t)
	if !q.ExtrasPending("Heat") || q.ExtrasPending("Other") {
		t.Fatal("ExtrasPending wrong for a waiting extra")
	}
	q.Claim("", "", 0) // the film
	q.Claim("", "", 0) // the extra
	if !q.ExtraEncoding("Heat") {
		t.Fatal("an encoding extra is not reported")
	}
	q.Complete("extra")
	if q.ExtrasPending("Heat") || q.ExtraEncoding("Heat") {
		t.Fatal("a finished extra still counts as pending")
	}
}

func TestRenamingAMovieMovesItsExtrasItems(t *testing.T) {
	q := extraQueue(t)
	if err := q.RelocateExtras("Heat", "Heat (1995)", "/lib/Heat", "/lib/Heat (1995)",
		"Heat (1995)", "Heat (1995)"); err != nil {
		t.Fatal(err)
	}
	item, _ := q.Get("extra")
	if item.SourcePath != "/lib/Heat (1995)/.raw-extras/Making of.mkv" ||
		item.DestPath != "/lib/Heat (1995)/extras/Making of.mkv" ||
		item.Movie != "Heat (1995)" || item.MovieTitle != "Heat (1995)" {
		t.Fatalf("extra item after the rename = %+v", item)
	}
	if film, _ := q.Get("film"); film.SourcePath != "/lib/Heat/Heat - Raw.mkv" {
		t.Fatalf("the film's item changed: %+v", film)
	}
}

func TestAnEncodingExtraHoldsBackTheRenameAndTheRemoval(t *testing.T) {
	q := extraQueue(t)
	q.Claim("", "", 0)
	q.Claim("", "", 0) // the extra encodes
	if err := q.RelocateExtras("Heat", "X", "/lib/Heat", "/lib/X", "", ""); err == nil {
		t.Error("renamed a movie whose extra is encoding")
	}
	if err := q.RemoveExtras("Heat"); err == nil {
		t.Error("removed the items of an extra that is encoding")
	}
	q.Complete("extra")
	if err := q.RemoveExtras("Heat"); err != nil {
		t.Fatal(err)
	}
	if _, ok := q.Get("extra"); ok {
		t.Error("the extra's item is still queued")
	}
	if _, ok := q.Get("film"); !ok {
		t.Error("the film's item went with the extras")
	}
}

func TestRetargetChangesOnlyWaitingItemsWithNoChoice(t *testing.T) {
	q := NewQueue(filepath.Join(t.TempDir(), "queue.json"))
	q.Add(&QueueItem{ID: "auto", Status: StatusQueued})
	q.Add(&QueueItem{ID: "preset", Status: StatusQueued, PresetFile: "x.json"})
	q.Add(&QueueItem{ID: "tuned", Status: StatusQueued, Tuned: true})
	q.Add(&QueueItem{ID: "done", Status: StatusComplete})
	n := q.Retarget(func(*QueueItem) (string, string, bool) { return "", "Tuned", true })
	if n != 1 {
		t.Fatalf("changed %d items, want 1", n)
	}
	if got, _ := q.Get("auto"); !got.Tuned || got.PresetLabel != "Tuned" {
		t.Errorf("auto item = %+v", got)
	}
	if got, _ := q.Get("preset"); got.Tuned || got.PresetFile != "x.json" {
		t.Errorf("preset item changed: %+v", got)
	}
	if got, _ := q.Get("done"); got.Tuned {
		t.Errorf("finished item changed: %+v", got)
	}
}
