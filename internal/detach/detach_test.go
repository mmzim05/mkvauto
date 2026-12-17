package detach

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// waitEnded waits until the job's session leader has ended.
func waitEnded(t *testing.T, job *Job) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for job.Alive() {
		if time.Now().After(deadline) {
			t.Fatal("the job did not end")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func startJob(t *testing.T, args ...string) *Job {
	t.Helper()
	dir := t.TempDir()
	job, err := Start(filepath.Join(dir, "log"), filepath.Join(dir, "exit"),
		args[0], args[1:]...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { job.Kill() })
	return job
}

func TestAFailedJobReportsItsExitCodeAndLastLogLine(t *testing.T) {
	job := startJob(t, "sh", "-c", "echo first; echo disc unreadable; exit 3")
	waitEnded(t, job)
	err := job.Result()
	if err == nil || !strings.Contains(err.Error(), "exit status 3: disc unreadable") {
		t.Fatalf("result %v; want the exit code and the log's last line", err)
	}
}

func TestAJobThatEndedWellHasNoError(t *testing.T) {
	job := startJob(t, "true")
	waitEnded(t, job)
	if err := job.Result(); err != nil {
		t.Fatalf("result %v; want none", err)
	}
}

func TestAKilledJobLeavesNoExitCode(t *testing.T) {
	job := startJob(t, "sleep", "30")
	if !job.Alive() {
		t.Fatal("the job is not running")
	}
	if err := job.Kill(); err != nil {
		t.Fatal(err)
	}
	waitEnded(t, job)
	if err := job.Result(); err == nil || !strings.Contains(err.Error(), "killed") {
		t.Fatalf("result %v; want killed", err)
	}
}

func TestAJobRecordSurvivesBeingWrittenAndRead(t *testing.T) {
	job := startJob(t, "sleep", "30")
	path := filepath.Join(t.TempDir(), "job.json")
	if err := job.Write(path); err != nil {
		t.Fatal(err)
	}
	again, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if again.PID != job.PID || again.Started != job.Started || !again.Alive() {
		t.Fatalf("read %+v; want %+v, still running", again, job)
	}
}

func TestAReusedPIDIsNotTakenForTheJob(t *testing.T) {
	job := startJob(t, "sleep", "30")
	other := *job
	other.Started++
	if other.Alive() {
		t.Fatal("a process with another start time counts as the job")
	}
}

func TestRegistryListsTheJobsOfAKindAndForgetsThem(t *testing.T) {
	registry := NewRegistry(filepath.Join(t.TempDir(), "jobs"))
	upload := startJob(t, "sleep", "30")
	upload.Kind, upload.Ref = "upload", "heat"
	recovery := startJob(t, "sleep", "30")
	recovery.Kind, recovery.Ref, recovery.Data = "recovery", "r1", []byte(`{"disc":"sr0"}`)
	for _, job := range []*Job{upload, recovery} {
		if err := registry.Save(job); err != nil {
			t.Fatal(err)
		}
	}
	jobs, err := registry.List("recovery")
	if err != nil || len(jobs) != 1 || jobs[0].Ref != "r1" {
		t.Fatalf("recovery jobs %+v, %v; want only r1", jobs, err)
	}
	var data struct{ Disc string }
	if err := json.Unmarshal(jobs[0].Data, &data); err != nil || data.Disc != "sr0" {
		t.Fatalf("data %s, %v; want its disc back", jobs[0].Data, err)
	}
	if err := registry.Remove("recovery", "r1"); err != nil {
		t.Fatal(err)
	}
	if err := registry.Remove("recovery", "r1"); err != nil {
		t.Fatalf("forgetting twice: %v", err)
	}
	if _, err := registry.Load("recovery", "r1"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("load after remove: %v; want not exist", err)
	}
}

func TestRegistryRefusesNamesThatAreNotFileNames(t *testing.T) {
	registry := NewRegistry(t.TempDir())
	if err := registry.Save(&Job{PID: 1, Kind: "upload", Ref: "../x"}); err == nil {
		t.Fatal("saved a job whose ref climbs out of the folder")
	}
}

func TestRegistryImportsAJobAnEarlierVersionSaved(t *testing.T) {
	dir := t.TempDir()
	job := startJob(t, "sleep", "30")
	old := filepath.Join(dir, "upload.json")
	if err := job.Write(old); err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry(filepath.Join(dir, "jobs"))
	if err := registry.Import(old, "upload", "current"); err != nil {
		t.Fatal(err)
	}
	got, err := registry.Load("upload", "current")
	if err != nil || got.PID != job.PID || !got.Alive() {
		t.Fatalf("imported %+v, %v; want the running job", got, err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("the old record is still there: %v", err)
	}
	if err := registry.Import(old, "upload", "current"); err != nil {
		t.Errorf("importing a missing record: %v", err)
	}
}
