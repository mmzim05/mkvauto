package network

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// MountConfig describes a network share to mount before ripping starts.
type MountConfig struct {
	Type       string `mapstructure:"type"`        // "smb" or "nfs"
	URI        string `mapstructure:"uri"`         // SMB: "//host/share"  NFS: "host:/export"
	MountPoint string `mapstructure:"mount_point"` // local path, e.g. "/mnt/nas"
	Options    string `mapstructure:"options"`     // comma-separated mount options
}

// IsSMBPath returns true if the path is an smb:// URI.
func IsSMBPath(path string) bool {
	return strings.HasPrefix(strings.ToLower(path), "smb://")
}

// ResolveSMBPath mounts an smb:// URI via gio mount (user-space, no root needed)
// and returns the equivalent local GVFS path.
//
// e.g. smb://192.168.1.103/movies/raw
//   → mounts smb://192.168.1.103/movies
//   → returns /run/user/<uid>/gvfs/smb-share:server=192.168.1.103,share=movies/raw
func ResolveSMBPath(smbURI string) (string, error) {
	u, err := url.Parse(smbURI)
	if err != nil {
		return "", fmt.Errorf("invalid smb URI %q: %w", smbURI, err)
	}

	host := u.Hostname()
	// Split /share/subpath...
	parts := strings.SplitN(strings.TrimPrefix(u.Path, "/"), "/", 2)
	if len(parts) == 0 || parts[0] == "" {
		return "", fmt.Errorf("smb URI %q must include a share name (e.g. smb://host/share)", smbURI)
	}
	share := parts[0]
	subPath := ""
	if len(parts) == 2 {
		subPath = parts[1]
	}

	// Mount the share via gio if not already mounted
	shareURI := fmt.Sprintf("smb://%s/%s", host, share)
	if !isGVFSMounted(host, share) {
		out, err := exec.Command("gio", "mount", shareURI).CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("gio mount %s: %w\n%s", shareURI, err, strings.TrimSpace(string(out)))
		}
	}

	// Resolve to GVFS local path
	gvfsBase := gvfsPath(host, share)
	return filepath.Join(gvfsBase, subPath), nil
}

// isGVFSMounted checks whether the GVFS directory for the given host/share exists.
func isGVFSMounted(host, share string) bool {
	_, err := os.Stat(gvfsPath(host, share))
	return err == nil
}

// gvfsPath returns the expected local GVFS mount path for an SMB share.
// Format: /run/user/<uid>/gvfs/smb-share:server=<host>,share=<share>
func gvfsPath(host, share string) string {
	uid := os.Getuid()
	return fmt.Sprintf("/run/user/%d/gvfs/smb-share:server=%s,share=%s", uid, host, share)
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
