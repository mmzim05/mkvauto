package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/makemkv"
	"github.com/mmzim/mkvauto/internal/rescue"
	"github.com/mmzim/mkvauto/internal/tasks"
)

// recoveredApp is an app with a library and a queue, and a finished
// recovery whose joined film is in its work folder.
func recoveredApp(t *testing.T) (*App, *RecoveryRecord, *rescue.Result) {
	t.Helper()
	dir := t.TempDir()
	work := filepath.Join(dir, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	film := filepath.Join(work, "film.mkv")
	if err := os.WriteFile(film, []byte("film"), 0o644); err != nil {
		t.Fatal(err)
	}
	a, _ := recordingApp()
	a.settings = config.NewStore(&config.Config{EncodedDir: filepath.Join(dir, "enc")})
	a.queue = encode.NewQueue(filepath.Join(dir, "queue.json"))
	a.hub = a.newHub(filepath.Join(dir, "workers.json"))
	a.recoveries.path = filepath.Join(dir, "recovery.json")
	record := &RecoveryRecord{ID: "r1", Device: "/dev/sr0", DiscName: "THEGRINCH",
		DiscType: disk.DiscTypeBluRay, TitleName: "The Grinch", Title: 4,
		Folder: "The Grinch (2018) [tmdbid-360920]", MovieTitle: "The Grinch (2018)",
		TMDBID: 360920, Dir: work, Status: recoveryRunning}
	result := &rescue.Result{Joined: film, Gaps: rescue.GapReport{Length: 5149,
		Lost: 63.5, Gaps: []rescue.Gap{{FilmAt: 2797, Lost: 7.3, Chapter: 11}}}}
	return a, record, result
}

func TestRecoveredFilmLandsInTheLibraryWithItsReport(t *testing.T) {
	a, record, result := recoveredApp(t)
	movie, err := a.fileRecovered(record, result)
	if err != nil {
		t.Fatal(err)
	}
	if movie.Recovery == nil || movie.Recovery.Lost != 63.5 ||
		movie.Recovery.Length != 5149 || movie.ID != record.Folder {
		t.Fatalf("movie %+v; want 63.5 s of 5149 lost, in the TMDB folder", movie)
	}
	if gaps := movie.Recovery.Gaps; len(gaps) != 1 || gaps[0].At != 2797 ||
		gaps[0].Chapter != 11 {
		t.Fatalf("gaps %+v; want the one at 2797 s in chapter 11", gaps)
	}
	folder := a.lib().Dir(movie.ID)
	for _, name := range []string{rescue.ReportText, rescue.ReportJSON} {
		if _, err := os.Stat(filepath.Join(folder, name)); err != nil {
			t.Errorf("no %s in the movie folder: %v", name, err)
		}
	}
	if _, err := os.Stat(movie.Path); err != nil {
		t.Errorf("the raw rip is not in the library: %v", err)
	}
	if items := a.queue.GetAll(); len(items) != 1 || items[0].SourcePath != movie.Path {
		t.Errorf("queue %+v; want the recovered rip queued for encoding", items)
	}
}

func TestRecoveriesSurviveARestart(t *testing.T) {
	a, record, _ := recoveredApp(t)
	a.recoveries.put(record)
	if err := a.recoveries.save(); err != nil {
		t.Fatal(err)
	}
	var again recoveryStore
	again.path = a.recoveries.path
	if err := again.load(); err != nil {
		t.Fatal(err)
	}
	got := again.get("r1")
	if got == nil || got.DiscName != "THEGRINCH" || got.Status != recoveryRunning {
		t.Fatalf("record %+v; want the saved one", got)
	}
}

func TestRecoveryFilesCanBeDeletedOnlyOnceItIsOver(t *testing.T) {
	a, record, _ := recoveredApp(t)
	a.recoveries.put(record)
	if err := a.DeleteRecoveryFiles("r1"); err == nil {
		t.Fatal("deleted the files of a running recovery")
	}
	a.recoveries.setStatus("r1", recoveryFiled, "")
	if err := a.DeleteRecoveryFiles("r1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(record.Dir); !os.IsNotExist(err) {
		t.Fatalf("the work folder is still there: %v", err)
	}
	if a.recoveries.get("r1") != nil {
		t.Fatal("the record is still listed")
	}
}

func TestMovieLogStartsWithTheRecoveryReport(t *testing.T) {
	a, record, result := recoveredApp(t)
	movie, err := a.fileRecovered(record, result)
	if err != nil {
		t.Fatal(err)
	}
	lines, err := a.GetMovieLog(movie.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) == 0 || !strings.HasPrefix(lines[0], "Disc: ") {
		t.Fatalf("log %q; want the recovery report first", lines)
	}
}

func TestCleanRawKeepsARecoveredRip(t *testing.T) {
	a, record, result := recoveredApp(t)
	movie, err := a.fileRecovered(record, result)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.lib().EncodedPath(movie.ID), []byte("encode"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := a.cleanRaw(context.Background(), &tasks.Task{ID: movie.ID, Kind: taskClean}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(movie.Path); err != nil {
		t.Fatalf("the recovered raw rip was deleted: %v", err)
	}
}

// offeredFor offers a recovery of a film too big for any disk, so starting
// it fails on the free space check without launching a process.
func offeredFor(t *testing.T, auto bool) (*App, func() []string) {
	t.Helper()
	a, events := recordingApp()
	a.settings = config.NewStore(&config.Config{EncodedDir: t.TempDir(),
		Recovery: config.RecoveryConfig{Auto: auto}})
	a.activeDrives = map[string]bool{}
	a.offerRecovery(&RecoveryRecord{Device: "/dev/sr0", TitleSize: 1 << 60})
	return a, events
}

func TestAutomaticRecoveryTriesToStartAtOnce(t *testing.T) {
	a, _ := offeredFor(t, true)
	record := a.offers["/dev/sr0"]
	if record == nil || !strings.Contains(record.Error, "free") {
		t.Fatalf("offer %+v; want it kept, with the free space problem", record)
	}
	if lines := strings.Join(a.logs.lines("/dev/sr0"), "\n"); !strings.Contains(
		lines, "Automatic recovery did not start") {
		t.Errorf("log %q; want why it did not start", lines)
	}
}

func TestWithoutAutomaticRecoveryTheDiscWaitsForTheButton(t *testing.T) {
	a, _ := offeredFor(t, false)
	if record := a.offers["/dev/sr0"]; record == nil || record.Error != "" {
		t.Fatalf("offer %+v; want it waiting with no error", record)
	}
}

func TestOnlyABluRayPlaylistIsHandedToTheRecovery(t *testing.T) {
	for source, want := range map[string]string{
		"00800.mpls": "00800.mpls", "00800.MPLS": "00800.MPLS", "VTS_01_1.VOB": "", "": "",
	} {
		if got := playlistOf(makemkv.Title{SourceFileName: source}); got != want {
			t.Errorf("playlistOf(%q) = %q, want %q", source, got, want)
		}
	}
}
