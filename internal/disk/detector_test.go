package disk

import (
	"context"
	"sync"
	"testing"
	"time"
)

// TestDetectorFiresOncePerInsertion feeds drive states and checks that only
// a real removal (no disc / tray open) re-arms detection: "not ready" blips
// and read errors while MakeMKV uses the drive must not rescan the disc.
func TestDetectorFiresOncePerInsertion(t *testing.T) {
	states := []int{
		CDS_DISC_OK, CDS_DISC_OK, // disc present at startup: one scan
		CDS_DRIVE_NOT_READY, CDS_DISC_OK, CDS_NO_INFO, CDS_DISC_OK, // blips
		-1, CDS_DISC_OK, // read error
		CDS_TRAY_OPEN, CDS_DISC_OK, CDS_DISC_OK, // disc swapped: one scan
	}
	var mu sync.Mutex
	next := 0
	d := &Detector{devicePath: "/dev/srX", pollInterval: time.Millisecond}
	d.status = func() (int, error) {
		mu.Lock()
		defer mu.Unlock()
		if next >= len(states) {
			return CDS_DISC_OK, nil
		}
		s := states[next]
		next++
		if s < 0 {
			return 0, context.DeadlineExceeded
		}
		return s, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	detections, removals := 0, 0
	for event := range d.Start(ctx) {
		if event.Removed {
			removals++
		} else {
			detections++
		}
	}
	if detections != 2 {
		t.Fatalf("got %d detections, want 2 (startup + after tray open)", detections)
	}
	if removals != 1 {
		t.Fatalf("got %d removals, want 1 (the tray opening)", removals)
	}
}

func TestNoDrivesSwitchHidesDrives(t *testing.T) {
	t.Setenv("MKVAUTO_NO_DRIVES", "1")
	if got := Drives(); len(got) != 0 {
		t.Fatalf("Drives() = %v with MKVAUTO_NO_DRIVES=1, want none", got)
	}
}
