package disk

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// inTempLocks keeps the lock files of a test in its own folder.
func inTempLocks(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	old := lockDir
	lockDir = func() string { return dir }
	t.Cleanup(func() { lockDir = old })
}

func TestASecondProgramCannotTakeADrivesLock(t *testing.T) {
	inTempLocks(t)
	first, err := LockDrive("/dev/sr7")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LockDrive("/dev/sr7"); !errors.Is(err, ErrDriveBusy) {
		t.Fatalf("second lock: %v; want the drive busy", err)
	}
	other, err := LockDrive("/dev/sr8")
	if err != nil {
		t.Fatalf("another drive's lock was refused: %v", err)
	}
	other.Unlock()
	first.Unlock()
	again, err := LockDrive("/dev/sr7")
	if err != nil {
		t.Fatalf("the lock was not given up: %v", err)
	}
	again.Unlock()
}

func TestADrivesLockHeldByAProgramItWasGivenToOutlastsTheProcess(t *testing.T) {
	inTempLocks(t)
	lock, err := LockDrive("/dev/sr7")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sleep", "30")
	cmd.ExtraFiles = []*os.File{lock.File()}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	lock.Unlock() // this process lets go; the child still holds it
	if _, err := LockDrive("/dev/sr7"); !errors.Is(err, ErrDriveBusy) {
		t.Fatalf("lock while the detached program runs: %v; want busy", err)
	}
	cmd.Process.Kill()
	cmd.Wait()
	deadline := time.Now().Add(3 * time.Second)
	for {
		again, err := LockDrive("/dev/sr7")
		if err == nil {
			again.Unlock()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the lock stayed after the program ended: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestAFileThatIsNotADriveNeedsNoLock(t *testing.T) {
	inTempLocks(t)
	for i := 0; i < 2; i++ {
		lock, err := LockDrive("/tmp/disc.iso")
		if err != nil || lock.File() != nil {
			t.Fatalf("lock of an image: %v, %v", lock, err)
		}
	}
}

func TestAProgramThatHasTheDeviceOpenIsFound(t *testing.T) {
	dir := t.TempDir()
	device := filepath.Join(dir, "fake-device")
	if err := os.WriteFile(device, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", "exec 3<"+device+"; exec sleep 30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	var holders []Holder
	for deadline := time.Now().Add(3 * time.Second); len(holders) == 0 &&
		time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		holders = HeldBy(device)
	}
	if len(holders) != 1 || holders[0].PID != cmd.Process.Pid {
		t.Fatalf("holders %+v; want pid %d", holders, cmd.Process.Pid)
	}
	if got := HeldBy(filepath.Join(dir, "nothing")); len(got) != 0 {
		t.Fatalf("holders of a missing device: %+v", got)
	}
}

func TestADeviceOpenedForAnIoctlIsNotInheritedByAProgramStartedMeanwhile(t *testing.T) {
	device := filepath.Join(t.TempDir(), "sr9")
	if err := os.WriteFile(device, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	fd, err := openDevice(device)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	links, _ := filepath.Glob("/proc/" + strconv.Itoa(cmd.Process.Pid) + "/fd/*")
	for _, link := range links {
		if dest, _ := os.Readlink(link); dest == device {
			t.Fatalf("the child holds the device open at %s", link)
		}
	}
}
