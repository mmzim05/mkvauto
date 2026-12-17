package tasks

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mmzim/mkvauto/internal/fsutil"
	"github.com/mmzim/mkvauto/internal/logs"
)

// recorder collects what a runner reports.
type recorder struct {
	mu      sync.Mutex
	done    []string
	failed  []string
	entries []logs.Entry
}

func (rec *recorder) deps(do func(context.Context, *Task) error) Deps {
	return Deps{
		Do:       do,
		Changed:  func() {},
		Finished: func() {},
		Log: func(e logs.Entry) {
			rec.mu.Lock()
			rec.entries = append(rec.entries, e)
			rec.mu.Unlock()
		},
		Fail: func(task *Task, err error) {
			rec.mu.Lock()
			rec.failed = append(rec.failed, task.ID+": "+err.Error())
			rec.mu.Unlock()
		},
		Restarting: func() bool { return false },
	}
}

func (rec *recorder) doneIDs() []string {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return append([]string(nil), rec.done...)
}

// start runs the runner until the returned stop is called.
func start(t *testing.T, r *Runner) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { r.Run(ctx); close(ended) }()
	return func() { cancel(); <-ended }
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestTasksRunOneAtATimeInTheOrderAsked(t *testing.T) {
	rec := &recorder{}
	var running, overlap atomic.Int32
	r := New("", rec.deps(func(ctx context.Context, task *Task) error {
		if running.Add(1) > 1 {
			overlap.Add(1)
		}
		time.Sleep(10 * time.Millisecond)
		running.Add(-1)
		rec.mu.Lock()
		rec.done = append(rec.done, task.ID+"/"+task.Kind)
		rec.mu.Unlock()
		return nil
	}))
	r.Add("heat", "report")
	r.Add("heat", "send")
	r.Add("ronin", "send")
	r.Add("ronin", "send") // already waiting
	stop := start(t, r)
	defer stop()
	waitFor(t, "three tasks", func() bool { return len(rec.doneIDs()) == 3 })
	want := []string{"heat/report", "heat/send", "ronin/send"}
	for i, got := range rec.doneIDs() {
		if got != want[i] {
			t.Fatalf("order %v; want %v", rec.doneIDs(), want)
		}
	}
	if overlap.Load() != 0 {
		t.Error("two tasks ran at once")
	}
	if r.Pending() {
		t.Error("tasks still pending after they all ran")
	}
}

func TestAFailedTaskIsReportedAndTheNextOneRuns(t *testing.T) {
	rec := &recorder{}
	r := New("", rec.deps(func(ctx context.Context, task *Task) error {
		if task.ID == "bad" {
			return errors.New("no space")
		}
		rec.mu.Lock()
		rec.done = append(rec.done, task.ID)
		rec.mu.Unlock()
		return nil
	}))
	r.Add("bad", "send")
	r.Add("good", "send")
	stop := start(t, r)
	defer stop()
	waitFor(t, "the good task", func() bool { return len(rec.doneIDs()) == 1 })
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.failed) != 1 || rec.failed[0] != "bad: no space" {
		t.Fatalf("failed %v; want the no-space failure reported once", rec.failed)
	}
}

func TestWaitingTasksSurviveARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "movie-tasks.json")
	rec := &recorder{}
	first := New(path, rec.deps(nil))
	first.Add("heat", "send")
	first.Add("ronin", "clean")

	second := New(path, rec.deps(nil))
	second.Load()
	got := second.List()
	if len(got) != 2 || got[0].ID != "heat" || got[1].Kind != "clean" || got[0].Step != "Waiting" {
		t.Fatalf("tasks after the restart: %+v", got)
	}
}

func TestAnUnreadableTaskFileLeavesTheRunnerEmptyAndSaysSo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "movie-tasks.json")
	rec := &recorder{}
	r := New(path, rec.deps(nil))
	r.Add("heat", "send")
	if err := writeFile(path, "{broken"); err != nil {
		t.Fatal(err)
	}
	again := New(path, rec.deps(nil))
	again.Load()
	if again.Pending() {
		t.Fatal("loaded tasks from a broken file")
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.entries) == 0 || rec.entries[len(rec.entries)-1].Level != logs.Error {
		t.Fatalf("entries %+v; want an error entry", rec.entries)
	}
}

func TestCancelDropsWaitingTasksAndStopsTheRunningOne(t *testing.T) {
	rec := &recorder{}
	started := make(chan struct{})
	r := New("", rec.deps(func(ctx context.Context, task *Task) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}))
	r.Add("heat", "send")
	r.Add("ronin", "send")
	stop := start(t, r)
	defer stop()
	<-started

	if err := r.Cancel("ronin"); err != nil {
		t.Fatalf("cancel a waiting task: %v", err)
	}
	if got := r.List(); len(got) != 1 || got[0].ID != "heat" {
		t.Fatalf("tasks %+v; want only the running heat", got)
	}
	if err := r.Cancel("heat"); err != nil {
		t.Fatalf("cancel the running task: %v", err)
	}
	waitFor(t, "the canceled task to leave", func() bool { return !r.Pending() })
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.failed) != 0 {
		t.Errorf("a canceled task was reported as failed: %v", rec.failed)
	}
	if err := r.Cancel("nobody"); err == nil {
		t.Error("canceling a movie with no task did not fail")
	}
}

func TestNoTaskStartsWhileARestartWaits(t *testing.T) {
	rec := &recorder{}
	var restarting atomic.Bool
	restarting.Store(true)
	deps := rec.deps(func(ctx context.Context, task *Task) error {
		rec.mu.Lock()
		rec.done = append(rec.done, task.ID)
		rec.mu.Unlock()
		return nil
	})
	deps.Restarting = restarting.Load
	r := New("", deps)
	r.Add("heat", "send")
	stop := start(t, r)
	defer stop()
	time.Sleep(50 * time.Millisecond)
	if len(rec.doneIDs()) != 0 {
		t.Fatal("a task started while a restart waited")
	}
	restarting.Store(false)
	r.wake <- struct{}{}
	waitFor(t, "the task after the restart was given up", func() bool { return len(rec.doneIDs()) == 1 })
}

func TestOnlyWorkInsideThisProcessHoldsBackARestart(t *testing.T) {
	rec := &recorder{}
	inside := make(chan *Task)
	release := make(chan struct{})
	r := New("", rec.deps(func(ctx context.Context, task *Task) error {
		inside <- task
		<-release
		return nil
	}))
	r.Add("heat", "send")
	stop := start(t, r)
	defer stop()
	task := <-inside
	if !r.Working() {
		t.Error("a running task did not count as working")
	}
	task.SetDetached(true)
	if r.Working() {
		t.Error("detached work (an upload process) held back a restart")
	}
	close(release)
}

func TestStepsReachTheListAndUploadingIsMarked(t *testing.T) {
	rec := &recorder{}
	inside := make(chan *Task)
	release := make(chan struct{})
	r := New("", rec.deps(func(ctx context.Context, task *Task) error {
		inside <- task
		<-release
		return nil
	}))
	r.Add("heat", "send")
	stop := start(t, r)
	defer stop()
	task := <-inside
	task.SetStep("Sending", 42)
	task.SetUploading()
	got := r.List()[0]
	if got.Step != "Sending" || got.Progress != 42 || !got.Uploading || !got.Running {
		t.Fatalf("task %+v; want it running, uploading, at 42%% of Sending", got)
	}
	close(release)
}

func TestATaskWithoutARunnerKeepsItsOwnStepAndFlags(t *testing.T) {
	task := &Task{ID: "heat", Kind: "clean"}
	task.SetStep("Checking", 10)
	task.SetUploading()
	task.SetDetached(true)
	if task.Step != "Checking" || !task.Uploading || task.Canceled() {
		t.Fatalf("task %+v", task)
	}
}

func writeFile(path, content string) error {
	return fsutil.WriteFileAtomic(path, []byte(content), 0o644)
}
