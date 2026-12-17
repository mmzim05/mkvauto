package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/logs"
	"github.com/mmzim/mkvauto/internal/makemkv"
	"github.com/mmzim/mkvauto/internal/notify"
)

// reportApp is an app with a failed encode in its queue, a TMDB key and a
// discord webhook in its settings, and a state folder of its own.
func reportApp(t *testing.T) (*App, *encode.QueueItem) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	a, _ := recordingApp()
	lib := filepath.Join(home, "lib")
	a.settings = config.NewStore(&config.Config{EncodedDir: lib,
		TMDB:           config.TMDBConfig{Enabled: true, APIKey: "TMDBSECRETKEY123"},
		DiscordWebhook: "https://discord.com/api/webhooks/42/WEBHOOKTOKEN",
		MakeMKV:        config.MakeMKVConfig{BinaryPath: "no-such-makemkvcon"},
		HandBrake:      config.HandBrakeConfig{BinaryPath: "no-such-handbrake"}})
	dir := filepath.Join(home, ".mkvauto")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	a.queue = encode.NewQueue(filepath.Join(dir, "queue.json"))
	a.hub = a.newHub(filepath.Join(dir, "workers.json"))
	a.tasks = a.newTasks("")
	a.notifier = notify.NewMulti()
	a.journal = logs.NewJournal(filepath.Join(dir, errorsFile), 1<<20)
	a.ripper = &fakeRipper{scan: &makemkv.ScanResult{}}

	movie := filepath.Join(lib, "Movies", "Heat (1995)")
	if err := os.MkdirAll(movie, 0o755); err != nil {
		t.Fatal(err)
	}
	raw := filepath.Join(movie, "Heat (1995) - Raw.mkv")
	os.WriteFile(raw, []byte("not a film"), 0o644)
	os.WriteFile(filepath.Join(movie, ".mkvauto.json"), []byte(`{"disc_name":"HEAT"}`), 0o644)
	item := &encode.QueueItem{ID: "job1", TitleName: "Heat", SourcePath: raw,
		DestPath: filepath.Join(movie, "Heat (1995) - Encoded.mkv"),
		Status:   encode.StatusFailed, Error: "HandBrakeCLI failed: exit status 3"}
	if err := a.queue.Add(item); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(encode.PartialPath(item.DestPath)+".log", []byte("x264 [error]: boom\n"), 0o644)
	a.recordLog(logs.Errorf("encode:job1", "Encoding failed: %v", errors.New("exit status 3")))
	return a, item
}

func TestTheReportHasWhatIsNeededToDebugAFailedEncode(t *testing.T) {
	a, item := reportApp(t)
	saved, err := a.CreateReport("item:"+item.ID, "the encode failed at once")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"the encode failed at once",          // the user's words
		"queue item job1",                    // the subject
		"HandBrakeCLI failed: exit status 3", // the queue item's error
		"Encoding failed: exit status 3",     // its log
		"x264 [error]: boom",                 // the encoder's own output
		"Heat (1995) - Raw.mkv",              // the movie folder
		`"disc_name":"HEAT"`,                 // the disc's notes
		"Warnings and errors",                // the journal survives restarts
		"no-such-handbrake: not found",       // tool versions
		"## Setup checks", "## Settings",     // the setup and settings
	} {
		if !strings.Contains(saved.Text, want) {
			t.Errorf("the report lacks %q", want)
		}
	}
	for _, leaked := range []string{"TMDBSECRETKEY123", "WEBHOOKTOKEN"} {
		if strings.Contains(saved.Text, leaked) {
			t.Errorf("the report leaks %q", leaked)
		}
	}
	onDisk, err := os.ReadFile(saved.Latest)
	if err != nil || string(onDisk) != saved.Text {
		t.Fatalf("latest.md differs from the report: %v", err)
	}
}

func TestAReportOfTheWholeAppNeedsNoSubject(t *testing.T) {
	a, _ := reportApp(t)
	saved, err := a.CreateReport("", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(saved.Text, "About: the app as a whole") ||
		!strings.Contains(saved.Text, "## Queue") {
		t.Errorf("report:\n%s", saved.Text[:400])
	}
}

func TestAReportOfAnUnknownItemSaysSoInsteadOfFailing(t *testing.T) {
	a, _ := reportApp(t)
	saved, err := a.CreateReport("item:nope", "")
	if err != nil || !strings.Contains(saved.Text, "item nope is not in the queue") {
		t.Fatalf("report %v: %v", err, saved.Text)
	}
}

func TestWarningsAndErrorsAreJournaledForAfterARestart(t *testing.T) {
	a, _ := reportApp(t)
	a.recordLog(logs.Infof("", "just news"))
	a.recordLog(logs.Warnf("/dev/sr0", "slow read"))
	last := a.journal.Last(10)
	if len(last) != 2 || last[1].Message != "slow read" {
		t.Fatalf("journal %+v; want the encode error and the warning, not the news", last)
	}
}
