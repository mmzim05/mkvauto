package encode

import (
	"context"
	"errors"
	"fmt"
	"github.com/mmzim/mkvauto/internal/logs"
	"path/filepath"
	"testing"
)

// encodingWorker is a worker with one item in the encoding state; the
// encode it runs is run.
func encodingWorker(t *testing.T) (*Worker, *Queue, *QueueItem, *[]string) {
	t.Helper()
	queue := NewQueue(filepath.Join(t.TempDir(), "queue.json"))
	item := &QueueItem{ID: "a", TitleName: "Heat", SourcePath: "/raw/heat.mkv"}
	if err := queue.Add(item); err != nil {
		t.Fatal(err)
	}
	if err := queue.SetStatus(item.ID, StatusEncoding); err != nil {
		t.Fatal(err)
	}
	progress := make(chan ProgressUpdate, 100)
	logLines := make(chan logs.Entry, 100)
	finished := []string{}
	worker := NewWorker(queue, nil, progress, make(chan WorkerControl), logLines)
	worker.Finished = func(id string) { finished = append(finished, id) }
	return worker, queue, item, &finished
}

func running(err error) encodeFunc {
	return func(ctx context.Context, item *QueueItem, progress chan<- float64,
		logLines chan<- logs.Entry) error {
		progress <- 50
		logLines <- logs.Infof("encode:"+item.ID, "Encoding: 50 %%")
		return err
	}
}

func TestAFinishedEncodeIsCompleteAndReported(t *testing.T) {
	worker, queue, item, finished := encodingWorker(t)
	worker.encodeItem(context.Background(), item, running(nil))
	got, _ := queue.Get("a")
	if got.Status != StatusComplete || len(*finished) != 1 {
		t.Fatalf("status %v, finished %v; want complete and reported", got.Status, *finished)
	}
}

func TestAFailedEncodeIsMarkedFailedWithItsError(t *testing.T) {
	worker, queue, item, _ := encodingWorker(t)
	worker.encodeItem(context.Background(), item, running(fmt.Errorf("HandBrakeCLI failed: exit status 3")))
	got, _ := queue.Get("a")
	if got.Status != StatusFailed || got.Error == "" {
		t.Fatalf("item %+v; want failed with its error", got)
	}
}

func TestAStoppedEncodeWaitsInTheQueueOnHold(t *testing.T) {
	worker, queue, item, _ := encodingWorker(t)
	worker.encodeItem(context.Background(), item, running(fmt.Errorf("run: %w", ErrKilled)))
	got, _ := queue.Get("a")
	if got.Status != StatusQueued || !got.Held {
		t.Fatalf("item %+v; want queued on hold", got)
	}
}

func TestADeletedEncodeLeavesTheQueue(t *testing.T) {
	worker, queue, item, _ := encodingWorker(t)
	worker.shouldDeleteCurrent = true
	worker.encodeItem(context.Background(), item, running(ErrKilled))
	if _, ok := queue.Get("a"); ok {
		t.Fatal("the deleted item is still queued")
	}
	if worker.shouldDeleteCurrent {
		t.Error("the delete request was not cleared")
	}
}

func TestAnEncodeThatWasNotLeftRunningStartsOver(t *testing.T) {
	worker, queue, item, _ := encodingWorker(t)
	worker.encodeItem(context.Background(), item, running(ErrNotRunning))
	got, _ := queue.Get("a")
	if got.Status != StatusQueued || got.Held {
		t.Fatalf("item %+v; want queued to start over", got)
	}
}

func TestAnEncodeLeftRunningByAnEndingSessionIsNotTouched(t *testing.T) {
	worker, queue, item, finished := encodingWorker(t)
	worker.encodeItem(context.Background(), item, running(ErrDetached))
	got, _ := queue.Get("a")
	if got.Status != StatusEncoding || len(*finished) != 0 {
		t.Fatalf("item %+v; want it still encoding", got)
	}
}

func TestProgressAndLogLinesReachThePageTaggedWithTheItem(t *testing.T) {
	queue := NewQueue(filepath.Join(t.TempDir(), "queue.json"))
	item := &QueueItem{ID: "a"}
	queue.Add(item)
	progress := make(chan ProgressUpdate, 100)
	logLines := make(chan logs.Entry, 100)
	worker := NewWorker(queue, nil, progress, make(chan WorkerControl), logLines)
	worker.encodeItem(context.Background(), item, running(errors.New("boom")))
	close(progress)
	close(logLines)
	var sawHalf bool
	for update := range progress {
		sawHalf = sawHalf || update.Progress == 50
	}
	var tagged bool
	for entry := range logLines {
		tagged = tagged || entry.Line() == "[encode:a] Encoding: 50 %"
	}
	if !sawHalf || !tagged {
		t.Fatalf("progress seen %v, tagged log seen %v", sawHalf, tagged)
	}
}
