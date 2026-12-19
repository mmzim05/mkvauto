package makemkv

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/mmzim/mkvauto/internal/detach"
)

type Client struct {
	binaryPath string

	// ripping holds the running rip per device, for pausing it.
	mu      sync.Mutex
	ripping map[string]*detach.Job
	// detached is set to leave the rips running past this session.
	detached atomic.Bool
}

// NewClient runs the makemkvcon at binaryPath.
func NewClient(binaryPath string) *Client {
	return &Client{
		binaryPath: binaryPath,
		ripping:    map[string]*detach.Job{},
	}
}

// PauseRip suspends the rip running on device (SIGSTOP).
func (c *Client) PauseRip(device string) error {
	return c.signalRip(device, syscall.SIGSTOP)
}

// ResumeRip continues a paused rip on device (SIGCONT).
func (c *Client) ResumeRip(device string) error {
	return c.signalRip(device, syscall.SIGCONT)
}

func (c *Client) signalRip(device string, sig syscall.Signal) error {
	c.mu.Lock()
	job := c.ripping[device]
	c.mu.Unlock()
	if job == nil {
		return fmt.Errorf("nothing is ripping on %s", device)
	}
	return job.Signal(sig)
}

// RippingDevices lists the devices with a rip running.
func (c *Client) RippingDevices() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	devices := []string{}
	for device := range c.ripping {
		devices = append(devices, device)
	}
	return devices
}

// ScanDisc scans the disc and returns information about titles.
// statusCh receives human-readable status messages.
// progressCh receives 0-100 percentage values (may be nil).
func (c *Client) ScanDisc(ctx context.Context, devicePath string, statusCh chan<- string, progressCh chan<- float64) (*ScanResult, error) {
	cmd := exec.CommandContext(ctx, c.binaryPath, "--noscan", "-r", "--progress=-stdout", "info", "dev:"+devicePath)
	// Stop makemkvcon when mkvauto dies, so a crash or kill never leaves
	// it holding the drive.
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("failed to get stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("failed to start makemkvcon: %w", err)
	}

	var outputLines []string
	forEachLine(ctx, stdout, func(line string) {
		outputLines = append(outputLines, line)
		if status, ok := ParseStatusMessage(line); ok {
			offer(statusCh, status)
		}
		if current, total, max, ok := ParseProgress(line); ok {
			offer(progressCh, CalculatePercentage(current, total, max))
		}
	})
	waitErr := cmd.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if waitErr != nil {
		return nil, fmt.Errorf("makemkvcon info failed: %w", waitErr)
	}

	result, err := ParseInfo(strings.Join(outputLines, "\n"))
	if err != nil {
		return nil, err
	}
	if len(result.Titles) == 0 {
		return nil, result.noTitlesError()
	}
	return result, nil
}

// ErrDetached says this session left the rip running (Detach): the next
// session follows it.
var ErrDetached = errors.New("the rip goes on after this session")

// ripPoll is how often a followed rip is checked for its end.
const ripPoll = 250 * time.Millisecond

// RipRequest names the title to rip and the files its run keeps. makemkvcon
// runs in a session of its own (internal/detach), so an update restart
// leaves it ripping: the request of the next session carries the job the
// first one recorded.
type RipRequest struct {
	Device    string
	Title     int
	OutputDir string
	// Log and Exit are where makemkvcon's output and exit code are kept.
	Log, Exit string
	// Job is a rip an earlier session left running; it is followed, not
	// started again.
	Job *detach.Job
	// Hold, when set, is a file (the drive's lock) the rip keeps open while
	// it runs, so the lock outlives this session.
	Hold *os.File
	// Started is told of the job once makemkvcon runs, to record it.
	Started func(*detach.Job) error
}

// RipTitle rips one title into req.OutputDir and returns when makemkvcon
// ends, with its progress on progressCh and its output on logCh (both may
// be nil). When ctx ends first the rip is killed, unless the session
// detached to restart for an update: then it keeps ripping and ErrDetached
// says so.
func (c *Client) RipTitle(ctx context.Context, req RipRequest,
	progressCh chan<- float64, logCh chan<- string) error {
	job := req.Job
	if job == nil {
		var err error
		if job, err = c.startRip(req); err != nil {
			return err
		}
	}
	defer c.track(req.Device, job)()
	return c.follow(ctx, job, progressCh, logCh)
}

// startRip starts makemkvcon on the title and reports the job.
func (c *Client) startRip(req RipRequest) (*detach.Job, error) {
	var held []*os.File
	if req.Hold != nil {
		held = []*os.File{req.Hold}
	}
	job, err := detach.StartHolding(held, req.Log, req.Exit, c.binaryPath, "--noscan", "-r",
		"--progress=-stdout", "mkv", "dev:"+req.Device,
		fmt.Sprintf("%d", req.Title), req.OutputDir)
	if err != nil {
		return nil, fmt.Errorf("failed to start makemkvcon: %w", err)
	}
	if req.Started != nil {
		if err := req.Started(job); err != nil {
			job.Kill()
			return nil, fmt.Errorf("record the rip: %w", err)
		}
	}
	return job, nil
}

// follow shows the job's output until it ends, then reports how it went.
func (c *Client) follow(ctx context.Context, job *detach.Job,
	progressCh chan<- float64, logCh chan<- string) error {
	var outcome ripOutcome
	stopReading := readRipLog(job.Log, &outcome, progressCh, logCh)
	exited := make(chan struct{})
	go func() {
		for job.Alive() {
			time.Sleep(ripPoll)
		}
		close(exited)
	}()
	select {
	case <-exited:
	case <-ctx.Done():
		if c.detached.Load() {
			stopReading()
			return ErrDetached
		}
		job.Kill()
		<-exited
	}
	stopReading()
	result := job.Result()
	removeRunFiles(job)
	if err := ctx.Err(); err != nil {
		return err
	}
	if result != nil {
		return fmt.Errorf("makemkvcon mkv failed: %w", result)
	}
	if err := outcome.err(); err != nil {
		return err
	}
	offer(progressCh, 100.0)
	return nil
}

// removeRunFiles deletes the output and exit code of an ended rip.
func removeRunFiles(job *detach.Job) {
	for _, path := range []string{job.Log, job.Exit} {
		os.Remove(path)
	}
}

// readRipLog reads makemkvcon's log from its start: every line goes to the
// outcome, the log channel and the progress channel. The function it
// returns stops it once the lines written so far are read.
func readRipLog(path string, outcome *ripOutcome, progressCh chan<- float64,
	logCh chan<- string) (stop func()) {
	lines := make(chan string, 64)
	stopTail := make(chan struct{})
	tailDone := make(chan struct{})
	go func() {
		defer close(tailDone)
		detach.Tail(path, 0, lines, stopTail)
	}()
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		for line := range lines {
			outcome.observe(line)
			offer(logCh, line)
			if status, ok := ParseStatusMessage(line); ok {
				offer(logCh, "STATUS: "+status)
			}
			if current, total, max, ok := ParseProgress(line); ok {
				offer(progressCh, CalculatePercentage(current, total, max))
			}
		}
	}()
	return func() {
		close(stopTail)
		<-tailDone
		close(lines)
		<-readDone
	}
}

// track records job as the rip running on device; the function it returns
// forgets it. A paused rip that is cancelled must not stay stopped.
func (c *Client) track(device string, job *detach.Job) (done func()) {
	c.mu.Lock()
	c.ripping[device] = job
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		delete(c.ripping, device)
		c.mu.Unlock()
		job.Signal(syscall.SIGCONT)
	}
}

// Detach leaves the running rips going when this session ends (an update
// restart): RipTitle returns ErrDetached instead of killing them.
func (c *Client) Detach() {
	c.detached.Store(true)
}

// Shutdown kills the rips still running, as quitting the app must, unless
// the session detached.
func (c *Client) Shutdown() {
	if c.detached.Load() {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, job := range c.ripping {
		job.Kill()
	}
}

// CheckVersion checks if makemkvcon is available
func (c *Client) CheckVersion() (string, error) {
	cmd := exec.Command(c.binaryPath, "--version")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("makemkvcon not found or not working: %w", err)
	}

	version := strings.TrimSpace(string(output))
	return version, nil
}
