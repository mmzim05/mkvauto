package makemkv

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mmzim/mkvauto/internal/detach"
)

// fakeMakemkvcon is a shell script that stands in for makemkvcon and
// prints the given output lines, then exits with code.
func fakeMakemkvcon(t *testing.T, output []string, code string) *Client {
	t.Helper()
	script := "#!/bin/sh\ncat <<'EOF'\n" + strings.Join(output, "\n") +
		"\nEOF\necho 'stderr line' >&2\nexit " + code + "\n"
	path := filepath.Join(t.TempDir(), "makemkvcon")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return NewClient(path)
}

// ripRequest is a request whose run files are in a folder of its own.
func ripRequest(t *testing.T) RipRequest {
	t.Helper()
	dir := t.TempDir()
	return RipRequest{Device: "/dev/sr0", OutputDir: dir,
		Log: filepath.Join(dir, "rip.log"), Exit: filepath.Join(dir, "rip.exit")}
}

// slowMakemkvcon stands in for a makemkvcon that prints progress until the
// file "go" appears next to it, then ends with code 0.
func slowMakemkvcon(t *testing.T) (*Client, string) {
	t.Helper()
	dir := t.TempDir()
	release := filepath.Join(dir, "go")
	script := "#!/bin/sh\nwhile [ ! -e " + release +
		" ]; do echo 'PRGV:50,100,100'; sleep 0.1; done\necho 'PRGV:100,100,100'\n"
	path := filepath.Join(dir, "makemkvcon")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return NewClient(path), release
}

// drain collects what is sent on ch until it is closed.
func drain[T any](ch <-chan T) []T {
	var got []T
	for value := range ch {
		got = append(got, value)
	}
	return got
}

func TestRipReportsProgressAndEndsAtOneHundred(t *testing.T) {
	client := fakeMakemkvcon(t, []string{"PRGV:50,100,100", "PRGV:100,100,100"}, "0")
	progress := make(chan float64, 10)
	logs := make(chan string, 20)
	err := client.RipTitle(context.Background(), ripRequest(t), progress, logs)
	close(progress)
	close(logs)
	if err != nil {
		t.Fatal(err)
	}
	got := drain(progress)
	if len(got) == 0 || got[len(got)-1] != 100 {
		t.Fatalf("progress %v; want it to end at 100", got)
	}
	if lines := strings.Join(drain(logs), "\n"); !strings.Contains(lines, "stderr line") {
		t.Errorf("log %q; want the program's stderr too", lines)
	}
}

func TestRipFailedWithReadErrorsSaysSo(t *testing.T) {
	client := fakeMakemkvcon(t, []string{
		`MSG:2023,131072,3,"Encountered 77 errors of type 'Read Error' - see x","","77","Read Error","x"`,
		`MSG:5004,128,2,"0 titles saved, 1 failed","%1 titles saved, %2 failed","0","1"`,
	}, "0")
	err := client.RipTitle(context.Background(), ripRequest(t), nil, nil)
	var unreadable *ReadError
	if !errors.As(err, &unreadable) || unreadable.Count != 77 {
		t.Fatalf("err %v; want a ReadError of 77", err)
	}
}

func TestRipThatExitsNonZeroFails(t *testing.T) {
	client := fakeMakemkvcon(t, nil, "1")
	err := client.RipTitle(context.Background(), ripRequest(t), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "makemkvcon mkv failed") {
		t.Fatalf("err %v; want the failed exit", err)
	}
}

func TestRipIsNotListedOnceItEnds(t *testing.T) {
	client := fakeMakemkvcon(t, nil, "0")
	if err := client.RipTitle(context.Background(), ripRequest(t), nil, nil); err != nil {
		t.Fatal(err)
	}
	if devices := client.RippingDevices(); len(devices) != 0 {
		t.Fatalf("still ripping %v", devices)
	}
}

func TestScanStopsWhenCancelled(t *testing.T) {
	client := fakeMakemkvcon(t, []string{"PRGV:1,2,3"}, "0")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.ScanDisc(ctx, "/dev/sr0", nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v; want cancelled", err)
	}
}

func TestACancelledRipEndsMakemkvcon(t *testing.T) {
	client, _ := slowMakemkvcon(t)
	var job *detach.Job
	req := ripRequest(t)
	req.Started = func(started *detach.Job) error { job = started; return nil }
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(300 * time.Millisecond); cancel() }()
	if err := client.RipTitle(ctx, req, nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v; want cancelled", err)
	}
	if job == nil || job.Alive() {
		t.Fatal("makemkvcon still runs after the rip was cancelled")
	}
}

func TestARipLeftRunningByARestartIsFollowedToItsEnd(t *testing.T) {
	client, release := slowMakemkvcon(t)
	var job *detach.Job
	req := ripRequest(t)
	req.Started = func(started *detach.Job) error { job = started; return nil }
	ctx, quit := context.WithCancel(context.Background())
	go func() { time.Sleep(300 * time.Millisecond); client.Detach(); quit() }()
	if err := client.RipTitle(ctx, req, nil, nil); !errors.Is(err, ErrDetached) {
		t.Fatalf("err %v; want the rip detached", err)
	}
	if !job.Alive() {
		t.Fatal("the detached rip stopped with the session")
	}

	// The next session follows the recorded job, from the start of its log.
	next := NewClient("unused")
	progress := make(chan float64, 1000)
	req.Job = job
	go func() { time.Sleep(300 * time.Millisecond); os.WriteFile(release, nil, 0o644) }()
	if err := next.RipTitle(context.Background(), req, progress, nil); err != nil {
		t.Fatal(err)
	}
	close(progress)
	got := drain(progress)
	if len(got) < 2 || got[len(got)-1] != 100 {
		t.Fatalf("progress %v; want what both sessions saw, ending at 100", got)
	}
	if _, err := os.Stat(req.Log); err == nil {
		t.Error("the ended rip left its log behind")
	}
}

func TestQuittingKillsARipUnlessTheSessionDetached(t *testing.T) {
	client, _ := slowMakemkvcon(t)
	var job *detach.Job
	req := ripRequest(t)
	req.Started = func(started *detach.Job) error { job = started; return nil }
	ctx, quit := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- client.RipTitle(ctx, req, nil, nil) }()
	time.Sleep(300 * time.Millisecond)
	client.Shutdown()
	quit()
	<-done
	if job.Alive() {
		t.Fatal("quitting left makemkvcon running")
	}
}
