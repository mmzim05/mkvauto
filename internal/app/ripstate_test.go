package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/logs"
	"github.com/mmzim/mkvauto/internal/makemkv"
)

// heat is a disc with one title, the main feature.
func heat() *makemkv.ScanResult {
	return &makemkv.ScanResult{DiscName: "HEAT", DiscType: "Blu-ray",
		Titles: []makemkv.Title{{ID: 0, Name: "Heat", Duration: 170 * time.Minute,
			Size: 30 << 30, OutputFileName: "title_t00.mkv"}}}
}

// startRip runs the disc in the background; the returned function waits
// for processDisc to return.
func startRip(a *App) (wait func()) {
	logCh := make(chan logs.Entry, 200)
	done := make(chan struct{})
	go func() {
		a.processDisc(context.Background(),
			disk.DetectedDisc{Device: "/dev/none-sr9", DiscType: disk.DiscTypeBluRay}, logCh)
		close(done)
	}()
	return func() {
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			panic("the rip did not finish")
		}
	}
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestARestartLeavesTheRipAndTheNextSessionFinishesIt(t *testing.T) {
	dir := t.TempDir()
	first := &fakeRipper{scan: heat(), leave: true, exitDir: dir}
	a, _ := ripAppIn(t, dir, first)
	startRip(a)()

	records, err := a.jobs().List(ripKind)
	if err != nil || len(records) != 1 || records[0].Ref != "none-sr9" {
		t.Fatalf("rip records %v, %v; want the rip left for the next session", records, err)
	}
	if movies, _ := a.lib().Movies(); len(movies) != 0 {
		t.Fatalf("library %+v; want nothing filed yet", movies)
	}

	// The next session follows the recorded job and files the title.
	second := &fakeRipper{scan: heat(), exitDir: dir}
	b, _ := ripAppIn(t, dir, second)
	b.adoptRips(context.Background(), make(chan logs.Entry, 200))
	waitFor(t, "the adopted rip to be filed", func() bool {
		movies, _ := b.lib().Movies()
		return len(movies) == 1 && len(b.queue.GetAll()) == 1
	})
	if second.adopted == nil || second.adopted.Ref != "none-sr9" {
		t.Fatalf("adopted job %+v; want the recorded one", second.adopted)
	}
	waitFor(t, "the drive to be free", func() bool { return !b.drivesBusy() })
	if left, _ := b.jobs().List(ripKind); len(left) != 0 {
		t.Fatalf("rip records %v; want none once the rip is filed", left)
	}
}

func TestARipThatDiedWithTheSessionIsDroppedNotFollowed(t *testing.T) {
	dir := t.TempDir()
	a, _ := ripAppIn(t, dir, &fakeRipper{scan: heat(), leave: true, exitDir: dir})
	startRip(a)()
	if err := os.Remove(filepath.Join(dir, "rip.exit")); err != nil {
		t.Fatal(err)
	}
	b, _ := ripAppIn(t, dir, &fakeRipper{scan: heat(), exitDir: dir})
	b.adoptRips(context.Background(), make(chan logs.Entry, 200))
	if left, _ := b.jobs().List(ripKind); len(left) != 0 {
		t.Fatalf("rip records %v; want the dead one forgotten", left)
	}
	if b.drivesBusy() {
		t.Fatal("a rip that cannot be followed holds the drive")
	}
}

func TestARestartWaitsForAScanButNotForARunningRip(t *testing.T) {
	dir := t.TempDir()
	fake := &fakeRipper{scan: heat(), exitDir: dir, scanHold: make(chan struct{}),
		hold: make(chan struct{}), started: make(chan struct{})}
	a, _ := ripAppIn(t, dir, fake)
	wait := startRip(a)
	waitFor(t, "the drive to be taken", func() bool {
		a.activeDrivesMu.Lock()
		defer a.activeDrivesMu.Unlock()
		a.activeDrives["/dev/none-sr9"] = true
		return true
	})
	if !a.drivesBusy() {
		t.Fatal("a restart would cut a scan short")
	}
	close(fake.scanHold)
	<-fake.started
	if a.drivesBusy() {
		t.Fatal("a restart waits for makemkvcon, which keeps ripping without us")
	}
	close(fake.hold)
	wait()
}

func TestTheRipIsRecordedWithTheMovieItIsNamedAfterAtRestart(t *testing.T) {
	dir := t.TempDir()
	fake := &fakeRipper{scan: heat(), exitDir: dir, hold: make(chan struct{}),
		started: make(chan struct{})}
	a, _ := ripAppIn(t, dir, fake)
	wait := startRip(a)
	<-fake.started

	a.ripsMu.Lock()
	rip := a.rips["/dev/none-sr9"]
	a.ripsMu.Unlock()
	rip.movie.setByUser(movieMatch{title: "Heat (1995)", folder: "Heat (1995) [tmdbid-949]",
		tmdbID: 949})
	a.saveRips()

	record, err := a.jobs().Load(ripKind, "none-sr9")
	if err != nil {
		t.Fatal(err)
	}
	var state ripState
	if err := json.Unmarshal(record.Data, &state); err != nil {
		t.Fatal(err)
	}
	if state.Folder != "Heat (1995) [tmdbid-949]" || state.TMDBID != 949 {
		t.Fatalf("record %+v; want the movie the user chose", state)
	}
	close(fake.hold)
	wait()
	if _, err := a.jobs().Load(ripKind, "none-sr9"); err == nil {
		t.Fatal("a finished rip leaves its record")
	}
}

func TestASecondInstanceLeavesADriveAnotherOneIsReadingAlone(t *testing.T) {
	first := &fakeRipper{scan: heat(), exitDir: t.TempDir(), hold: make(chan struct{}),
		started: make(chan struct{})}
	a, _ := ripAppIn(t, t.TempDir(), first)
	locks := t.TempDir() // both instances look for locks in the same place
	t.Setenv("MKVAUTO_LOCK_DIR", locks)
	wait := startRip(a)
	<-first.started // the first instance is ripping

	// Another instance (another HOME, same machine) is handed the same drive.
	second := &fakeRipper{scan: heat(), exitDir: t.TempDir()}
	b, events := ripAppIn(t, t.TempDir(), second)
	t.Setenv("MKVAUTO_LOCK_DIR", locks)
	rip(t, b)
	if len(second.ripped) != 0 || len(b.queue.GetAll()) != 0 {
		t.Fatalf("the second instance ripped %v and queued %d", second.ripped, len(b.queue.GetAll()))
	}
	if !slices.Contains(events(), "error") {
		t.Errorf("events %v; want the drive card told it is in use", events())
	}
	close(first.hold)
	wait()

	// Once the first is done the drive is free again.
	third := &fakeRipper{scan: heat(), exitDir: t.TempDir()}
	c, _ := ripAppIn(t, t.TempDir(), third)
	t.Setenv("MKVAUTO_LOCK_DIR", locks)
	rip(t, c)
	if len(third.ripped) != 1 {
		t.Fatalf("the drive stayed locked after the first rip: ripped %v", third.ripped)
	}
}

func TestARecoveryOfferFreesTheDriveForTheRecoveryTool(t *testing.T) {
	t.Setenv("MKVAUTO_LOCK_DIR", t.TempDir())
	fake := &fakeRipper{ripErr: &makemkv.ReadError{Count: 3, File: "00800.m2ts"}, scan: heat()}
	a, _ := ripAppIn(t, t.TempDir(), fake)
	rip(t, a)
	if offer := a.offers["/dev/none-sr9"]; offer == nil {
		t.Fatal("no recovery offered")
	}
	lock, err := disk.LockDrive("/dev/none-sr9")
	if err != nil {
		t.Fatalf("the recovery would find the drive taken: %v", err)
	}
	lock.Unlock()
}
