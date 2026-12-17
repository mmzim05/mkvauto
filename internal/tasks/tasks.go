// Package tasks runs the jobs on library movies that follow an encode: the
// report, deleting the raw rip, sending to the target drive. They run one
// at a time, in the order they were asked for, so only one upload ever
// runs; the waiting ones are saved, so a restart keeps them.
//
// The runner knows nothing of what a task does: Deps.Do runs it.
package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/mmzim/mkvauto/internal/fsutil"
	"github.com/mmzim/mkvauto/internal/logs"
)

const (
	// idlePoll is how often an idle runner looks again (a restart that
	// was given up lets tasks start again).
	idlePoll = 5 * time.Second
	// stepEvery is the most often progress reaches the page.
	stepEvery = 500 * time.Millisecond
)

// Task is a job on one library movie, shown on its card.
type Task struct {
	ID       string  `json:"id"` // library movie id (folder name)
	Kind     string  `json:"kind"`
	Step     string  `json:"step"`
	Progress float64 `json:"progress"`
	Running  bool    `json:"running"`
	// Uploading is set once the task copies the movie to the target drive.
	Uploading bool `json:"uploading"`

	runner *Runner
	// detached: the work runs in a process of its own, which a restart
	// leaves running.
	detached bool
	// cancel ends the running task's context; canceled records that the
	// user asked for it, so the end is not reported as a failure.
	cancel   context.CancelFunc
	canceled bool
}

// Deps is what the runner needs from the app around it.
type Deps struct {
	// Do runs one task; it returns when the task is over.
	Do func(ctx context.Context, task *Task) error
	// Changed tells the page the tasks changed; Finished that a task is
	// over, so lists that depend on it can be read again.
	Changed  func()
	Finished func()
	// Log records an entry; Fail reports a task that failed.
	Log  func(logs.Entry)
	Fail func(task *Task, err error)
	// Restarting reports that the app waits to restart for an update, so
	// no task starts.
	Restarting func() bool
}

// Runner holds the tasks; the first one runs.
type Runner struct {
	Deps
	mu    sync.Mutex
	tasks []*Task
	wake  chan struct{}
	// path is where the tasks are saved, so a restart keeps them.
	path string
	// emitted is when progress was last sent to the page.
	emitted time.Time
}

// New is a runner that saves its tasks in the file at path.
func New(path string, deps Deps) *Runner {
	return &Runner{Deps: deps, path: path, wake: make(chan struct{}, 1)}
}

// Add queues a task of kind on movie id, unless one is waiting already.
func (r *Runner) Add(id, kind string) {
	r.mu.Lock()
	for _, task := range r.tasks {
		if task.ID == id && task.Kind == kind {
			r.mu.Unlock()
			return
		}
	}
	r.tasks = append(r.tasks, &Task{ID: id, Kind: kind, Step: "Waiting", runner: r})
	r.save()
	r.mu.Unlock()
	select {
	case r.wake <- struct{}{}:
	default:
	}
	r.Changed()
}

// Cancel drops the waiting tasks of movie id and cancels its running one.
// The running one is removed by Run once it ends.
func (r *Runner) Cancel(id string) error {
	r.mu.Lock()
	found := false
	kept := r.tasks[:0]
	for _, task := range r.tasks {
		switch {
		case task.ID != id:
			kept = append(kept, task)
		case task.Running:
			task.canceled = true
			if task.cancel != nil {
				task.cancel()
			}
			kept = append(kept, task)
			found = true
		default:
			found = true // a waiting task is simply dropped
		}
	}
	r.tasks = kept
	r.save()
	r.mu.Unlock()
	if !found {
		return fmt.Errorf("%s has no task to cancel", id)
	}
	r.Changed()
	return nil
}

// List copies the tasks, for the page.
func (r *Runner) List() []Task {
	r.mu.Lock()
	defer r.mu.Unlock()
	list := make([]Task, len(r.tasks))
	for i, task := range r.tasks {
		list[i] = *task
	}
	return list
}

// Pending reports whether a task waits or runs.
func (r *Runner) Pending() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.tasks) > 0
}

// Working reports whether a task works inside this process. The waiting
// tasks are saved and detached work runs in a process of its own, so
// neither holds back a restart.
func (r *Runner) Working() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.tasks) > 0 && r.tasks[0].Running && !r.tasks[0].detached
}

// SetStep records how far the task is; progress reaches the page at most
// twice a second.
func (t *Task) SetStep(step string, progress float64) {
	r := t.runner
	if r == nil {
		t.Step, t.Progress = step, progress
		return
	}
	r.mu.Lock()
	changed := t.Step != step
	t.Step, t.Progress = step, progress
	due := changed || time.Since(r.emitted) > stepEvery
	if due {
		r.emitted = time.Now()
	}
	r.mu.Unlock()
	if due {
		r.Changed()
	}
}

// SetUploading marks that the task copies its movie to the target drive.
func (t *Task) SetUploading() { t.set(func() { t.Uploading = true }) }

// SetDetached marks whether the task's work runs in a process of its own.
func (t *Task) SetDetached(detached bool) { t.set(func() { t.detached = detached }) }

// Canceled reports whether the user canceled the task.
func (t *Task) Canceled() bool {
	if t.runner == nil {
		return t.canceled
	}
	t.runner.mu.Lock()
	defer t.runner.mu.Unlock()
	return t.canceled
}

func (t *Task) set(change func()) {
	if t.runner == nil {
		change()
		return
	}
	t.runner.mu.Lock()
	change()
	t.runner.mu.Unlock()
}

// Run runs the tasks one at a time until ctx ends.
func (r *Runner) Run(ctx context.Context) {
	for {
		task := r.next()
		if task == nil {
			select {
			case <-ctx.Done():
				return
			case <-r.wake:
			case <-time.After(idlePoll):
			}
			continue
		}
		r.Changed()
		taskCtx, cancel := context.WithCancel(ctx)
		r.mu.Lock()
		task.cancel = cancel
		r.mu.Unlock()
		err := r.Do(taskCtx, task)
		cancel()
		if ctx.Err() != nil {
			// The session ends: the task stays saved, and the next session
			// runs it again (an upload it follows).
			return
		}
		r.finish(task, err)
	}
}

// next starts the first task, unless a restart for an update waits.
func (r *Runner) next() *Task {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.tasks) == 0 || r.Restarting() {
		return nil
	}
	r.tasks[0].Running = true
	return r.tasks[0]
}

// finish reports how a task ended and removes it.
func (r *Runner) finish(task *Task, err error) {
	switch {
	case task.Canceled():
		r.Log(logs.Infof("", "%s: %s canceled", task.ID, task.Kind))
	case err != nil:
		r.Log(logs.Errorf("", "%s: %v", task.ID, err))
		r.Fail(task, err)
	}
	r.mu.Lock()
	r.tasks = r.tasks[1:]
	r.save()
	r.mu.Unlock()
	r.Changed()
	r.Finished()
}

// saved is a task as saved.
type saved struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
}

// save writes the tasks to r.path; the caller holds r.mu.
func (r *Runner) save() {
	if r.path == "" {
		return
	}
	list := make([]saved, len(r.tasks))
	for i, task := range r.tasks {
		list[i] = saved{ID: task.ID, Kind: task.Kind}
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err == nil {
		err = fsutil.WriteFileAtomic(r.path, data, 0o644)
	}
	if err != nil && r.Log != nil {
		r.Log(logs.Errorf("", "Could not save the movie tasks: %v", err))
	}
}

// Load reads the tasks an earlier session saved. A file that cannot be
// read leaves the runner empty.
func (r *Runner) Load() {
	data, err := os.ReadFile(r.path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	var list []saved
	if err == nil {
		err = json.Unmarshal(data, &list)
	}
	if err != nil {
		r.Log(logs.Errorf("", "Could not read the movie tasks: %v", err))
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, task := range list {
		r.tasks = append(r.tasks, &Task{ID: task.ID, Kind: task.Kind,
			Step: "Waiting", runner: r})
	}
}
