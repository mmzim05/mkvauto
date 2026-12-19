package disk

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// A drive is read by one program at a time: a scan, a rip or a recovery
// takes the drive's lock first, and a second mkvauto (another HOME, a test
// instance, the recovery tool) that cannot take it leaves the drive alone
// and says so. The lock is flock on a file outside every HOME, so it holds
// across users' config folders; the kernel drops it when the process dies.

// ErrDriveBusy is returned when another program holds the drive's lock.
var ErrDriveBusy = errors.New("the drive is in use by another mkvauto")

// lockDir is where the lock files live; tests replace it.
var lockDir = func() string {
	if dir := os.Getenv("MKVAUTO_LOCK_DIR"); dir != "" {
		return dir
	}
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return filepath.Join(dir, "mkvauto")
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("mkvauto-%d", os.Getuid()))
}

// DriveLock is a held lock on one drive.
type DriveLock struct {
	file *os.File
}

// LockDrive takes the lock of the drive (such as /dev/sr1) without
// waiting. A device that is not a drive of this machine (a disc image in a
// test, a recovery of a file) needs none and gets a lock that holds
// nothing.
func LockDrive(device string) (*DriveLock, error) {
	if !strings.HasPrefix(device, "/dev/") {
		return &DriveLock{}, nil
	}
	dir := lockDir()
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return nil, fmt.Errorf("lock %s: %w", device, err)
	}
	path := filepath.Join(dir, "drive-"+filepath.Base(device)+".lock")
	// 0666 so a second user's instance can take it too (flock needs no write).
	file, err := os.OpenFile(path, os.O_RDONLY|os.O_CREATE|syscall.O_CLOEXEC, 0o666)
	if err != nil {
		return nil, fmt.Errorf("lock %s: %w", device, err)
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrDriveBusy
		}
		return nil, fmt.Errorf("lock %s: %w", device, err)
	}
	return &DriveLock{file: file}, nil
}

// File is the lock's open file. A detached program that is to keep the
// drive after this process ends is given it (exec.Cmd.ExtraFiles, which
// clears close-on-exec in the child), so the lock outlives us exactly as
// long as the program. nil for a lock that holds nothing.
func (l *DriveLock) File() *os.File {
	if l == nil {
		return nil
	}
	return l.file
}

// Unlock gives the lock up; a detached program that was given File keeps
// it until it ends.
func (l *DriveLock) Unlock() {
	if l == nil || l.file == nil {
		return
	}
	l.file.Close()
	l.file = nil
}

// Holder is a program that has a device open.
type Holder struct {
	PID  int
	Name string
}

// HeldBy lists the programs other than this one that have the device open,
// from /proc: what holds a drive that is not mkvauto's (a media player, a
// desktop auto-mounter, makemkvcon started by hand). It sees only the
// processes this user may inspect.
func HeldBy(device string) []Holder {
	target, err := filepath.EvalSymlinks(device)
	if err != nil {
		return nil
	}
	procs, _ := filepath.Glob("/proc/[0-9]*/fd/*")
	var holders []Holder
	seen := map[int]bool{}
	for _, link := range procs {
		pid, err := strconv.Atoi(strings.Split(link, "/")[2])
		if err != nil || pid == os.Getpid() || seen[pid] {
			continue
		}
		if dest, err := os.Readlink(link); err == nil && dest == target {
			seen[pid] = true
			holders = append(holders, Holder{PID: pid, Name: commOf(pid)})
		}
	}
	return holders
}

// commOf is the name of the program with this PID.
func commOf(pid int) string {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(data))
}
