package app

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// TargetDrive is a drive mounted on this machine that the target drive
// folder can be on, for the target drive settings.
type TargetDrive struct {
	// Path is where to put the movie folders: the drive's mount point, or
	// the home folder on the system drive.
	Path  string `json:"path"`
	Name  string `json:"name"`
	Free  uint64 `json:"free"`
	Total uint64 `json:"total"`
}

// mount is one line of /proc/self/mounts.
type mount struct {
	device, dir string
}

// diskKinds are the file systems of real drives; others (tmpfs, overlay,
// squashfs, network shares) are not offered.
var diskKinds = map[string]bool{
	"ext4": true, "ext3": true, "btrfs": true, "xfs": true, "f2fs": true,
	"bcachefs": true, "zfs": true, "ntfs": true, "ntfs3": true,
	"fuseblk": true, "exfat": true, "vfat": true,
}

// systemDirs hold the system, not movies: a drive mounted only there is
// not offered.
var systemDirs = []string{"/boot", "/efi", "/var", "/usr", "/opt", "/tmp",
	"/root", "/srv", "/.snapshots", "/swap"}

// mountEscapes undoes the octal escapes of /proc/self/mounts.
var mountEscapes = strings.NewReplacer(`\040`, " ", `\011`, "\t",
	`\012`, "\n", `\134`, `\`)

// GetTargetDrives lists this machine's drives for the target drive: the
// home folder first (the system drive), then each other mounted drive once.
func (a *App) GetTargetDrives() []TargetDrive {
	mounts := readMounts()
	labels := driveLabels()
	seen := map[string]bool{}
	drives := []TargetDrive{}
	add := func(path, name, device string) {
		if seen[device] {
			return
		}
		stat := statDisk(path)
		if !stat.ok {
			return
		}
		seen[device] = true
		drives = append(drives, TargetDrive{Path: path, Name: name,
			Free: stat.free, Total: stat.total})
	}
	if home, err := os.UserHomeDir(); err == nil {
		if device := deviceOf(mounts, home); device != "" {
			add(home, "This computer (home folder)", device)
		}
	}
	for _, m := range mounts {
		if m.dir == "/" || systemDir(m.dir) {
			continue
		}
		name := labels[m.device]
		if name == "" {
			name = filepath.Base(m.dir)
		}
		add(m.dir, name, m.device)
	}
	return drives
}

// readMounts reads the mounted drives (block devices with a disk file
// system).
func readMounts() []mount {
	file, err := os.Open("/proc/self/mounts")
	if err != nil {
		return nil
	}
	defer file.Close()
	var mounts []mount
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 3 || !strings.HasPrefix(fields[0], "/dev/") ||
			!diskKinds[fields[2]] {
			continue
		}
		device := fields[0]
		if real, err := filepath.EvalSymlinks(device); err == nil {
			device = real
		}
		mounts = append(mounts, mount{device: device,
			dir: mountEscapes.Replace(fields[1])})
	}
	return mounts
}

// deviceOf is the device of the mount that holds path.
func deviceOf(mounts []mount, path string) string {
	best, device := -1, ""
	for _, m := range mounts {
		inside := path == m.dir || m.dir == "/" ||
			strings.HasPrefix(path, m.dir+"/")
		if inside && len(m.dir) > best {
			best, device = len(m.dir), m.device
		}
	}
	return device
}

func systemDir(dir string) bool {
	for _, system := range systemDirs {
		if dir == system || strings.HasPrefix(dir, system+"/") {
			return true
		}
	}
	return false
}

// driveLabels maps devices to their file system labels.
func driveLabels() map[string]string {
	labels := map[string]string{}
	const byLabel = "/dev/disk/by-label"
	entries, err := os.ReadDir(byLabel)
	if err != nil {
		return labels
	}
	for _, entry := range entries {
		device, err := filepath.EvalSymlinks(filepath.Join(byLabel, entry.Name()))
		if err == nil {
			labels[device] = strings.ReplaceAll(entry.Name(), `\x20`, " ")
		}
	}
	return labels
}

// FolderList is one folder of this machine and the folders in it, for the
// target drive's folder browser.
type FolderList struct {
	Path string `json:"path"`
	// Parent is "" at the root.
	Parent  string   `json:"parent"`
	Folders []string `json:"folders"`
}

// ListFolders lists the folders in path (the home folder when ""), by
// name; hidden folders are left out.
func (a *App) ListFolders(path string) (FolderList, error) {
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return FolderList{}, fmt.Errorf("find home folder: %w", err)
		}
		path = home
	}
	path = filepath.Clean(path)
	if !filepath.IsAbs(path) {
		return FolderList{}, fmt.Errorf("%s is not a full path", path)
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return FolderList{}, fmt.Errorf("read %s: %w", path, err)
	}
	list := FolderList{Path: path, Folders: []string{}}
	if parent := filepath.Dir(path); parent != path {
		list.Parent = parent
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		isDir := entry.IsDir()
		if entry.Type()&os.ModeSymlink != 0 {
			info, err := os.Stat(filepath.Join(path, name))
			isDir = err == nil && info.IsDir()
		}
		if isDir {
			list.Folders = append(list.Folders, name)
		}
	}
	sort.Slice(list.Folders, func(i, j int) bool {
		return strings.ToLower(list.Folders[i]) < strings.ToLower(list.Folders[j])
	})
	return list, nil
}
