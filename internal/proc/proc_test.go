package proc

import (
	"context"
	"os/exec"
	"strings"
	"testing"
)

func TestWrap(t *testing.T) {
	name, args := Wrap(Limits{}, "HandBrakeCLI", []string{"-i", "in.mkv"})
	if got := name + " " + strings.Join(args, " "); got != "HandBrakeCLI -i in.mkv" {
		t.Errorf("no limits = %q", got)
	}
	name, args = Wrap(Limits{Cores: 1}, "ffmpeg", nil)
	if got := name + " " + strings.Join(args, " "); got != "taskset -c 0 ffmpeg" {
		t.Errorf("one core = %q", got)
	}
}

// An adaptive program runs at idle CPU and I/O priority, and so do its
// children.
func TestAdaptiveRunsIdle(t *testing.T) {
	for _, tool := range []string{"chrt", "ionice"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	ctx := WithLimits(context.Background(), Limits{Adaptive: true})
	out, err := Command(ctx, "sh", "-c", "chrt -p $$; ionice -p $$").Output()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "SCHED_IDLE") ||
		!strings.Contains(string(out), "idle") {
		t.Fatalf("priority = %q", out)
	}
	out, err = Command(context.Background(), "sh", "-c", "chrt -p $$").Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "SCHED_IDLE") {
		t.Fatalf("not adaptive, yet %q", out)
	}
}
