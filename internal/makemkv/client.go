package makemkv

import (
	"bufio"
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

	// Get stdout pipe to read status messages
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("failed to get stdout pipe: %w", err)
	}

	var outputLines []string
	var outputMu sync.Mutex

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("failed to start makemkvcon: %w", err)
	}

	// Read and parse output
	scanner := bufio.NewScanner(stdout)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 1024*1024)

	for scanner.Scan() {
		line := scanner.Text()

		// Store for parsing
		outputMu.Lock()
		outputLines = append(outputLines, line)
		outputMu.Unlock()

		// Check for status updates
		if status, ok := ParseStatusMessage(line); ok && statusCh != nil {
			select {
			case statusCh <- status:
			case <-ctx.Done():
				return nil, ctx.Err()
			default:
			}
		}

		// Check for progress updates
		if current, total, max, ok := ParseProgress(line); ok && progressCh != nil {
			pct := CalculatePercentage(current, total, max)
			select {
			case progressCh <- pct:
			case <-ctx.Done():
				return nil, ctx.Err()
			default:
			}
		}
	}

	if err := cmd.Wait(); err != nil {
		return nil, fmt.Errorf("makemkvcon info failed: %w", err)
	}

	outputMu.Lock()
	fullOutput := strings.Join(outputLines, "\n")
	outputMu.Unlock()

	result, err := ParseInfo(fullOutput)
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
	// makemkvcon -r --progress=-stdout mkv disc:0 titleID outputDir
	cmd := exec.CommandContext(ctx, c.binaryPath, "--noscan", "-r", "--progress=-stdout", "mkv", "dev:"+devicePath, fmt.Sprintf("%d", titleID), outputDir)
	// Stop makemkvcon when mkvauto dies, so a crash or kill never leaves
	// it holding the drive.
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}

	// Close stdin to prevent any prompts from blocking
	cmd.Stdin = nil

	// Get stdout pipe to read progress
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
	c.mu.Lock()
	c.ripping[devicePath] = cmd
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.ripping, devicePath)
		c.mu.Unlock()
		// A paused rip that is cancelled must not stay stopped.
		cmd.Process.Signal(syscall.SIGCONT)
	}()

	// Read progress from stdout
	var outcome ripOutcome
	outDone := make(chan struct{})
	go func() {
		defer close(outDone)
		scanner := bufio.NewScanner(stdout)
		// Increase buffer size for long lines
		buf := make([]byte, 0, 64*1024)
		scanner.Buffer(buf, 1024*1024)

		for scanner.Scan() {
			line := scanner.Text()
			outcome.observe(line)

			// Send to log channel
			if logCh != nil {
				select {
				case logCh <- line:
				case <-ctx.Done():
					return
				default:
				}
			}

			// Check for status updates
			if status, ok := ParseStatusMessage(line); ok && logCh != nil {
				select {
				case logCh <- "STATUS: " + status:
				case <-ctx.Done():
					return
				default:
				}
			}

			// Check for progress updates
			if current, total, max, ok := ParseProgress(line); ok {
				percentage := CalculatePercentage(current, total, max)
				select {
				case progressCh <- percentage:
				case <-ctx.Done():
					return
				default:
					// Don't block if channel is not being read
				}
			}
		}
	}()

	// Also read stderr to avoid blocking
	go func() {
		scanner := bufio.NewScanner(stderr)
		// Increase buffer size for long lines
		buf := make([]byte, 0, 64*1024)
		scanner.Buffer(buf, 1024*1024)

		for scanner.Scan() {
			line := scanner.Text()
			// Send stderr to log channel
			if logCh != nil {
				select {
				case logCh <- line:
				case <-ctx.Done():
					return
				default:
				}
			}
		}
	}()

	// All output must be read before Wait closes the pipe.
	<-outDone
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("makemkvcon mkv failed: %w", err)
	}
	if err := outcome.err(); err != nil {
		return err
	}

	// Send 100% when complete
	select {
	case progressCh <- 100.0:
	case <-ctx.Done():
	default:
	}

	return nil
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
