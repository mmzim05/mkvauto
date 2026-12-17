package detach

import (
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
	if *again != *job || !again.Alive() {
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
