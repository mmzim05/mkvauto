package app

import (
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/mmzim/mkvauto/internal/sysstats"
)

// StorageInfo is the space on a disk the library or the rips use.
type StorageInfo struct {
	Label string `json:"label"`
	Path  string `json:"path"`
	Total uint64 `json:"total"` // bytes
	Free  uint64 `json:"free"`  // bytes this user can still write
	// Temp is the drive's temperature, when it is an NVMe drive with a
	// sensor (the warmest, for a folder spread over several).
	Temp *sysstats.Temp `json:"temp,omitempty"`
}

// storageTimeout bounds one disk's reading: a network share (SMB through
// GVFS) that stops answering must not hang the page that asks.
const storageTimeout = 2 * time.Second

// networkStatTimeout bounds asking a network folder its space: an SMB
// share over a VPN took 1.7 s for statfs alone.
const networkStatTimeout = 20 * time.Second

// diskStat is what statDisk reads.
type diskStat struct {
	device      uint64
	total, free uint64
	ok          bool
}

// GetStorage reports the disk of the library and, when rips are staged on
// another disk, that one too. A disk that cannot be read is left out.
func (a *App) GetStorage() []StorageInfo {
	disks := []StorageInfo{}
	devices := map[uint64]bool{}
	mounts := readMounts()
	temps := sysstats.ReadTemps()
	for _, d := range []struct{ label, path string }{
		{"Library", a.config.EncodedDir},
		{"Rips", a.config.RawDir},
	} {
		if d.path == "" {
			continue
		}
		stat := statDisk(d.path, storageTimeout)
		if !stat.ok || devices[stat.device] {
			continue
		}
		devices[stat.device] = true
		disks = append(disks, StorageInfo{Label: d.label, Path: d.path,
			Total: stat.total, Free: stat.free,
			Temp: driveTemp(temps, diskControllers(deviceOf(mounts, d.path)))})
	}
	return disks
}

// statDisk reads the device, size and free space of the disk holding path,
// giving up after storageTimeout.
func statDisk(path string, timeout time.Duration) diskStat {
	result := make(chan diskStat, 1)
	go func() {
		var stat syscall.Stat_t
		var fs syscall.Statfs_t
		if syscall.Stat(path, &stat) != nil || syscall.Statfs(path, &fs) != nil {
			result <- diskStat{}
			return
		}
		size := uint64(fs.Bsize)
		result <- diskStat{device: stat.Dev, total: fs.Blocks * size,
			free: fs.Bavail * size, ok: true}
	}()
	select {
	case stat := <-result:
		return stat
	case <-time.After(timeout):
		return diskStat{}
	}
}

// driveTemp is the warmest of temps whose drive is one of controllers.
func driveTemp(temps []sysstats.Temp, controllers map[string]bool) *sysstats.Temp {
	var warmest *sysstats.Temp
	for i := range temps {
		t := &temps[i]
		if t.Device != "" && controllers[t.Device] &&
			(warmest == nil || t.C > warmest.C) {
			warmest = t
		}
	}
	return warmest
}

// diskControllers finds the drive controllers (sysfs folders) under a
// block device such as /dev/dm-0, through device-mapper layers (LUKS,
// LVM) and partitions: /sys/devices/.../nvme/nvme1 for nvme1n1p2.
func diskControllers(device string) map[string]bool {
	controllers := map[string]bool{}
	var walk func(name string, depth int)
	walk = func(name string, depth int) {
		block := filepath.Join("/sys/class/block", name)
		slaves, _ := os.ReadDir(filepath.Join(block, "slaves"))
		if len(slaves) > 0 && depth < 8 {
			for _, slave := range slaves {
				walk(slave.Name(), depth+1)
			}
			return
		}
		disk, err := filepath.EvalSymlinks(block)
		if err != nil {
			return
		}
		if _, err := os.Stat(filepath.Join(disk, "partition")); err == nil {
			disk = filepath.Dir(disk)
		}
		controllers[filepath.Dir(disk)] = true
	}
	if device != "" {
		walk(filepath.Base(device), 0)
	}
	return controllers
}
