package app

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/mmzim/mkvauto/internal/encode"
)

// An update restart waits for work it would cut short (here a settings
// detection on this machine), but not for encodes, which go on.
func TestUpdateRestartWaitsForRunningWork(t *testing.T) {
	a, _ := recordingApp()
	a.queue = encode.NewQueue(filepath.Join(t.TempDir(), "queue.json"))
	a.queue.Add(&encode.QueueItem{ID: "running", Status: encode.StatusQueued,
		Analyzing: true})
	a.queue.Add(&encode.QueueItem{ID: "encoding", Status: encode.StatusQueued})
	a.queue.Add(&encode.QueueItem{ID: "waiting", Status: encode.StatusQueued})
	if a.queue.ClaimAnalysis(localWorkerID, "this machine", 0) == nil {
		t.Fatal("no detection started")
	}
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
		t.Fatal("quit while a detection was running")
	case <-time.After(3 * restartPoll):
	}
	if !a.busyNow() {
		t.Fatal("the running detection does not count as busy")
	}
	// The queued movie and the encode do not hold the restart up.
	if err := a.queue.Remove("running"); err != nil {
		t.Fatal(err)
	}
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
