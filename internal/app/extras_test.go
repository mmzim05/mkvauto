package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/makemkv"
)

// christmas is a disc of two short titles: the special and a featurette.
func christmas() *makemkv.ScanResult {
	return &makemkv.ScanResult{DiscName: "CHARLIE_BROWN_XMAS", DiscType: "Blu-ray",
		Titles: []makemkv.Title{
			{ID: 0, Name: "CHARLIE_BROWN_XMAS", Duration: 25 * time.Minute,
				Size: 5 << 30, OutputFileName: "title_t00.mkv"},
			{ID: 1, Name: "Making of", Duration: 23 * time.Minute,
				Size: 4 << 30, OutputFileName: "title_t01.mkv"},
			{ID: 2, Name: "CHARLIE_BROWN_XMAS", Duration: 20 * time.Minute,
				Size: 3 << 30, OutputFileName: "title_t02.mkv"},
		}}
}

func TestADiscsOtherTitlesAreQueuedAsExtrasBehindTheFilm(t *testing.T) {
	a, _ := ripApp(t, &fakeRipper{scan: christmas()})
	rip(t, a)
	movies, err := a.lib().Movies()
	if err != nil || len(movies) != 1 {
		t.Fatalf("library %+v, %v; want one movie", movies, err)
	}
	dir := a.lib().Dir(movies[0].ID)
	raw := filepath.Join(dir, ".raw-extras")
	for _, name := range []string{"Making of.mkv", "Extra 1.mkv"} {
		if _, err := os.Stat(filepath.Join(raw, name)); err != nil {
			t.Errorf("no raw extra %s: %v", name, err)
		}
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, "extras")); len(entries) != 0 {
		t.Errorf("extras/ holds %d files before any encode", len(entries))
	}

	items := a.queue.GetAll()
	if len(items) != 3 || items[0].Extra {
		t.Fatalf("queue %+v; want the film first and its two extras", items)
	}
	extra := items[1]
	if !extra.Extra || extra.Movie != movies[0].ID || extra.TitleName != "Making of" ||
		extra.SourcePath != filepath.Join(raw, "Making of.mkv") ||
		extra.DestPath != filepath.Join(dir, "extras", "Making of.mkv") ||
		!extra.Analyzing {
		t.Fatalf("extra item %+v", extra)
	}
	if first := a.queue.ClaimAnalysis("w", "w", time.Minute); first.Extra {
		t.Errorf("settings of an extra detected before the film's: %+v", first)
	}
}

// taskKinds lists the kinds of the movie tasks that wait for id.
func taskKinds(a *App, id string) []string {
	var kinds []string
	for _, task := range a.tasks.List() {
		if task.ID == id {
			kinds = append(kinds, task.Kind)
		}
	}
	return kinds
}

func TestTheFinishOfAMovieWaitsForItsExtrasAndTheLastExtraStartsIt(t *testing.T) {
	a, _ := ripApp(t, &fakeRipper{scan: christmas()})
	a.UpdateConfig(func(c *config.Config) { c.Target.DeleteRaw = true })
	rip(t, a)
	movies, _ := a.lib().Movies()
	id := movies[0].ID
	var film *encode.QueueItem
	var extras []*encode.QueueItem
	for _, item := range a.queue.GetAll() {
		if item.Extra {
			extras = append(extras, item)
		} else {
			film = item
		}
	}

	// The film is encoded first: its report runs, the finish waits.
	a.queue.Complete(film.ID)
	if err := os.WriteFile(a.lib().EncodedPath(id), []byte("encode"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.encodeFinished(film.ID)
	if got := taskKinds(a, id); len(got) != 1 || got[0] != taskReport {
		t.Fatalf("tasks after the film = %v; want the report only", got)
	}

	// An extra that is not the last one changes nothing.
	a.queue.Complete(extras[0].ID)
	a.encodeFinished(extras[0].ID)
	if got := taskKinds(a, id); len(got) != 1 {
		t.Fatalf("tasks after the first extra = %v", got)
	}

	// The last extra starts the finish.
	a.queue.Complete(extras[1].ID)
	a.encodeFinished(extras[1].ID)
	if got := taskKinds(a, id); len(got) != 2 || got[1] != taskFinish {
		t.Fatalf("tasks after the last extra = %v; want the finish too", got)
	}
}

func TestAMovieIsNotSentWhileAnExtraIsStillToBeEncoded(t *testing.T) {
	a, _ := ripApp(t, &fakeRipper{scan: christmas()})
	rip(t, a)
	movies, _ := a.lib().Movies()
	if !a.queue.ExtrasPending(movies[0].ID) {
		t.Fatal("no extra is pending after the rip")
	}
	// Deleting the movie takes its extras' queue items with it.
	if err := a.DeleteMovie(movies[0].ID); err != nil {
		t.Fatal(err)
	}
	if a.queue.ExtrasPending(movies[0].ID) || len(a.queue.GetAll()) != 0 {
		t.Fatalf("queue %+v; want nothing left of the deleted movie", a.queue.GetAll())
	}
}

func TestRenamingAMovieMovesItsExtrasQueueItems(t *testing.T) {
	a, _ := ripApp(t, &fakeRipper{scan: christmas()})
	rip(t, a)
	movies, _ := a.lib().Movies()
	old := movies[0]
	renamed, err := a.lib().Rename(old.ID, "A Charlie Brown Christmas (1965)", old.Info)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.queue.RelocateExtras(old.ID, renamed.ID, a.lib().Dir(old.ID),
		a.lib().Dir(renamed.ID), "A Charlie Brown Christmas (1965)", ""); err != nil {
		t.Fatal(err)
	}
	for _, item := range a.queue.GetAll() {
		if item.Extra {
			if !strings.Contains(item.SourcePath, "A Charlie Brown Christmas (1965)") ||
				item.Movie != renamed.ID {
				t.Errorf("extra item not moved: %+v", item)
			}
			if _, err := os.Stat(item.SourcePath); err != nil {
				t.Errorf("the item points at a file that is not there: %v", err)
			}
		}
	}
}

func TestLeftoversOfAnExtraAreRemovedAtStart(t *testing.T) {
	a, _ := ripApp(t, &fakeRipper{scan: christmas()})
	rip(t, a)
	movies, _ := a.lib().Movies()
	dir := a.lib().Dir(movies[0].ID)
	partial := filepath.Join(dir, "extras", ".Making of.encoding.mkv")
	if err := os.WriteFile(partial, []byte("half"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.removeLeftovers()
	if _, err := os.Stat(partial); err == nil {
		t.Error("the partial encode of an extra survived the start")
	}
	if _, err := os.Stat(filepath.Join(dir, ".raw-extras", "Making of.mkv")); err != nil {
		t.Errorf("the raw extra was touched: %v", err)
	}
}
