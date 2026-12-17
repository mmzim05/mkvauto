package encode

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"testing"

	"github.com/mmzim/mkvauto/internal/config"
)

func TestCommandPinsCores(t *testing.T) {
	item := &QueueItem{SourcePath: "in.mkv", DestPath: "out.mkv"}
	cfg := &config.Config{}
	cfg.HandBrake.BinaryPath = "HandBrakeCLI"
	store := config.NewStore(cfg)
	hb := NewLiveHandBrake(store)
	threads := func(n int, adaptive bool) {
		store.Update(func(c *config.Config) {
			c.HandBrake.Threads, c.HandBrake.Adaptive = n, adaptive
		})
	}

	if name, _ := hb.command(item, nil); name != "HandBrakeCLI" {
		t.Errorf("threads=0: ran %q, want HandBrakeCLI", name)
	}

	threads(1, false)
	name, args := hb.command(item, nil)
	if want := []string{"-c", "0", "HandBrakeCLI"}; name != "taskset" || !reflect.DeepEqual(args[:3], want) {
		t.Errorf("threads=1: %s %v, want taskset %v...", name, args, want)
	}

	// A limit of all cores or more pins nothing.
	threads(runtime.NumCPU()+10, false)
	if name, _ = hb.command(item, nil); name != "HandBrakeCLI" {
		t.Errorf("threads>NumCPU: ran %q, want HandBrakeCLI", name)
	}

	threads(0, true)
	name, args = hb.command(item, nil)
	line := append([]string{name}, args...)
	if !slices.Contains(line, "--idle") || line[len(line)-len(hb.buildArgs(store.Get(), item, nil))-1] != "HandBrakeCLI" {
		t.Errorf("adaptive: %v, want HandBrakeCLI under chrt --idle", line)
	}
}

// fakeEncoder writes a HandBrakeCLI stand-in that writes its -o file and
// exits with code.
func fakeEncoder(t *testing.T, code int) *HandBrake {
	t.Helper()
	script := fmt.Sprintf(`#!/bin/sh
while [ $# -gt 0 ]; do
  [ "$1" = "-o" ] && out="$2"
  shift
done
printf encoded > "$out"
exit %d
`, code)
	path := filepath.Join(t.TempDir(), "HandBrakeCLI")
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.HandBrake.BinaryPath = path
	return NewHandBrake(cfg)
}

func TestEncodeShowsOnlyFinishedEncodes(t *testing.T) {
	dir := t.TempDir()
	item := &QueueItem{ID: "a", SourcePath: filepath.Join(dir, "Heat - Raw.mkv"),
		DestPath: filepath.Join(dir, "Heat - Encoded.mkv")}
	partial := PartialPath(item.DestPath)
	if partial != filepath.Join(dir, ".Heat - Encoded.encoding.mkv") {
		t.Fatalf("partial path %s", partial)
	}

	err := fakeEncoder(t, 1).Encode(context.Background(), item, make(chan float64, 8), nil)
	if err == nil {
		t.Fatal("a failed encode reported success")
	}
	for _, path := range []string{item.DestPath, partial} {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("failed encode left %s", filepath.Base(path))
		}
	}

	if err := fakeEncoder(t, 0).Encode(context.Background(), item, make(chan float64, 8), nil); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(item.DestPath); err != nil || string(got) != "encoded" {
		t.Errorf("encode = %q, %v", got, err)
	}
	if _, err := os.Stat(partial); err == nil {
		t.Error("finished encode left its partial file")
	}
}
