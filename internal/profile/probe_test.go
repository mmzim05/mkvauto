package profile

import (
	"context"
	"runtime"
	"strings"
	"testing"

	"github.com/mmzim/mkvauto/internal/proc"
)

func TestCommandKeepsCoreLimit(t *testing.T) {
	ctx := context.Background()
	if got := command(ctx, "ffmpeg", "-i", "x").Args; got[0] != "ffmpeg" {
		t.Errorf("no limit: %q", got)
	}
	if runtime.NumCPU() < 2 {
		t.Skip("needs 2 cores")
	}
	got := command(proc.WithLimits(ctx, proc.Limits{Cores: 1}), "ffmpeg",
		"-i", "x").Args
	if strings.Join(got, " ") != "taskset -c 0 ffmpeg -i x" {
		t.Errorf("one core: %q", got)
	}
}

func TestFrameRateIsReadFromAFractionAndRounded(t *testing.T) {
	for rate, want := range map[string]float64{"24000/1001": 23.976, "25/1": 25, "30": 30, "0/0": 0} {
		if got := frameRate(rate); got != want {
			t.Errorf("frameRate(%q) = %v, want %v", rate, got, want)
		}
	}
}

func TestBitDepthComesFromTheRawSampleOrThePixelFormat(t *testing.T) {
	if bitDepth("yuv420p10le", "") != 10 || bitDepth("yuv420p", "") != 8 || bitDepth("yuv420p", "12") != 12 {
		t.Error("bit depth read wrongly")
	}
}
