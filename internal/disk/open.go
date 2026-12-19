package disk

import "syscall"

// openDevice opens a drive for an ioctl. It is close-on-exec: a program
// started while the drive is open (an encode, a rip) must never inherit it,
// since an open handle holds up the eject and a media change and outlives
// the app in a detached job.
func openDevice(path string) (int, error) {
	return syscall.Open(path, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
}
