package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/detach"
	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/logs"
	"github.com/mmzim/mkvauto/internal/makemkv"
	"github.com/mmzim/mkvauto/internal/notify"
)

// fakeRipper stands in for MakeMKV: it scans to the given result and rips
// by writing a small file, or fails with ripErr.
type fakeRipper struct {
	scan   *makemkv.ScanResult
	ripErr error
	ripped []int
	// leave ends a rip with ErrDetached after it recorded its job, as a
	// restart does; exitDir is where the left job's exit file goes.
	leave   bool
	exitDir string
	// hold blocks a rip until it is closed; started is closed once the rip
	// runs.
	hold    chan struct{}
	started chan struct{}
	// adopted is the job a rip was asked to follow.
	adopted *detach.Job
	// scanHold blocks a scan until it is closed.
	scanHold chan struct{}
	// afterRips makes leave and hold apply only once that many titles have
	// been ripped (0: from the first).
	afterRips int
	startOnce sync.Once
}

func (f *fakeRipper) ScanDisc(ctx context.Context, device string,
	status chan<- string, progress chan<- float64) (*makemkv.ScanResult, error) {
	if f.scanHold != nil {
		<-f.scanHold
	}
	return f.scan, nil
}

func (f *fakeRipper) RipTitle(ctx context.Context, req makemkv.RipRequest,
	progress chan<- float64, logCh chan<- string) error {
	if req.Job != nil {
		f.adopted = req.Job
	} else if err := f.startJob(req); err != nil {
		return err
	}
	if len(f.ripped) >= f.afterRips {
		f.startOnce.Do(func() {
			if f.started != nil {
				close(f.started)
			}
		})
		if f.hold != nil {
			<-f.hold
		}
		if f.leave {
			return makemkv.ErrDetached
		}
	}
	if f.ripErr != nil {
		return f.ripErr
	}
	f.ripped = append(f.ripped, req.Title)
	for _, title := range f.scan.Titles {
		if title.ID == req.Title {
			return os.WriteFile(filepath.Join(req.OutputDir, title.OutputFileName),
				[]byte("film"), 0o644)
		}
	}
	return errors.New("no such title")
}

// startJob tells the app of a makemkvcon job; one that is left running
// has ended, with its exit code, so the next session can follow it.
func (f *fakeRipper) startJob(req makemkv.RipRequest) error {
	job := &detach.Job{PID: 999999, Log: req.Log, Exit: filepath.Join(f.exitDir, "rip.exit")}
	if f.leave && len(f.ripped) >= f.afterRips {
		if err := os.WriteFile(job.Exit, []byte("0\n"), 0o644); err != nil {
			return err
		}
	}
	return req.Started(job)
}

func (f *fakeRipper) PauseRip(string) error    { return nil }
func (f *fakeRipper) ResumeRip(string) error   { return nil }
func (f *fakeRipper) RippingDevices() []string { return nil }
func (f *fakeRipper) Detach()                  {}
func (f *fakeRipper) Shutdown()                {}

// ripApp is an app that rips with the fake, into a temp library, with no
// TMDB lookup. The drive is a path that does not exist, so ejecting it
// touches nothing.
func ripApp(t *testing.T, ripper ripper) (*App, func() []string) {
	t.Helper()
	return ripAppIn(t, t.TempDir(), ripper)
}

// ripAppIn is ripApp with its files in dir: a second app in the same
// folder is the next session.
func ripAppIn(t *testing.T, dir string, ripper ripper) (*App, func() []string) {
	t.Helper()
	t.Setenv("MKVAUTO_LOCK_DIR", filepath.Join(dir, "locks"))
	a, events := recordingApp()
	a.settings = config.NewStore(&config.Config{
		EncodedDir: filepath.Join(dir, "lib"),
		Thresholds: config.Thresholds{MovieMinMinutes: 60, EpisodeMinMinutes: 18,
			MainFeatureSizeToleranceGB: 0.1},
	})
	if err := os.MkdirAll(a.cfg().EncodedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	a.queue = encode.NewQueue(filepath.Join(dir, "queue.json"))
	a.hub = a.newHub(filepath.Join(dir, "workers.json"))
	a.notifier = notify.NewMulti()
	a.ripper = ripper
	a.activeDrives = map[string]bool{}
	return a, events
}

func rip(t *testing.T, a *App) []logs.Entry {
	t.Helper()
	logCh := make(chan logs.Entry, 200)
	done := make(chan struct{})
	go func() {
		a.processDisc(context.Background(),
			disk.DetectedDisc{Device: "/dev/none-sr9", DiscType: disk.DiscTypeBluRay}, logCh)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the rip did not finish")
	}
	close(logCh)
	var entries []logs.Entry
	for entry := range logCh {
		entries = append(entries, entry)
	}
	return entries
}

func TestADiscIsRippedIntoTheLibraryAndQueuedForEncoding(t *testing.T) {
	fake := &fakeRipper{scan: &makemkv.ScanResult{DiscName: "HEAT", DiscType: "Blu-ray",
		Titles: []makemkv.Title{{ID: 0, Name: "Heat", Duration: 170 * time.Minute,
			Size: 30 << 30, OutputFileName: "title_t00.mkv"}}}}
	a, _ := ripApp(t, fake)
	rip(t, a)
	if len(fake.ripped) != 1 || fake.ripped[0] != 0 {
		t.Fatalf("ripped titles %v; want the main feature", fake.ripped)
	}
	movies, err := a.lib().Movies()
	if err != nil || len(movies) != 1 || movies[0].Path == "" {
		t.Fatalf("library %+v, %v; want one movie with its raw rip", movies, err)
	}
	if data, _ := os.ReadFile(movies[0].Path); string(data) != "film" {
		t.Errorf("raw rip holds %q", data)
	}
	items := a.queue.GetAll()
	if len(items) != 1 || items[0].SourcePath != movies[0].Path {
		t.Fatalf("queue %+v; want the raw rip queued for encoding", items)
	}
}

func TestARipThatFailsQueuesNothingAndSaysSo(t *testing.T) {
	fake := &fakeRipper{ripErr: errors.New("makemkvcon mkv failed"),
		scan: &makemkv.ScanResult{DiscName: "HEAT", DiscType: "Blu-ray",
			Titles: []makemkv.Title{{ID: 0, Name: "Heat", Duration: 170 * time.Minute,
				Size: 30 << 30, OutputFileName: "title_t00.mkv"}}}}
	a, events := ripApp(t, fake)
	rip(t, a)
	if items := a.queue.GetAll(); len(items) != 0 {
		t.Fatalf("queue %+v; want nothing after a failed rip", items)
	}
	if !slices.Contains(events(), "error") {
		t.Errorf("events %v; want the failure shown on the drive card", events())
	}
}

func TestAReadErrorLeavesTheDiscForRecovery(t *testing.T) {
	fake := &fakeRipper{ripErr: &makemkv.ReadError{Count: 12, File: "00800.m2ts"},
		scan: &makemkv.ScanResult{DiscName: "GRINCH", DiscType: "Blu-ray",
			Titles: []makemkv.Title{{ID: 0, Name: "The Grinch", Duration: 85 * time.Minute,
				Size: 24 << 30, OutputFileName: "title_t00.mkv"}}}}
	a, _ := ripApp(t, fake)
	rip(t, a)
	offer := a.offers["/dev/none-sr9"]
	if offer == nil || offer.ReadErrors != 12 || offer.DiscName != "GRINCH" {
		t.Fatalf("offer %+v; want a recovery offered for the damaged disc", offer)
	}
}

func TestAReadErrorOnADVDOffersNoRecovery(t *testing.T) {
	fake := &fakeRipper{ripErr: &makemkv.ReadError{Count: 12, File: "VTS_01_1.VOB"},
		scan: &makemkv.ScanResult{DiscName: "SHREK", DiscType: "DVD",
			Titles: []makemkv.Title{{ID: 0, Name: "Shrek", Duration: 90 * time.Minute,
				Size: 6 << 30, OutputFileName: "title_t00.mkv"}}}}
	a, _ := ripApp(t, fake)
	entries := rip(t, a)
	if offer := a.offers["/dev/none-sr9"]; offer != nil {
		t.Fatalf("offer %+v; want none: recovery handles Blu-ray only", offer)
	}
	var said bool
	for _, entry := range entries {
		said = said || strings.Contains(entry.Message, "damaged DVDs")
	}
	if !said {
		t.Error("the drive's log does not say why no recovery is offered")
	}
}
