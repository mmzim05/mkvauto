package makemkv

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"syscall"
)

type Client struct {
	binaryPath string

	// ripping holds the running rip per device, for pausing it.
	mu      sync.Mutex
	ripping map[string]*exec.Cmd
}

// NewClient runs the makemkvcon at binaryPath.
func NewClient(binaryPath string) *Client {
	return &Client{
		binaryPath: binaryPath,
		ripping:    map[string]*exec.Cmd{},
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
	cmd := c.ripping[device]
	c.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		return fmt.Errorf("nothing is ripping on %s", device)
	}
	return cmd.Process.Signal(sig)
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

// RipTitle rips a single title to the output directory
// Sends progress updates to the progressCh channel
func (c *Client) RipTitle(ctx context.Context, devicePath string, titleID int, outputDir string, progressCh chan<- float64, logCh chan<- string) error {
	cmd := exec.CommandContext(ctx, c.binaryPath, "--noscan", "-r", "--progress=-stdout", "mkv", "dev:"+devicePath, fmt.Sprintf("%d", titleID), outputDir)
	// Stop makemkvcon when mkvauto dies, so a crash or kill never leaves
	// it holding the drive.
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("failed to get stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("failed to get stderr pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start makemkvcon: %w", err)
	}
	defer c.track(devicePath, cmd)()

	var outcome ripOutcome
	var readers sync.WaitGroup
	readers.Add(2)
	go func() {
		defer readers.Done()
		forEachLine(ctx, stdout, func(line string) {
			outcome.observe(line)
			offer(logCh, line)
			if status, ok := ParseStatusMessage(line); ok {
				offer(logCh, "STATUS: "+status)
			}
			if current, total, max, ok := ParseProgress(line); ok {
				offer(progressCh, CalculatePercentage(current, total, max))
			}
		})
	}()
	// stderr is read too, so a full pipe never blocks makemkvcon.
	go func() {
		defer readers.Done()
		forEachLine(ctx, stderr, func(line string) { offer(logCh, line) })
	}()

	// All output must be read before Wait closes the pipes.
	readers.Wait()
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("makemkvcon mkv failed: %w", err)
	}
	if err := outcome.err(); err != nil {
		return err
	}
	offer(progressCh, 100.0)
	return nil
}

// track records cmd as the rip running on device; the function it returns
// forgets it. A paused rip that is cancelled must not stay stopped.
func (c *Client) track(device string, cmd *exec.Cmd) (done func()) {
	c.mu.Lock()
	c.ripping[device] = cmd
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		delete(c.ripping, device)
		c.mu.Unlock()
		cmd.Process.Signal(syscall.SIGCONT)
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
