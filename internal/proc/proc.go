// Package proc starts the heavy programs of an encode or a settings
// detection (HandBrakeCLI, ffmpeg, Tesseract, grav1synth) under the
// worker's limits: a core limit (taskset) and adaptive priority.
//
// Adaptive runs them as idle-priority work: SCHED_IDLE CPU scheduling
// (chrt --idle 0) and the idle I/O class (ionice -c 3). The kernel then
// gives them only CPU time and disk time no other program wants, so they
// step aside at once for whatever the user is doing and still use the
// whole machine when it is otherwise idle. Child processes and threads
// inherit both. Each tool execs the next in place, so the program keeps
// the PID it was started with.
package proc

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
)

// Limits are how a worker's programs run.
type Limits struct {
	// Cores pins them to the first Cores CPU cores; 0 leaves them all.
	Cores int
	// Adaptive runs them at idle CPU and I/O priority.
	Adaptive bool
}

type limitsKey struct{}

// WithLimits makes Command run programs under limits.
func WithLimits(ctx context.Context, limits Limits) context.Context {
	return context.WithValue(ctx, limitsKey{}, limits)
}

// FromContext returns the limits of ctx (none when it has none).
func FromContext(ctx context.Context) Limits {
	limits, _ := ctx.Value(limitsKey{}).(Limits)
	return limits
}

// Command is exec.CommandContext under the limits of ctx.
func Command(ctx context.Context, name string, args ...string) *exec.Cmd {
	name, args = Wrap(FromContext(ctx), name, args)
	return exec.CommandContext(ctx, name, args...)
}

// Wrap returns the program and arguments that run name with args under
// limits. A missing chrt or ionice (util-linux) leaves that part out.
func Wrap(limits Limits, name string, args []string) (string, []string) {
	line := append([]string{name}, args...)
	if limits.Cores > 0 && limits.Cores < runtime.NumCPU() {
		cpus := "0"
		if limits.Cores > 1 {
			cpus = fmt.Sprintf("0-%d", limits.Cores-1)
		}
		line = append([]string{"taskset", "-c", cpus}, line...)
	}
	if limits.Adaptive {
		if found("chrt") {
			line = append([]string{"chrt", "--idle", "0"}, line...)
		}
		if found("ionice") {
			line = append([]string{"ionice", "-c", "3"}, line...)
		}
	}
	return line[0], line[1:]
}

func found(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}
