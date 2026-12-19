// Package detach runs a program in a session of its own, with its output
// in a log file and its exit code written to a file once it ends. Nothing
// ties it to mkvauto: an update restart leaves it running, and the next
// session reads its record and follows it. Uploads, recoveries and encodes
// all run this way.
package detach

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

// Job is a program started by Start, as recorded in its run file.
type Job struct {
	// PID leads the program's session; its process group is the job.
	PID int `json:"pid"`
	// Started is when PID started (clock ticks, /proc/PID/stat), so a
	// reused PID is never taken for the job.
	Started uint64 `json:"started"`
	Log     string `json:"log"`
	Exit    string `json:"exit"`
	// Kind and Ref name the job in a Registry: what it is ("encode",
	// "upload", "recovery") and whose it is (an item or movie id).
	Kind string `json:"kind,omitempty"`
	Ref  string `json:"ref,omitempty"`
	// Data is what the kind needs to follow the job after a restart.
	Data json.RawMessage `json:"data,omitempty"`
}

// runScript runs the program with its output in the log and writes its
// exit code once it ends.
const runScript = `"$@" >"$DETACH_LOG" 2>&1 </dev/null; echo $? >"$DETACH_EXIT"`

// Start starts name with args in a session of its own; its output goes to
// log and its exit code to exit (both removed first).
func Start(log, exit, name string, args ...string) (*Job, error) {
	return StartHolding(nil, log, exit, name, args...)
}

// StartHolding is Start with files the program inherits and keeps open
// for as long as it runs: a lock on a drive that must outlive this
// process. Nothing else is inherited.
func StartHolding(held []*os.File, log, exit, name string, args ...string) (*Job, error) {
	for _, path := range []string{log, exit} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	cmd := exec.Command("sh", append([]string{"-c", runScript, "mkvauto-job", name}, args...)...)
	cmd.Env = append(os.Environ(), "DETACH_LOG="+log, "DETACH_EXIT="+exit)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.ExtraFiles = held
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", name, err)
	}
	job := &Job{PID: cmd.Process.Pid, Log: log, Exit: exit}
	// The session leader is waited for here so it never lingers as a
	// zombie; its exit code is in the exit file.
	go cmd.Wait()
	started, err := procStart(job.PID)
	if err != nil {
		syscall.Kill(-job.PID, syscall.SIGKILL)
		return nil, err
	}
	job.Started = started
	return job, nil
}

// Read reads the job recorded at path.
func Read(path string) (*Job, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	job := &Job{}
	if err := json.Unmarshal(data, job); err != nil || job.PID <= 0 {
		return nil, fmt.Errorf("read %s: not a job record", path)
	}
	return job, nil
}

// Write records the job at path, through a temporary file.
func (job *Job) Write(path string) error {
	data, err := json.MarshalIndent(job, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Alive reports whether the job's session leader still runs (a zombie has
// ended).
func (job *Job) Alive() bool {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", job.PID))
	if err != nil {
		return false
	}
	state, start, ok := parseStat(data)
	return ok && state != 'Z' && state != 'X' && start == job.Started
}

// Signal sends sig to the job's whole process group, if it still runs.
func (job *Job) Signal(sig syscall.Signal) error {
	if !job.Alive() {
		return nil
	}
	if err := syscall.Kill(-job.PID, sig); err != nil &&
		!errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}

// Interrupt asks the job's whole process group to stop, as Ctrl-C does, so
// programs such as ddrescue save their state first.
func (job *Job) Interrupt() error { return job.Signal(syscall.SIGINT) }

// Kill ends the job's whole process group, if it still runs.
func (job *Job) Kill() error { return job.Signal(syscall.SIGKILL) }

// ExitCode is the code the ended job left; ok is false when it left none
// (it was killed, or still runs).
func (job *Job) ExitCode() (code int, ok bool) {
	data, err := os.ReadFile(job.Exit)
	if err != nil {
		return 0, false
	}
	code, err = strconv.Atoi(strings.TrimSpace(string(data)))
	return code, err == nil
}

// Result is how the ended job went: nil for exit code 0, else its exit
// code and the last line of its log, or "killed" when it left no code.
func (job *Job) Result() error {
	code, ok := job.ExitCode()
	if !ok {
		return errors.New("it was killed")
	}
	if code == 0 {
		return nil
	}
	return fmt.Errorf("exit status %d: %s", code, lastLine(job.Log))
}

// lastLine is the log's last non-empty line.
func lastLine(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	return lines[len(lines)-1]
}

// procStart reads when pid started.
func procStart(pid int) (uint64, error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, err
	}
	_, start, ok := parseStat(data)
	if !ok {
		return 0, fmt.Errorf("read /proc/%d/stat", pid)
	}
	return start, nil
}

// parseStat reads the state (field 3) and start time (field 22) of a
// /proc/PID/stat line; the command (field 2) may hold spaces and ")".
func parseStat(data []byte) (state byte, start uint64, ok bool) {
	end := bytes.LastIndexByte(data, ')')
	if end < 0 {
		return 0, 0, false
	}
	fields := strings.Fields(string(data[end+1:]))
	if len(fields) < 20 {
		return 0, 0, false
	}
	start, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil || len(fields[0]) == 0 {
		return 0, 0, false
	}
	return fields[0][0], start, true
}
