package encode

import (
	"path/filepath"
	"testing"
	"time"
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

func TestAFilmsSettingsAreDetectedBeforeAnExtrasToo(t *testing.T) {
	q := extraQueue(t)
	for _, item := range q.GetAll() {
		item.Analyzing = true
	}
	if first := q.ClaimAnalysis("w1", "shire", time.Minute); first == nil || first.ID != "film" {
		t.Fatalf("first detection = %+v; want the film", first)
	}
	if second := q.ClaimAnalysis("w2", "rohan", time.Minute); second == nil || second.ID != "extra" {
		t.Fatalf("second detection = %+v; want the extra", second)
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
