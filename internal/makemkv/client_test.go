package makemkv

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	err := client.RipTitle(context.Background(), "/dev/sr0", 0, t.TempDir(),
		progress, logs)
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
	err := client.RipTitle(context.Background(), "/dev/sr0", 0, t.TempDir(),
		nil, nil)
	var unreadable *ReadError
	if !errors.As(err, &unreadable) || unreadable.Count != 77 {
		t.Fatalf("err %v; want a ReadError of 77", err)
	}
}

func TestRipThatExitsNonZeroFails(t *testing.T) {
	client := fakeMakemkvcon(t, nil, "1")
	err := client.RipTitle(context.Background(), "/dev/sr0", 0, t.TempDir(),
		nil, nil)
	if err == nil || !strings.Contains(err.Error(), "makemkvcon mkv failed") {
		t.Fatalf("err %v; want the failed exit", err)
	}
}

func TestRipIsNotListedOnceItEnds(t *testing.T) {
	client := fakeMakemkvcon(t, nil, "0")
	if err := client.RipTitle(context.Background(), "/dev/sr0", 0, t.TempDir(),
		nil, nil); err != nil {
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
