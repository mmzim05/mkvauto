package encode

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
	"time"

	"github.com/mmzim/mkvauto/internal/detach"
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
	// ErrKilled: HandBrakeCLI was killed (stopped or deleted by the user).
	ErrKilled = errors.New("HandBrakeCLI was killed")
)

const (
	// adoptLogTail is how much of a followed encode's log is read again.
	adoptLogTail = 64 << 10
	// adoptPoll is how often an adopted encode is checked for its end.
	adoptPoll = time.Second
	// tailPoll is how often the log is read for new output.
	tailPoll = 500 * time.Millisecond
)

// runJob is a running encode, as recorded in the job registry.
type runJob struct {
	ItemID string
	// PID leads the encode's session; its process group is the encode.
	PID int
	// Start is when PID started (clock ticks, /proc/PID/stat), so a
	// reused PID is never taken for the encode.
	Start     uint64
	Partial   string
	Log       string
	Exit      string
	TextFiles []string

	exited  chan struct{}
	adopted bool
}

// start starts name with args in a session of its own and records it.
func (hb *HandBrake) start(itemID, partial string, textFiles []string,
	name string, args []string) (*runJob, error) {
	job := &runJob{ItemID: itemID, Partial: partial, Log: partial + ".log",
		Exit: partial + ".exit", TextFiles: textFiles}
	started, err := detach.Start(job.Log, job.Exit, name, args...)
	if err != nil {
		return nil, fmt.Errorf("start HandBrakeCLI: %w", err)
	}
	job.PID, job.Start = started.PID, started.Started
	job.watch()
	if err := writeJob(hb.Jobs, job); err != nil {
		killErr := job.signal(syscall.SIGKILL)
		<-job.exited
		return nil, errors.Join(err, killErr, removeFiles(job.Log, job.Exit))
	}
	hb.pauseMu.Lock()
	hb.job, hb.paused = job, false
	hb.pauseMu.Unlock()
	return job, nil
}

// watch closes job.exited once the encode's session leader has ended.
func (job *runJob) watch() {
	job.exited = make(chan struct{})
	go func() {
		for job.alive() {
			time.Sleep(adoptPoll)
		}
		close(job.exited)
	}()
}

// encodeKind is the job registry kind of an encode; its ref is the item id.
const encodeKind = "encode"

// encodeData is what an encode's record holds besides the process.
type encodeData struct {
	Partial   string   `json:"partial"`
	TextFiles []string `json:"text_files,omitempty"`
}

// record is the encode as the job registry keeps it.
func (job *runJob) record() (*detach.Job, error) {
	data, err := json.Marshal(encodeData{Partial: job.Partial, TextFiles: job.TextFiles})
	if err != nil {
		return nil, err
	}
	d := job.detached()
	d.Kind, d.Ref, d.Data = encodeKind, job.ItemID, data
	return d, nil
}

// jobFromRecord is the encode a registry record describes, watched for
// its end.
func jobFromRecord(record *detach.Job) (*runJob, error) {
	var data encodeData
	if err := json.Unmarshal(record.Data, &data); err != nil {
		return nil, fmt.Errorf("read the encode record: %w", err)
	}
	job := &runJob{ItemID: record.Ref, PID: record.PID, Start: record.Started,
		Partial: data.Partial, Log: record.Log, Exit: record.Exit,
		TextFiles: data.TextFiles}
	job.watch()
	return job, nil
}

// readJob reads the recorded encode of the item; the job is watched for
// its end.
func readJob(jobs *detach.Registry, itemID string) (*runJob, bool) {
	if jobs == nil {
		return nil, false
	}
	record, err := jobs.Load(encodeKind, itemID)
	if err != nil {
		return nil, false
	}
	job, err := jobFromRecord(record)
	return job, err == nil
}

// RunningItem is the item whose encode is recorded, while that encode
// still runs or has ended unwatched; else "".
func RunningItem(jobs *detach.Registry) string {
	records, err := jobs.List(encodeKind)
	if err != nil {
		return ""
	}
	for _, record := range records {
		var data encodeData
		if json.Unmarshal(record.Data, &data) != nil {
			continue
		}
		job := runJob{ItemID: record.Ref, PID: record.PID, Start: record.Started,
			Log: record.Log, Exit: record.Exit}
		if job.adoptable() {
			return job.ItemID
		}
	}
	return ""
}

// writeJob records the encode in the registry (when there is one).
func writeJob(jobs *detach.Registry, job *runJob) error {
	if jobs == nil {
		return nil
	}
	record, err := job.record()
	if err != nil {
		return err
	}
	if err := jobs.Save(record); err != nil {
		return fmt.Errorf("record the encode: %w", err)
	}
	return nil
}

// ImportEncodeRun moves the record of an encode that a version before the
// job registry left running (the run file at oldPath) into the registry,
// so the new session can follow it. A missing file is not an error.
func ImportEncodeRun(jobs *detach.Registry, oldPath string) error {
	data, err := os.ReadFile(oldPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var old struct {
		ItemID    string   `json:"item_id"`
		PID       int      `json:"pid"`
		Start     uint64   `json:"start"`
		Partial   string   `json:"partial"`
		Log       string   `json:"log"`
		Exit      string   `json:"exit"`
		TextFiles []string `json:"text_files"`
	}
	if err := json.Unmarshal(data, &old); err != nil || old.PID <= 0 || old.ItemID == "" {
		return os.Remove(oldPath) // not a record of a running encode
	}
	job := &runJob{ItemID: old.ItemID, PID: old.PID, Start: old.Start,
		Partial: old.Partial, Log: old.Log, Exit: old.Exit, TextFiles: old.TextFiles}
	if err := writeJob(jobs, job); err != nil {
		return err
	}
	return os.Remove(oldPath)
}

// adoptable: the encode still runs, or it ended and left its exit code.
func (job *runJob) adoptable() bool {
	if job.alive() {
		return true
	}
	_, err := os.Stat(job.Exit)
	return err == nil
}

// detached is the job as the detach package knows it.
func (job *runJob) detached() *detach.Job {
	return &detach.Job{PID: job.PID, Started: job.Start, Log: job.Log,
		Exit: job.Exit}
}

// alive reports whether the encode's session leader still runs (a zombie
// has ended).
func (job *runJob) alive() bool { return job.detached().Alive() }

// signal sends sig to the encode's whole process group, if it still runs.
func (job *runJob) signal(sig syscall.Signal) error {
	return job.detached().Signal(sig)
}

// result is how the encode ended: its exit code, or killed when it left
// none.
func (job *runJob) result() error {
	code, ok := job.detached().ExitCode()
	if !ok {
		return ErrKilled
	}
	if code != 0 {
		return fmt.Errorf("HandBrakeCLI failed: exit status %d", code)
	}
	return nil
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
