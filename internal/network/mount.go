package network

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// MountConfig describes a network share to mount before ripping starts.
type MountConfig struct {
	Type       string `mapstructure:"type"`        // "smb" or "nfs"
	URI        string `mapstructure:"uri"`         // SMB: "//host/share"  NFS: "host:/export"
	MountPoint string `mapstructure:"mount_point"` // local path, e.g. "/mnt/nas"
	Options    string `mapstructure:"options"`     // comma-separated mount options
}

// EnsureMounted checks whether mount_point is already mounted; if not, mounts it.
// For SMB/CIFS it runs:  mount -t cifs <uri> <mount_point> [-o <options>]
// For NFS it runs:       mount -t nfs  <uri> <mount_point> [-o <options>]
// Returns nil if the share is already mounted or was mounted successfully.
func EnsureMounted(m MountConfig) error {
	if isMounted(m.MountPoint) {
		return nil
	}

	if err := os.MkdirAll(m.MountPoint, 0755); err != nil {
		return fmt.Errorf("failed to create mount point %s: %w", m.MountPoint, err)
	}

	var fstype string
	switch strings.ToLower(m.Type) {
	case "smb", "cifs":
		fstype = "cifs"
	case "nfs":
		fstype = "nfs"
	default:
		return fmt.Errorf("unsupported mount type %q (supported: smb, nfs)", m.Type)
	}

	args := []string{"-t", fstype, m.URI, m.MountPoint}
	if m.Options != "" {
		args = append(args, "-o", m.Options)
	}

	out, err := exec.Command("mount", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("mount %s %s: %w\n%s", m.URI, m.MountPoint, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// isMounted returns true if path appears in /proc/mounts as a mount point.
func isMounted(path string) bool {
	data, err := os.ReadFile("/proc/mounts")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[1] == path {
			return true
		}
	}
	return false
}
