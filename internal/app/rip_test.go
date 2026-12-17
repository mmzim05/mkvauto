package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/mmzim/mkvauto/internal/config"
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
}

func (f *fakeRipper) ScanDisc(ctx context.Context, device string,
	status chan<- string, progress chan<- float64) (*makemkv.ScanResult, error) {
	return f.scan, nil
}

func (f *fakeRipper) RipTitle(ctx context.Context, device string, titleID int,
	outputDir string, progress chan<- float64, logCh chan<- string) error {
	if f.ripErr != nil {
		return f.ripErr
	}
	f.ripped = append(f.ripped, titleID)
	for _, title := range f.scan.Titles {
		if title.ID == titleID {
			return os.WriteFile(filepath.Join(outputDir, title.OutputFileName),
				[]byte("film"), 0o644)
		}
	}
	return errors.New("no such title")
}

func (f *fakeRipper) PauseRip(string) error    { return nil }
func (f *fakeRipper) ResumeRip(string) error   { return nil }
func (f *fakeRipper) RippingDevices() []string { return nil }

// ripApp is an app that rips with the fake, into a temp library, with no
// TMDB lookup. The drive is a path that does not exist, so ejecting it
// touches nothing.
func ripApp(t *testing.T, ripper ripper) (*App, func() []string) {
	t.Helper()
	dir := t.TempDir()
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
	a.cluster = newCluster(filepath.Join(dir, "workers.json"))
	a.notifier = notify.NewMulti()
	a.ripper = ripper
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
