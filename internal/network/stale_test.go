package network

import (
	"context"
	"errors"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakeGvfs stands in for gio and the FUSE folder: a mount is mounted or
// not, and while stale its folder reads fail with an input/output error.
type fakeGvfs struct {
	mounted, stale bool
	calls          []string
}

func (f *fakeGvfs) install(t *testing.T) {
	t.Helper()
	oldGio, oldProbe, oldMount := gio, probe, mountAddress
	t.Cleanup(func() { gio, probe, mountAddress = oldGio, oldProbe, oldMount })
	mountAddress = func(string, string, *Login) error {
		f.calls = append(f.calls, "mount")
		f.mounted, f.stale = true, false
		return nil
	}
	gio = func(_ context.Context, args ...string) ([]byte, error) {
		f.calls = append(f.calls, strings.Join(args[:2], " "))
		switch {
		case args[0] == "info" && f.mounted:
			return []byte("local path: /run/user/1000/gvfs/share\n"), nil
		case args[0] == "info":
			return nil, errors.New("not mounted")
		case args[0] == "mount" && args[1] == "--unmount":
			f.mounted, f.stale = false, false
			return nil, nil
		default:
			return nil, errors.New("unexpected gio call")
		}
	}
	probe = func(string) error {
		if f.stale {
			return &staleReadError{syscall.EIO}
		}
		return nil
	}
}

// staleReadError wraps an errno the way a failed read does.
type staleReadError struct{ Errno syscall.Errno }

func (e *staleReadError) Error() string { return "read: " + e.Errno.Error() }
func (e *staleReadError) Unwrap() error { return e.Errno }

func TestAStaleMountIsUnmountedAndMountedAgain(t *testing.T) {
	gvfs := &fakeGvfs{mounted: true, stale: true}
	gvfs.install(t)
	path, err := Resolve("smb://nas/movies")
	if err != nil || path != "/run/user/1000/gvfs/share" {
		t.Fatalf("Resolve = %q, %v", path, err)
	}
	if !gvfs.mounted || gvfs.stale {
		t.Fatal("the mount is still stale")
	}
	if got := strings.Join(gvfs.calls, ","); !strings.Contains(got, "mount --unmount") {
		t.Fatalf("gio calls = %s, want an unmount", got)
	}
}

func TestAHealthyMountIsLeftAlone(t *testing.T) {
	gvfs := &fakeGvfs{mounted: true}
	gvfs.install(t)
	if _, err := Resolve("smb://nas/movies"); err != nil {
		t.Fatal(err)
	}
	if len(gvfs.calls) != 1 {
		t.Fatalf("gio calls = %v, want only the lookup", gvfs.calls)
	}
}

func TestStaleKnowsTheErrorsOfADeadMount(t *testing.T) {
	if !Stale(&staleReadError{syscall.EIO}) || Stale(syscall.ENOENT) || Stale(nil) {
		t.Fatal("Stale told a dead mount from a missing folder wrongly")
	}
}

func TestAJobThatLostItsMountRunsAgainAfterMounting(t *testing.T) {
	gvfs := &fakeGvfs{mounted: true}
	gvfs.install(t)
	runs, told := 0, 0
	err := Remounting(context.Background(), "smb://nas/movies", 3, time.Millisecond,
		func(int, error) { told++ },
		func() error {
			runs++
			if runs == 1 {
				gvfs.stale = true // the connection drops during the first run
				return errors.New("read back: input/output error")
			}
			return nil
		})
	if err != nil || runs != 2 || told != 1 {
		t.Fatalf("err = %v, runs = %d, told = %d; want one more run", err, runs, told)
	}
}

func TestAJobFailingWithAHealthyMountIsNotRepeated(t *testing.T) {
	gvfs := &fakeGvfs{mounted: true}
	gvfs.install(t)
	runs := 0
	err := Remounting(context.Background(), "smb://nas/movies", 3, time.Millisecond,
		func(int, error) {}, func() error { runs++; return errors.New("disk full") })
	if err == nil || runs != 1 {
		t.Fatalf("err = %v, runs = %d; want one run and its error", err, runs)
	}
}

func TestRemountingGivesUpAfterTheTries(t *testing.T) {
	gvfs := &fakeGvfs{mounted: true, stale: true}
	gvfs.install(t)
	runs := 0
	err := Remounting(context.Background(), "smb://nas/movies", 2, time.Millisecond,
		func(int, error) {}, func() error {
			runs++
			gvfs.stale = true
			return errors.New("input/output error")
		})
	if err == nil || runs != 3 {
		t.Fatalf("err = %v, runs = %d; want 3 runs then the error", err, runs)
	}
}

func TestALocalFolderIsNeverRemounted(t *testing.T) {
	runs := 0
	err := Remounting(context.Background(), "/mnt/movies", 3, time.Millisecond,
		func(int, error) {}, func() error { runs++; return errors.New("failed") })
	if err == nil || runs != 1 {
		t.Fatalf("err = %v, runs = %d; want one run", err, runs)
	}
}
