package encode

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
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
	logCh               chan<- string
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
	// Finished, when set, is called with an item's id once its encode is
	// in place.
	Finished func(id string)
}

// NewWorker is an encoder that takes items from queue and runs them with handbrake.
func NewWorker(queue *Queue, handbrake *HandBrake, progressCh chan<- ProgressUpdate, controlCh <-chan WorkerControl, logCh chan<- string) *Worker {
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
		w.encodeItem(ctx, item, w.handbrake.Adopt)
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
			w.encodeItem(ctx, item, w.handbrake.Encode)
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
	case WorkerDelete:
		w.shouldDeleteCurrent = true
		w.handbrake.Cancel()
	}
}

// encodeFunc runs an encode: HandBrake.Encode, or Adopt for one an
// earlier session left running.
type encodeFunc func(ctx context.Context, item *QueueItem,
	progressCh chan<- float64, logCh chan<- string) error

// encodeItem encodes a single item, already marked encoding.
func (w *Worker) encodeItem(ctx context.Context, item *QueueItem, run encodeFunc) {
	// Send initial progress update to set currentEncode in UI
	w.progressCh <- ProgressUpdate{
		ItemID:   item.ID,
		Progress: 0,
	}

	// Create progress channel for this item
	progressCh := make(chan float64, 10)

	// Forward progress updates
	forwardDone := make(chan struct{})
	go func() {
		defer close(forwardDone)
		for progress := range progressCh {
			w.queue.UpdateProgress(item.ID, progress)
			w.progressCh <- ProgressUpdate{
				ItemID:   item.ID,
				Progress: progress,
			}
		}
	}()

	// Tag HandBrake's log lines with the item so its card can show them.
	itemLog := w.logCh
	if w.logCh != nil {
		tagged := make(chan string, 100)
		itemLog = tagged
		forwarded := make(chan struct{})
		defer func() {
			close(tagged)
			<-forwarded
		}()
		go func() {
			defer close(forwarded)
			for line := range tagged {
				w.logCh <- fmt.Sprintf("[encode:%s] %s", item.ID, line)
			}
		}()
	}

	// Monitor control channel during encoding
	encodeDone := make(chan error, 1)
	go func() {
		encodeDone <- run(ctx, item, progressCh, itemLog)
	}()

	// Wait for encoding to complete or control signal
	var err error
	for {
		select {
		case err = <-encodeDone:
			goto handleResult
		case ctrl := <-w.controlCh:
			w.handleControl(ctrl)
		}
	}

handleResult:
	close(progressCh)
	// Drain forwarded progress so it cannot arrive after the Done update.
	<-forwardDone

	switch {
	case errors.Is(err, ErrDetached) || ctx.Err() != nil:
		// This session ends: the next start follows the encode when it
		// was left running, else starts it over.
		return
	case errors.Is(err, ErrNotRunning):
		if err := w.queue.Requeue(item.ID); err != nil && w.logCh != nil {
			w.logCh <- fmt.Sprintf("[encode:%s] Requeue: %v", item.ID, err)
		}
		return
	}
	if err != nil {
		// Check if it was cancelled (process killed)
		errStr := err.Error()
		if strings.Contains(errStr, "killed") || strings.Contains(errStr, "signal") {
			// Check if we should delete or just fail
			if w.shouldDeleteCurrent {
				// Delete from queue
				w.queue.Remove(item.ID)
				if w.logCh != nil {
					w.logCh <- fmt.Sprintf("[encode:%s] Encoding cancelled and removed: %s", item.ID, item.TitleName)
				}
				w.shouldDeleteCurrent = false
				return
			} else {
				// Back to Queued, on hold until the user releases it.
				if err := w.queue.Stop(item.ID); err != nil && w.logCh != nil {
					w.logCh <- fmt.Sprintf("[encode:%s] Requeue stopped encode: %v", item.ID, err)
				}
				if w.logCh != nil {
					w.logCh <- fmt.Sprintf("[encode:%s] Encoding stopped, queued on hold: %s", item.ID, item.TitleName)
				}
				return
			}
		}

		// Real failure - mark as failed
		w.queue.Fail(item.ID, err)
		if w.logCh != nil {
			w.logCh <- fmt.Sprintf("[encode:%s] Encoding failed: %v", item.ID, err)
		}
		return
	}

	// Mark as complete
	w.queue.Complete(item.ID)
	if w.Finished != nil {
		w.Finished(item.ID)
	}
}
