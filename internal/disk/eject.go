package disk

import (
	"fmt"
	"os/exec"
	"syscall"
	"time"
)

const (
	CDROMEJECT    = 0x5309 // ioctl command to eject CD/DVD
	CDROMLOCKDOOR = 0x5329 // ioctl command to lock (1) or unlock (0) the tray
)

// Eject ejects the disc from the specified device and checks that the
// tray really opened: the eject calls can report success while a disc the
// desktop mounted stays in.
func Eject(devicePath string) error {
	// Try using the eject command first (more reliable)
	if err := exec.Command("eject", devicePath).Run(); err != nil {
		// Fallback to ioctl if eject command fails
		if err := ejectViaIoctl(devicePath); err != nil {
			return err
		}
	}
	d := NewDetector(devicePath)
	for i := 0; i < 10; i++ {
		if status, err := d.status(); err == nil && status != CDS_DISC_OK {
			return nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	return fmt.Errorf("the disc did not eject; it may be mounted by the " +
		"desktop (turn off auto-mounting for optical drives)")
}

// ejectViaIoctl uses ioctl system call to eject the disc
func ejectViaIoctl(devicePath string) error {
	fd, err := syscall.Open(devicePath, syscall.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return fmt.Errorf("failed to open device: %w", err)
	}
	defer syscall.Close(fd)

	// MakeMKV may leave the tray locked; unlock it first (errors ignored:
	// some drives do not support locking).
	syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), uintptr(CDROMLOCKDOOR), 0)

	_, _, errno := syscall.Syscall(
		syscall.SYS_IOCTL,
		uintptr(fd),
		uintptr(CDROMEJECT),
		0,
	)

	if errno != 0 {
		return fmt.Errorf("ioctl eject failed: %v", errno)
	}

	return nil
}

// Close closes the disc tray (opposite of eject)
func Close(devicePath string) error {
	cmd := exec.Command("eject", "-t", devicePath)
	return cmd.Run()
}
