package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mmzim/mkvauto/internal/config"
)

// Saving a local target folder makes it, but never its missing parent (a
// drive that is not plugged in).
func TestUpdateArchiveMakesLocalFolder(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(configPath, []byte("encoded_dir: "+dir+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &App{configPath: configPath, config: &config.Config{},
		emit: func(string, any) {}}
	target := filepath.Join(dir, "Movies")
	if err := a.UpdateArchive(config.ArchiveConfig{Dir: target}); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(target); err != nil || !info.IsDir() {
		t.Fatalf("target folder not made: %v", err)
	}
	unplugged := filepath.Join(dir, "unplugged", "Movies")
	if err := a.UpdateArchive(config.ArchiveConfig{Dir: unplugged}); err == nil {
		t.Fatal("saved a folder on a missing drive")
	}
	if _, err := os.Stat(filepath.Dir(unplugged)); !os.IsNotExist(err) {
		t.Fatal("made the missing drive's mount point")
	}
}

func TestDeviceOf(t *testing.T) {
	mounts := []mount{{"/dev/root", "/"}, {"/dev/home", "/home"},
		{"/dev/usb", "/run/media/me/Drive"}}
	cases := map[string]string{
		"/home/me":                   "/dev/home",
		"/homework":                  "/dev/root",
		"/run/media/me/Drive/Movies": "/dev/usb",
	}
	for path, want := range cases {
		if got := deviceOf(mounts, path); got != want {
			t.Errorf("deviceOf(%s) = %s, want %s", path, got, want)
		}
	}
}

func TestListFolders(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"b", "A", ".hidden"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "file.mkv"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	list, err := (&App{}).ListFolders(dir)
	if err != nil {
		t.Fatal(err)
	}
	if list.Path != dir || list.Parent != filepath.Dir(dir) ||
		strings.Join(list.Folders, ",") != "A,b" {
		t.Fatalf("ListFolders = %+v", list)
	}
	if _, err := (&App{}).ListFolders("relative"); err == nil {
		t.Fatal("listed a relative path")
	}
	root, err := (&App{}).ListFolders("/")
	if err != nil || root.Parent != "" {
		t.Fatalf("root = %+v, %v", root, err)
	}
}

func TestParseShares(t *testing.T) {
	out := "Disk|movies|Movie library\nDisk|ADMIN$|Remote Admin\n" +
		"IPC|IPC$|IPC Service\nDisk|Backup|\nWorkgroup|WORKGROUP|NAS\n"
	if got := strings.Join(parseShares(out), ","); got != "Backup,movies" {
		t.Fatalf("shares = %q", got)
	}
}

func TestDriveTemp(t *testing.T) {
	temps := []Temp{{Name: "CPU", C: 70}, {Name: "SSD 1", C: 40, device: "/sys/nvme1"},
		{Name: "SSD 2", C: 50, device: "/sys/nvme0"}}
	if got := driveTemp(temps, map[string]bool{"/sys/nvme1": true}); got == nil || got.Name != "SSD 1" {
		t.Fatalf("drive temp = %+v, want SSD 1", got)
	}
	if got := driveTemp(temps, map[string]bool{"/sys/sda": true}); got != nil {
		t.Fatalf("drive temp for a drive without a sensor = %+v", got)
	}
}
