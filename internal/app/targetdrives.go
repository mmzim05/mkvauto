package app

import (
	"bufio"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mmzim/mkvauto/internal/network"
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
		stat := statDisk(path, storageTimeout)
		if !stat.ok {
			return
		}
		seen[device] = true
		drives = append(drives, TargetDrive{Path: path, Name: name,
			Free: stat.free, Total: stat.total})
	}
	// The disk holding the home folder (often /home) is this computer's
	// own, not a drive to send movies to.
	if home, err := os.UserHomeDir(); err == nil {
		if device := deviceOf(mounts, home); device != "" {
			seen[device] = true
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
// machine (the home folder when ""), or a network address (network.Schemes:
// smb, nfs, sftp, ftp, dav ...). For smb://host it lists the host's
// shares; any other address is mounted (GVFS) and its folders listed,
// keeping the address as the path. A server that wants a login answers
// with an error starting "login needed:" (LogInNetwork). Hidden folders
// are left out.
func (a *App) ListFolders(path string) (FolderList, error) {
	if network.IsRemote(path) {
		return listNetworkFolders(path, nil)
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

// LogInNetwork logs in to the server of a network address, saves the
// login for it (on this machine only, see network.UseLoginFile) and
// lists the address's folders.
func (a *App) LogInNetwork(address, user, domain, password string) (FolderList, error) {
	login := network.Login{User: strings.TrimSpace(user),
		Domain: strings.TrimSpace(domain), Password: password}
	if login.User == "" {
		return FolderList{}, errors.New("type a user name")
	}
	return listNetworkFolders(address, &login)
}

// listNetworkFolders lists a network address: an SMB host's shares, or
// the folders at any other address once it is mounted, with login when
// given (saved once the server takes it), else the saved one.
func listNetworkFolders(address string, login *network.Login) (FolderList, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(address), "/"))
	if err != nil || u.Host == "" {
		return FolderList{}, fmt.Errorf("%q is not a network address like smb://host/share", address)
	}
	base := strings.ToLower(u.Scheme) + "://"
	if u.User != nil {
		base += u.User.Username() + "@" // sftp://user@host: the name stays
	}
	base += u.Host
	rest := strings.Trim(u.Path, "/")
	if rest == "" && strings.EqualFold(u.Scheme, "smb") {
		var shares []string
		if login != nil {
			shares, err = network.LogInSMBHost(u.Host, *login)
		} else {
			shares, err = network.SMBShares(u.Host)
		}
		if err != nil {
			return FolderList{}, err
		}
		sortFolders(shares)
		return FolderList{Path: base, Folders: shares}, nil
	}
	path := base
	if rest != "" {
		path += "/" + rest
	}
	var local string
	if login != nil {
		local, err = network.LogIn(path, *login)
	} else {
		local, err = network.Resolve(path)
	}
	if err != nil {
		return FolderList{}, err
	}
	folders, err := readFolders(local)
	if err != nil {
		return FolderList{}, err
	}
	list := FolderList{Path: path, Folders: folders}
	if rest != "" {
		list.Parent = base
		if i := strings.LastIndex(rest, "/"); i >= 0 {
			list.Parent += "/" + rest[:i]
		}
	}
	return list, nil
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
		// Hidden folders, and the file system's own lost+found.
		if strings.HasPrefix(name, ".") || name == "lost+found" {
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
