package encode

import (
	"reflect"
	"runtime"
	"strconv"
	"testing"

	"github.com/mmzim/mkvauto/internal/config"
)

func TestCommandPinsCores(t *testing.T) {
	item := &QueueItem{SourcePath: "in.mkv", DestPath: "out.mkv"}
	cfg := &config.Config{}
	cfg.HandBrake.BinaryPath = "HandBrakeCLI"
	hb := NewHandBrake(cfg)

	if name, _ := hb.command(item); name != "HandBrakeCLI" {
		t.Errorf("threads=0: ran %q, want HandBrakeCLI", name)
	}

	cfg.HandBrake.Threads = 1
	name, args := hb.command(item)
	if want := []string{"-c", "0", "HandBrakeCLI"}; name != "taskset" || !reflect.DeepEqual(args[:3], want) {
		t.Errorf("threads=1: %s %v, want taskset %v...", name, args, want)
	}

	cfg.HandBrake.Threads = runtime.NumCPU() + 10
	name, args = hb.command(item)
	if want := []string{"-c", "0-" + strconv.Itoa(runtime.NumCPU()-1)}; name != "taskset" || !reflect.DeepEqual(args[:2], want) {
		t.Errorf("threads>NumCPU: %s %v, want taskset %v...", name, args, want)
	}
}
