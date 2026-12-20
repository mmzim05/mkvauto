package encode

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mmzim/mkvauto/internal/logs"
)

type WorkerControl int

const (
	WorkerPause WorkerControl = iota
	WorkerResume
	WorkerStop
	WorkerDelete
)

type ProgressUpdate struct {
	ItemID   string
	Progress float64
	// Done is set once the item has left the encoding state
	// (completed, failed, cancelled or removed).
	Done bool
}

type Worker struct {
	queue               *Queue
	handbrake           *HandBrake
	progressCh          chan<- ProgressUpdate
	controlCh           <-chan WorkerControl
	logCh               chan<- logs.Entry
	paused              bool
	shouldDeleteCurrent bool
	// TakeJobs, when set, says whether to start the next queued item by
	// itself (auto encode); false leaves the queue alone.
	TakeJobs func() bool
	// Detect, when set, detects the settings of one movie that waits for
	// them and reports whether there was one. It runs before an encode is
	// taken, so the worker does one job at a time, detections first.
	Detect func(context.Context) bool
	// EncodeFirst, when set and true, takes a queued encode before a
	// detection instead.
	EncodeFirst func() bool
	// Tuned, when set, encodes the items marked Tuned in place of
	// HandBrake; Cancel stops it (WorkerStop, WorkerDelete). It is
	// restartable from its work folder, so it also runs an item an earlier
	// session left encoding.
	Tuned func(ctx context.Context, item *QueueItem, progressCh chan<- float64,
		logCh chan<- logs.Entry) error
	cancelTuned  context.CancelFunc
	tunedMu      sync.Mutex
	tunedStopped atomic.Bool
	// Finished, when set, is called with an item's id once its encode is
	// in place.
	Finished func(id string)
}

// NewWorker is an encoder that takes items from queue and runs them with handbrake.
func NewWorker(queue *Queue, handbrake *HandBrake, progressCh chan<- ProgressUpdate, controlCh <-chan WorkerControl, logCh chan<- logs.Entry) *Worker {
	return &Worker{
		queue:      queue,
		handbrake:  handbrake,
		progressCh: progressCh,
		controlCh:  controlCh,
		logCh:      logCh,
		paused:     false,
	}
}

// Run starts the worker loop
func (w *Worker) Run(ctx context.Context) {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	// An encode the previous session left running (an update restart)
	// is followed to its end before anything else.
	if item := w.queue.GetCurrent(); item != nil {
		w.encodeItem(ctx, item, w.runnerFor(item, w.handbrake.Adopt))
		w.progressCh <- ProgressUpdate{ItemID: item.ID, Done: true}
	}

	for {
		select {
		case <-ctx.Done():
			return

		case ctrl := <-w.controlCh:
			w.handleControl(ctrl)

		case <-ticker.C:
			if w.paused || (w.TakeJobs != nil && !w.TakeJobs()) {
				continue
			}

			encodeFirst := w.EncodeFirst != nil && w.EncodeFirst()
			if !encodeFirst && w.Detect != nil && w.Detect(ctx) {
				continue
			}

			// Get next queued item
			item := w.queue.GetNext()
			if item == nil {
				if encodeFirst && w.Detect != nil {
					w.Detect(ctx)
				}
				continue
			}

			// Process the item
			if err := w.queue.SetStatus(item.ID, StatusEncoding); err != nil {
				fmt.Printf("Failed to set encoding status: %v\n", err)
				continue
			}
			w.encodeItem(ctx, item, w.runnerFor(item, w.handbrake.Encode))
			w.progressCh <- ProgressUpdate{ItemID: item.ID, Done: true}
		}
	}
}

// handleControl handles pause/resume/stop commands
func (w *Worker) handleControl(ctrl WorkerControl) {
	switch ctrl {
	case WorkerPause:
		w.paused = true
		w.handbrake.Pause()
	case WorkerResume:
		w.paused = false
		w.handbrake.Resume()
	case WorkerStop:
		w.shouldDeleteCurrent = false
		w.handbrake.Cancel()
		w.stopTuned()
	case WorkerDelete:
		w.shouldDeleteCurrent = true
		w.handbrake.Cancel()
		w.stopTuned()
	}
}

// runnerFor is the function that encodes item: the tuned pipeline for a
// tuned item, else fallback (HandBrake). A stop or delete while it runs
// ends it with ErrKilled.
func (w *Worker) runnerFor(item *QueueItem, fallback encodeFunc) encodeFunc {
	if !item.Tuned || w.Tuned == nil {
		return fallback
	}
	return func(ctx context.Context, item *QueueItem, progressCh chan<- float64,
		logCh chan<- logs.Entry) error {
		ctx, cancel := context.WithCancel(ctx)
		w.tunedStopped.Store(false)
		w.tunedMu.Lock()
		w.cancelTuned = cancel
		w.tunedMu.Unlock()
		defer func() {
			w.tunedMu.Lock()
			w.cancelTuned = nil
			w.tunedMu.Unlock()
			cancel()
		}()
		err := w.Tuned(ctx, item, progressCh, logCh)
		if err != nil && w.tunedStopped.Swap(false) {
			return ErrKilled
		}
		return err
	}
}

// stopTuned cancels a running tuned encode.
func (w *Worker) stopTuned() {
	w.tunedMu.Lock()
	defer w.tunedMu.Unlock()
	if w.cancelTuned != nil {
		w.tunedStopped.Store(true)
		w.cancelTuned()
	}
}

// encodeFunc runs an encode: HandBrake.Encode, or Adopt for one an
// earlier session left running.
type encodeFunc func(ctx context.Context, item *QueueItem,
	progressCh chan<- float64, logCh chan<- logs.Entry) error

// encodeItem encodes a single item, already marked encoding.
func (w *Worker) encodeItem(ctx context.Context, item *QueueItem, run encodeFunc) {
	// Send initial progress update to set currentEncode in UI
	w.progressCh <- ProgressUpdate{ItemID: item.ID, Progress: 0}

	progressCh := make(chan float64, 10)
	forwardDone := w.forwardProgress(item.ID, progressCh)

	encodeDone := make(chan error, 1)
	go func() {
		encodeDone <- run(ctx, item, progressCh, w.logCh)
	}()
	// Control commands are handled while the encode runs.
	var err error
	for waiting := true; waiting; {
		select {
		case err = <-encodeDone:
			waiting = false
		case ctrl := <-w.controlCh:
			w.handleControl(ctrl)
		}
	}
	close(progressCh)
	// Drain forwarded progress so it cannot arrive after the Done update.
	<-forwardDone
	w.finishItem(ctx, item, err)
}

// forwardProgress passes the encode's progress to the queue and the page
// until progressCh is closed; the returned channel closes once it has.
func (w *Worker) forwardProgress(id string, progressCh <-chan float64) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		for progress := range progressCh {
			w.queue.UpdateProgress(id, progress)
			w.progressCh <- ProgressUpdate{ItemID: id, Progress: progress}
		}
	}()
	return done
}

// finishItem records how the item's encode ended.
func (w *Worker) finishItem(ctx context.Context, item *QueueItem, err error) {
	switch {
	case errors.Is(err, ErrDetached) || ctx.Err() != nil:
		// This session ends: the next start follows the encode when it
		// was left running, else starts it over.
	case errors.Is(err, ErrNotRunning):
		if err := w.queue.Requeue(item.ID); err != nil {
			w.log(logs.Error, item.ID, "Requeue: %v", err)
		}
	case errors.Is(err, ErrKilled):
		w.finishKilled(item)
	case err != nil:
		w.queue.Fail(item.ID, err)
		w.log(logs.Error, item.ID, "Encoding failed: %v", err)
	default:
		w.queue.Complete(item.ID)
		if w.Finished != nil {
			w.Finished(item.ID)
		}
	}
}

// finishKilled handles an encode the user cancelled: Delete removes the
// item, Stop puts it back in the queue on hold until the user releases it.
func (w *Worker) finishKilled(item *QueueItem) {
	if w.shouldDeleteCurrent {
		w.queue.Remove(item.ID)
		w.log(logs.Info, item.ID, "Encoding cancelled and removed: %s", item.TitleName)
		w.shouldDeleteCurrent = false
		return
	}
	if err := w.queue.Stop(item.ID); err != nil {
		w.log(logs.Error, item.ID, "Requeue stopped encode: %v", err)
	}
	w.log(logs.Info, item.ID, "Encoding stopped, queued on hold: %s", item.TitleName)
}

// log adds a line about an item's encode to the log, if it is kept.
func (w *Worker) log(level logs.Level, id, format string, args ...interface{}) {
	if w.logCh != nil {
		w.logCh <- logs.New("encode:"+id, level, format, args...)
	}
}
