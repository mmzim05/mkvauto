package disk

import (
	"os"
	"path/filepath"
	"sort"
)

// Drives lists the optical drives connected to this machine (/dev/sr0,
// /dev/sr1, ...). In a container they are the devices passed in. With
// MKVAUTO_NO_DRIVES=1 it lists none, so a second copy (a test instance)
// never scans a disc the main one is ripping.
func Drives() []string {
	if os.Getenv("MKVAUTO_NO_DRIVES") == "1" {
		return nil
	}
	drives, _ := filepath.Glob("/dev/sr[0-9]*")
	sort.Strings(drives)
	return drives
}
