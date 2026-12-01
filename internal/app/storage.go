package app

import (
	"syscall"
	"time"
)

// StorageInfo is the space on a disk the library or the rips use.
type StorageInfo struct {
	Label string `json:"label"`
	Path  string `json:"path"`
	Total uint64 `json:"total"` // bytes
	Free  uint64 `json:"free"`  // bytes this user can still write
}

// storageTimeout bounds one disk's reading: a network share (SMB through
// GVFS) that stops answering must not hang the page that asks.
const storageTimeout = 2 * time.Second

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
	for _, d := range []struct{ label, path string }{
		{"Library", a.config.EncodedDir},
		{"Rips", a.config.RawDir},
	} {
		if d.path == "" {
			continue
		}
		stat := statDisk(d.path)
		if !stat.ok || devices[stat.device] {
			continue
		}
		devices[stat.device] = true
		disks = append(disks, StorageInfo{Label: d.label, Path: d.path,
			Total: stat.total, Free: stat.free})
	}
	return disks
}

// statDisk reads the device, size and free space of the disk holding path,
// giving up after storageTimeout.
func statDisk(path string) diskStat {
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
	case <-time.After(storageTimeout):
		return diskStat{}
	}
}
