package rescue

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/mmzim/mkvauto/internal/proc"
)

// Runner starts an external program (ddrescue, 7z, makemkvcon, ffmpeg,
// ffprobe) and returns what it printed. Tests stand in for the programs
// that need a disc.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// stopWait is how long a program gets to save its state after it is told
// to stop (ddrescue writes its map file then).
const stopWait = 30 * time.Second

// ExecRunner runs the programs for real, under the limits in the context
// (see internal/proc). A cancelled context interrupts the program rather
// than killing it.
type ExecRunner struct{}

// Run starts name with args and waits for it.
func (ExecRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := proc.Command(ctx, name, args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = stopWait
	out, err := cmd.CombinedOutput()
	if err != nil {
		return out, fmt.Errorf("%s: %w", name, err)
	}
	return out, nil
}

// tolerate returns nil when err is a program's exit code up to max, which
// the program uses for "finished, with problems" (ddrescue 1: some of the
// disc could not be read; 7z 1: warnings).
func tolerate(err error, max int) error {
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() >= 1 && exit.ExitCode() <= max {
		return nil
	}
	return err
}
