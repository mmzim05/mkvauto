package app

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/mmzim/mkvauto/internal/encode"
)

// An update restart waits for work it would cut short (here a drive's
// scan), but not for encodes, which go on.
func TestUpdateRestartWaitsForRunningWork(t *testing.T) {
	a, _ := recordingApp()
	a.queue = encode.NewQueue(filepath.Join(t.TempDir(), "queue.json"))
	a.queue.Add(&encode.QueueItem{ID: "encoding", Status: encode.StatusQueued})
	a.queue.Add(&encode.QueueItem{ID: "waiting", Status: encode.StatusQueued})
	a.activeDrivesMu.Lock()
	a.activeDrives = map[string]bool{"/dev/none-sr9": true}
	a.activeDrivesMu.Unlock()
	if a.queue.GetNext() == nil {
		t.Fatal("no encode started")
	}
	started := make(chan struct{}, 1)
	startAfterExit = func() error { started <- struct{}{}; return nil }
	quit := make(chan struct{})
	a.SetQuit(func() { close(quit) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := a.RestartForUpdate(ctx); err == nil {
		t.Fatal("restarted with no update installed")
	}
	a.setUpdate(func(s *UpdateState) { s.Status = "installed" })
	if err := a.RestartForUpdate(ctx); err != nil {
		t.Fatal(err)
	}
	if a.takesJobs() {
		t.Fatal("new work is taken while the restart waits")
	}
	select {
	case <-quit:
		t.Fatal("quit while a drive was working")
	case <-time.After(3 * restartPoll):
	}
	if !a.busyNow() {
		t.Fatal("a working drive does not count as busy")
	}
	// The queued movie and the encode do not hold the restart up.
	a.activeDrivesMu.Lock()
	delete(a.activeDrives, "/dev/none-sr9")
	a.activeDrivesMu.Unlock()
	if a.busyNow() {
		t.Fatal("a queued movie or an encode counts as work to wait for")
	}
	select {
	case <-quit:
	case <-time.After(3 * restartPoll):
		t.Fatal("no restart once the running work was done")
	}
	<-started
}
