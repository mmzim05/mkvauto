package disk

import (
	"path/filepath"
	"sort"
)

// Drives lists the optical drives connected to this machine (/dev/sr0,
// /dev/sr1, ...). In a container they are the devices passed in.
func Drives() []string {
	drives, _ := filepath.Glob("/dev/sr[0-9]*")
	sort.Strings(drives)
	return drives
}
