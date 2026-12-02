package encode

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// An encode runs HandBrakeCLI under a small sh in a session of its own,
// with its output in a log file and its exit code written to a file once
// it ends. Nothing ties it to mkvauto: an update restart leaves it
// encoding, the next session reads the run file and follows it (Adopt),
// and its output and exit code are there even when no session watched
// it end. Quitting mkvauto still kills it (follow).

var (
	// ErrNotRunning: no encode of the item was left running.
	ErrNotRunning = errors.New("no encode left running for this item")
	// ErrDetached: this session ended and left the encode running.
	ErrDetached = errors.New("the encode goes on after this session")
)

const (
	// adoptLogTail is how much of a followed encode's log is read again.
	adoptLogTail = 64 << 10
	// adoptPoll is how often an adopted encode is checked for its end.
	adoptPoll = time.Second
	// tailPoll is how often the log is read for new output.
	tailPoll = 500 * time.Millisecond
)

// runJob is a running encode, as recorded in the run file.
type runJob struct {
	ItemID string `json:"item_id"`
	// PID leads the encode's session; its process group is the encode.
	PID int `json:"pid"`
	// Start is when PID started (clock ticks, /proc/PID/stat), so a
	// reused PID is never taken for the encode.
	Start     uint64   `json:"start"`
	Partial   string   `json:"partial"`
	Log       string   `json:"log"`
	Exit      string   `json:"exit"`
	TextFiles []string `json:"text_files,omitempty"`

	exited  chan struct{}
	adopted bool
}

// runScript runs the encoder with its output in the log and writes its
// exit code once it ends.
const runScript = `"$@" >"$MKVAUTO_LOG" 2>&1 </dev/null; echo $? >"$MKVAUTO_EXIT"`

// start starts name with args in a session of its own and records it.
func (hb *HandBrake) start(itemID, partial string, textFiles []string,
	name string, args []string) (*runJob, error) {
	job := &runJob{ItemID: itemID, Partial: partial, Log: partial + ".log",
		Exit: partial + ".exit", TextFiles: textFiles}
	if err := removeFiles(job.Log, job.Exit); err != nil {
		return nil, err
	}
	cmd := exec.Command("sh", append([]string{"-c", runScript,
		"mkvauto-encode", name}, args...)...)
	cmd.Env = append(os.Environ(), "MKVAUTO_LOG="+job.Log,
		"MKVAUTO_EXIT="+job.Exit)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start HandBrakeCLI: %w", err)
	}
	job.PID = cmd.Process.Pid
	job.exited = make(chan struct{})
	go func() {
		cmd.Wait() // the exit code is in job.Exit
		close(job.exited)
	}()
	start, err := procStart(job.PID)
	if err == nil {
		job.Start = start
		err = writeJob(hb.RunFile, job)
	}
	if err != nil {
		job.signal(syscall.SIGKILL)
		<-job.exited
		return nil, errors.Join(err, removeFiles(job.Log, job.Exit))
	}
	hb.pauseMu.Lock()
	hb.job, hb.paused = job, false
	hb.pauseMu.Unlock()
	return job, nil
}

// readJob reads the run file; the job it records is watched for its end.
func readJob(path string) (*runJob, bool) {
	if path == "" {
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	job := &runJob{}
	if err := json.Unmarshal(data, job); err != nil || job.PID <= 0 {
		return nil, false
	}
	job.exited = make(chan struct{})
	go func() {
		for job.alive() {
			time.Sleep(adoptPoll)
		}
		close(job.exited)
	}()
	return job, true
}

// RunningItem is the item whose encode runFile records, while that encode
// still runs or has ended unwatched; else "".
func RunningItem(runFile string) string {
	data, err := os.ReadFile(runFile)
	if err != nil {
		return ""
	}
	var job runJob
	if json.Unmarshal(data, &job) != nil || !job.adoptable() {
		return ""
	}
	return job.ItemID
}

func writeJob(path string, job *runJob) error {
	if path == "" {
		return nil
	}
	data, err := json.MarshalIndent(job, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("record the encode: %w", err)
	}
	return os.Rename(tmp, path)
}

// adoptable: the encode still runs, or it ended and left its exit code.
func (job *runJob) adoptable() bool {
	if job.alive() {
		return true
	}
	_, err := os.Stat(job.Exit)
	return err == nil
}

// alive reports whether the encode's session leader still runs (a zombie
// has ended).
func (job *runJob) alive() bool {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", job.PID))
	if err != nil {
		return false
	}
	state, start, ok := parseStat(data)
	return ok && state != 'Z' && state != 'X' && start == job.Start
}

// signal sends sig to the encode's whole process group, if it still runs.
func (job *runJob) signal(sig syscall.Signal) error {
	if !job.alive() {
		return nil
	}
	if err := syscall.Kill(-job.PID, sig); err != nil &&
		!errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}

// result is how the encode ended: its exit code, or killed when it left
// none.
func (job *runJob) result() error {
	data, err := os.ReadFile(job.Exit)
	if err != nil {
		return errors.New("HandBrakeCLI was killed")
	}
	code, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return errors.New("HandBrakeCLI was killed")
	}
	if code != 0 {
		return fmt.Errorf("HandBrakeCLI failed: exit status %d", code)
	}
	return nil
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

// tailLog sends the lines of the log at path from offset on (split at
// carriage returns too, as HandBrake redraws its progress) until stop is
// closed; then it reads what is left and returns.
func tailLog(path string, offset int64, lines chan<- string, stop <-chan struct{}) {
	var file *os.File
	defer func() {
		if file != nil {
			file.Close()
		}
	}()
	var line []byte
	buf := make([]byte, 32<<10)
	for {
		stopping := false
		select {
		case <-stop:
			stopping = true
		default:
		}
		if file == nil {
			if f, err := os.Open(path); err == nil {
				if _, err := f.Seek(offset, io.SeekStart); err == nil {
					file = f
				} else {
					f.Close()
				}
			}
		}
		for file != nil {
			n, err := file.Read(buf)
			for _, b := range buf[:n] {
				if b == '\n' || b == '\r' {
					if len(line) > 0 {
						lines <- string(line)
						line = line[:0]
					}
					continue
				}
				line = append(line, b)
			}
			if err != nil || n == 0 {
				break
			}
		}
		if stopping {
			if len(line) > 0 {
				lines <- string(line)
			}
			return
		}
		select {
		case <-stop:
		case <-time.After(tailPoll):
		}
	}
}

// RunFile is where the running encode of the queue kept at statePath is
// recorded.
func RunFile(statePath string) string {
	return filepath.Join(filepath.Dir(statePath), "encoding.json")
}
