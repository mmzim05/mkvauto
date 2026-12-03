package app

import (
	"bufio"
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/mmzim/mkvauto/internal/network"
)

// shareListTimeout bounds asking a host for its shares.
const shareListTimeout = 10 * time.Second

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

// ListFolders lists the folders in path, by name: a folder of this
// machine (the home folder when ""), or a network share address. For
// smb://host it lists the host's shares; for smb://host/share/... it
// mounts the share (GVFS) and lists its folders, keeping the smb://
// address as the path. Hidden folders are left out.
func (a *App) ListFolders(path string) (FolderList, error) {
	if network.IsSMBPath(path) {
		return listShareFolders(path)
	}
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
	folders, err := readFolders(path)
	if err != nil {
		return FolderList{}, err
	}
	list := FolderList{Path: path, Folders: folders}
	if parent := filepath.Dir(path); parent != path {
		list.Parent = parent
	}
	return list, nil
}

// listShareFolders lists an smb:// address: a host's shares, or the
// folders in a share.
func listShareFolders(address string) (FolderList, error) {
	u, err := url.Parse(strings.TrimRight(address, "/"))
	if err != nil || u.Hostname() == "" {
		return FolderList{}, fmt.Errorf("%q is not a network address like smb://host/share", address)
	}
	host := u.Hostname()
	rest := strings.Trim(u.Path, "/")
	if rest == "" {
		shares, err := hostShares(host)
		if err != nil {
			return FolderList{}, err
		}
		return FolderList{Path: "smb://" + host, Folders: shares}, nil
	}
	path := "smb://" + host + "/" + rest
	local, err := network.ResolveSMBPath(path)
	if err != nil {
		return FolderList{}, err
	}
	folders, err := readFolders(local)
	if err != nil {
		return FolderList{}, err
	}
	parent := "smb://" + host
	if i := strings.LastIndex(rest, "/"); i >= 0 {
		parent += "/" + rest[:i]
	}
	return FolderList{Path: path, Parent: parent, Folders: folders}, nil
}

// hostShares lists the disk shares of an SMB host (smbclient, as guest).
func hostShares(host string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), shareListTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "smbclient", "-L", "//"+host,
		"-N", "-g").Output()
	if err != nil {
		return nil, fmt.Errorf("list the shares of %s (or type smb://%s/share): %w",
			host, host, err)
	}
	return parseShares(string(out)), nil
}

// parseShares reads the disk shares from smbclient -g output, leaving out
// hidden ones (name$, such as IPC$ and admin shares).
func parseShares(out string) []string {
	shares := []string{}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Split(line, "|")
		if len(fields) >= 2 && fields[0] == "Disk" &&
			!strings.HasSuffix(fields[1], "$") {
			shares = append(shares, fields[1])
		}
	}
	sortFolders(shares)
	return shares
}

// readFolders lists the folders in dir, hidden ones left out.
func readFolders(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", dir, err)
	}
	folders := []string{}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		isDir := entry.IsDir()
		if entry.Type()&os.ModeSymlink != 0 {
			info, err := os.Stat(filepath.Join(dir, name))
			isDir = err == nil && info.IsDir()
		}
		if isDir {
			folders = append(folders, name)
		}
	}
	sortFolders(folders)
	return folders, nil
}

func sortFolders(folders []string) {
	sort.Slice(folders, func(i, j int) bool {
		return strings.ToLower(folders[i]) < strings.ToLower(folders[j])
	})
}
