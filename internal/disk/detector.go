package disk

import (
	"context"
	"syscall"
	"time"
)

const (
	// ioctl constants for CD/DVD drive
	CDROM_DRIVE_STATUS  = 0x5326
	CDS_NO_INFO         = 0
	CDS_NO_DISC         = 1
	CDS_TRAY_OPEN       = 2
	CDS_DRIVE_NOT_READY = 3
	CDS_DISC_OK         = 4
)

type Detector struct {
	devicePath   string
	pollInterval time.Duration
	// settle is how long a newly seen disc must stay before it counts.
	settle time.Duration
	// status reads the drive state; tests replace it.
	status func() (int, error)
}

// NewDetector watches the drive at devicePath for inserted discs.
func NewDetector(devicePath string) *Detector {
	d := &Detector{
		devicePath:   devicePath,
		pollInterval: 2 * time.Second,
		settle:       2 * time.Second,
	}
	d.status = d.checkDriveStatus
	return d
}

// Start begins monitoring for disc insertion
// Returns a channel that will receive detected discs
func (d *Detector) Start(ctx context.Context) <-chan DetectedDisc {
	ch := make(chan DetectedDisc, 1)

	go func() {
		defer close(ch)

		// armed is true until a disc is reported, and becomes true again
		// only when the disc is really gone (no disc or tray open). Brief
		// "not ready" states while MakeMKV uses the drive must not count as a
		// new insertion, or a failed disc would be rescanned over and over.
		armed := true

		ticker := time.NewTicker(d.pollInterval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				status, err := d.status()
				if err != nil {
					// Drive not accessible, continue polling
					continue
				}

				if status == CDS_NO_DISC || status == CDS_TRAY_OPEN {
					if !armed {
						// The disc we reported is gone.
						ch <- DetectedDisc{Device: d.devicePath, Removed: true}
					}
					armed = true
				}
				if armed && status == CDS_DISC_OK {
					// Disc inserted! Wait a moment for it to settle
					time.Sleep(d.settle)

					// Verify disc is still there
					status, err = d.status()
					if err == nil && status == CDS_DISC_OK {
						armed = false
						ch <- DetectedDisc{
							Device: d.devicePath,
							// Name and DiscType will be populated by MakeMKV scan
						}
					}
				}

			}
		}
	}()

	return ch
}

// checkDriveStatus uses ioctl to check if a disc is present
func (d *Detector) checkDriveStatus() (int, error) {
	// Open the device
	fd, err := syscall.Open(d.devicePath, syscall.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return CDS_NO_INFO, err
	}
	defer syscall.Close(fd)

	// Call ioctl to get drive status
	status, _, errno := syscall.Syscall(
		syscall.SYS_IOCTL,
		uintptr(fd),
		uintptr(CDROM_DRIVE_STATUS),
		uintptr(0),
	)

	if errno != 0 {
		return CDS_NO_INFO, errno
	}

	return int(status), nil
}

// IsDiscPresent checks if a disc is currently in the drive
func (d *Detector) IsDiscPresent() bool {
	status, err := d.checkDriveStatus()
	return err == nil && status == CDS_DISC_OK
}
