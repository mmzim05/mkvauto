package encode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/detach"
)

// slowEncoder writes a HandBrakeCLI stand-in that prints progress until
// the file go appears, then writes its -o file.
func slowEncoder(t *testing.T, dir string) *config.Config {
	t.Helper()
	script := `#!/bin/sh
while [ $# -gt 0 ]; do
  [ "$1" = "-o" ] && out="$2"
  shift
done
n=0
while [ ! -e "` + filepath.Join(dir, "go") + `" ]; do
  n=$((n+1))
  printf '\rEncoding: task 1 of 1, %d.00 %%' $n
  sleep 0.1
done
printf encoded > "$out"
`
	path := filepath.Join(dir, "HandBrakeCLI")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.HandBrake.BinaryPath = path
	return cfg
}

// An update restart detaches the session: the encode keeps running, the
// next session's queue keeps the item encoding, and Adopt follows it to
// the finished file.
func TestEncodeSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	cfg := slowEncoder(t, dir)
	queuePath := filepath.Join(dir, "queue.json")
	q := NewQueue(queuePath)
	item := &QueueItem{ID: "a", Status: StatusQueued,
		SourcePath: filepath.Join(dir, "Heat - Raw.mkv"),
		DestPath:   filepath.Join(dir, "Heat - Encoded.mkv")}
	q.Add(item)
	q.GetNext()

	old := NewHandBrake(cfg)
	old.Jobs = q.Jobs()
	ctx, cancel := context.WithCancel(context.Background())
	progress := make(chan float64, 64)
	done := make(chan error, 1)
	go func() { done <- old.Encode(ctx, item, progress, nil) }()
	select {
	case <-progress:
	case <-time.After(5 * time.Second):
		t.Fatal("no progress from the encoder")
	}
	old.Detach()
	cancel()
	if err := <-done; !errors.Is(err, ErrDetached) {
		t.Fatalf("Encode after detach = %v, want ErrDetached", err)
	}
	job, ok := readJob(q.Jobs(), item.ID)
	if !ok || !job.alive() {
		t.Fatal("the encode stopped with the session")
	}

	// The next session.
	next := NewQueue(queuePath)
	if err := next.LoadState(); err != nil {
		t.Fatal(err)
	}
	current := next.GetCurrent()
	if current == nil || current.ID != "a" {
		t.Fatalf("running encode after restart = %+v, want item a", current)
	}
	hb := NewHandBrake(cfg)
	hb.Jobs = next.Jobs()
	adopted := make(chan error, 1)
	progress = make(chan float64, 64)
	go func() {
		adopted <- hb.Adopt(context.Background(), current, progress, nil)
	}()
	select {
	case <-progress:
	case <-time.After(5 * time.Second):
		t.Fatal("no progress from the adopted encode")
	}
	if err := os.WriteFile(filepath.Join(dir, "go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-adopted:
		if err != nil {
			t.Fatalf("Adopt = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the adopted encode never ended")
	}
	data, err := os.ReadFile(item.DestPath)
	if err != nil || string(data) != "encoded" {
		t.Fatalf("encode = %q, %v", data, err)
	}
	for _, leftover := range []string{job.Log, job.Exit, job.Partial} {
		if _, err := os.Stat(leftover); !os.IsNotExist(err) {
			t.Errorf("%s left behind", leftover)
		}
	}
	if _, err := hb.Jobs.Load(JobKind, "a"); !os.IsNotExist(err) {
		t.Errorf("the finished encode is still in the job registry: %v", err)
	}
}

// An encode a version before the job registry left running (its run file
// is encoding.json) is found by the next start and followed.
func TestEncodeLeftByAnOlderVersionIsFound(t *testing.T) {
	dir := t.TempDir()
	cfg := slowEncoder(t, dir)
	queuePath := filepath.Join(dir, "queue.json")
	q := NewQueue(queuePath)
	item := &QueueItem{ID: "a", Status: StatusQueued,
		DestPath: filepath.Join(dir, "Heat - Encoded.mkv")}
	q.Add(item)
	q.GetNext()
	hb := NewHandBrake(cfg)
	hb.Jobs = q.Jobs()
	ctx, cancel := context.WithCancel(context.Background())
	progress := make(chan float64, 64)
	go hb.Encode(ctx, item, progress, nil)
	<-progress
	job, ok := readJob(q.Jobs(), "a")
	if !ok {
		t.Fatal("encode not recorded")
	}
	t.Cleanup(func() { cancel(); job.signal(syscall.SIGKILL) })
	// Rewrite its record the way the older version wrote the run file.
	old := fmt.Sprintf(`{"item_id":"a","pid":%d,"start":%d,"partial":%q,"log":%q,"exit":%q}`,
		job.PID, job.Start, job.Partial, job.Log, job.Exit)
	if err := q.Jobs().Remove(JobKind, "a"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "encoding.json"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}

	next := NewQueue(queuePath)
	if err := next.LoadState(); err != nil {
		t.Fatal(err)
	}
	if got := RunningItem(next.Jobs()); got != "a" {
		t.Fatalf("running item %q after the import; want a", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "encoding.json")); !os.IsNotExist(err) {
		t.Errorf("the old run file is still there: %v", err)
	}
}

// Quitting (no detach) kills the encode, and the next session starts it
// over.
func TestQuitKillsEncode(t *testing.T) {
	dir := t.TempDir()
	cfg := slowEncoder(t, dir)
	q := NewQueue(filepath.Join(dir, "queue.json"))
	item := &QueueItem{ID: "a", Status: StatusQueued,
		DestPath: filepath.Join(dir, "Heat - Encoded.mkv")}
	q.Add(item)
	q.GetNext()
	hb := NewHandBrake(cfg)
	hb.Jobs = q.Jobs()
	ctx, cancel := context.WithCancel(context.Background())
	progress := make(chan float64, 64)
	done := make(chan error, 1)
	go func() { done <- hb.Encode(ctx, item, progress, nil) }()
	<-progress
	job, ok := readJob(hb.Jobs, item.ID)
	if !ok {
		t.Fatal("encode not recorded")
	}
	cancel()
	if err := <-done; err == nil || !strings.Contains(err.Error(), "killed") {
		t.Fatalf("Encode after quit = %v, want killed", err)
	}
	if job.alive() {
		job.signal(syscall.SIGKILL)
		t.Fatal("the encode outlived a quit")
	}
	if RunningItem(q.Jobs()) != "" {
		t.Fatal("a killed encode is still recorded")
	}
}

// Pause stops the whole encode (the encoder under its sh) and Resume
// continues it.
func TestPauseStopsTheEncoder(t *testing.T) {
	dir := t.TempDir()
	hb := NewHandBrake(slowEncoder(t, dir))
	item := &QueueItem{ID: "a", DestPath: filepath.Join(dir, "Heat - Encoded.mkv")}
	progress := make(chan float64, 256)
	done := make(chan error, 1)
	go func() { done <- hb.Encode(context.Background(), item, progress, nil) }()
	<-progress
	if err := hb.Pause(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * detach.TailPoll)
	for len(progress) > 0 {
		<-progress
	}
	time.Sleep(3 * detach.TailPoll)
	if len(progress) > 0 {
		t.Fatal("progress while paused")
	}
	if err := hb.Resume(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-progress:
	case <-time.After(5 * time.Second):
		t.Fatal("no progress after resume")
	}
	if err := os.WriteFile(filepath.Join(dir, "go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
