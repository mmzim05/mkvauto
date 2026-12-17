package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/mmzim/mkvauto/internal/detach"
	"github.com/mmzim/mkvauto/internal/library"
	"github.com/mmzim/mkvauto/internal/logs"
)

// Uploads to the target drive run in a process of their own (mkvauto
// upload PLAN, uploadcmd.go), like encodes: a restart for an update leaves
// the copy running and the next session follows it, and a copy that was
// stopped is continued from its .part file. The movie tasks are saved, so
// the ones still waiting survive a restart too.

// An upload is recorded in the job registry under this kind and ref: one
// runs at a time.
const (
	uploadKind = "upload"
	uploadRef  = "current"
)

const (
	// uploadPoll is how often a running upload's progress is read.
	uploadPoll = time.Second
	// taskIdlePoll is how often an idle task runner looks again (a restart
	// that was given up lets tasks start again).
	taskIdlePoll = 5 * time.Second
)

// uploadFiles are where the upload process's plan, record, log, exit code
// and progress are kept.
type uploadFiles struct{ plan, job, log, exit, progress string }

func uploadPaths() (uploadFiles, error) {
	dir, err := stateDir()
	if err != nil {
		return uploadFiles{}, err
	}
	name := func(file string) string { return filepath.Join(dir, file) }
	return uploadFiles{plan: name("upload-plan.json"), job: name("upload.json"),
		log: name("upload.log"), exit: name("upload.exit"),
		progress: name("upload-progress.json")}, nil
}

// savedUpload is the plan of the upload an earlier session started for
// the movie id, if there is one.
func (a *App) savedUpload(id string) (library.UploadPlan, bool) {
	var plan library.UploadPlan
	files, err := uploadPaths()
	if err != nil {
		return plan, false
	}
	data, err := os.ReadFile(files.plan)
	if err != nil || json.Unmarshal(data, &plan) != nil || plan.Name != id ||
		len(plan.Files) == 0 {
		return plan, false
	}
	return plan, true
}

// upload copies the plan in the upload process, then finishes the send
// here (library.FinishSend). A running upload process of the same plan is
// followed instead of started. When ctx ends first, the process goes on.
func (a *App) upload(ctx context.Context, task *MovieTask, plan library.UploadPlan) (bool, error) {
	files, err := uploadPaths()
	if err != nil {
		return false, err
	}
	plan.Progress = files.progress
	// An upload an earlier version left running is recorded in its old file.
	if err := a.jobs().Import(files.job, uploadKind, uploadRef); err != nil {
		return false, err
	}
	job, err := a.jobs().Load(uploadKind, uploadRef)
	following := err == nil && a.sameUpload(plan) &&
		(job.Alive() || fileExists(job.Exit))
	if !following {
		if job, err = a.startUpload(files, plan); err != nil {
			return false, err
		}
		a.recordLog(logs.Infof("", "Uploading %s to %s", plan.Name, plan.Dest))
	} else {
		a.recordLog(logs.Infof("", "Following the upload of %s", plan.Name))
	}
	a.targetTasks.mu.Lock()
	task.detached = true
	a.targetTasks.mu.Unlock()
	defer func() {
		a.targetTasks.mu.Lock()
		task.detached = false
		a.targetTasks.mu.Unlock()
	}()
	for job.Alive() {
		a.showUpload(task, files.progress)
		select {
		case <-ctx.Done():
			// A canceled task ends its copy; a session that ends leaves it
			// running for the next one to follow.
			a.targetTasks.mu.Lock()
			canceled := task.canceled
			a.targetTasks.mu.Unlock()
			if canceled {
				job.Kill()
				a.removeUploadFiles(files)
			}
			return false, ctx.Err()
		case <-time.After(uploadPoll):
		}
	}
	a.showUpload(task, files.progress)
	result := job.Result()
	// The .part files stay on a failure: the next send continues them.
	a.removeUploadFiles(files)
	if result != nil {
		return false, fmt.Errorf("upload: %w", result)
	}
	a.setTaskStep(task, "Finishing", 100)
	return a.lib().FinishSend(plan)
}

// sameUpload: the saved plan is this one.
func (a *App) sameUpload(plan library.UploadPlan) bool {
	saved, ok := a.savedUpload(plan.Name)
	return ok && saved.Dest == plan.Dest && len(saved.Files) == len(plan.Files)
}

// startUpload writes the plan and starts the upload process on it.
func (a *App) startUpload(files uploadFiles, plan library.UploadPlan) (*detach.Job, error) {
	data, err := json.MarshalIndent(plan, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := writeFileAtomic(files.plan, data); err != nil {
		return nil, fmt.Errorf("save the upload plan: %w", err)
	}
	os.Remove(files.progress)
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	job, err := detach.Start(files.log, files.exit, exe, "upload", files.plan)
	if err != nil {
		return nil, err
	}
	job.Kind, job.Ref = uploadKind, uploadRef
	if err := a.jobs().Save(job); err != nil {
		job.Kill()
		return nil, fmt.Errorf("record the upload: %w", err)
	}
	return job, nil
}

// showUpload puts the upload process's progress on the task.
func (a *App) showUpload(task *MovieTask, path string) {
	progress, err := library.ReadUploadProgress(path)
	if err != nil || progress.Total == 0 {
		a.setTaskStep(task, "Sending", 0)
		return
	}
	a.setTaskStep(task, progress.Step, 100*float64(progress.Done)/float64(progress.Total))
}

func (a *App) removeUploadFiles(files uploadFiles) {
	a.jobs().Remove(uploadKind, uploadRef)
	for _, path := range []string{files.plan, files.job, files.exit, files.progress} {
		os.Remove(path)
	}
}

func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// savedTask is a movie task as saved.
type savedTask struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
}

// save writes the tasks to r.path; the caller holds r.mu.
func (r *targetRunner) save() {
	if r.path == "" {
		return
	}
	saved := make([]savedTask, len(r.tasks))
	for i, task := range r.tasks {
		saved[i] = savedTask{ID: task.ID, Kind: task.Kind}
	}
	data, err := json.MarshalIndent(saved, "", "  ")
	if err == nil {
		err = writeFileAtomic(r.path, data)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "save movie tasks: %v\n", err)
	}
}

// load reads the tasks an earlier session saved.
func (r *targetRunner) load() {
	data, err := os.ReadFile(r.path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "read movie tasks: %v\n", err)
		}
		return
	}
	var saved []savedTask
	if json.Unmarshal(data, &saved) != nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, task := range saved {
		r.tasks = append(r.tasks, &MovieTask{ID: task.ID, Kind: task.Kind, Step: "Waiting"})
	}
}
