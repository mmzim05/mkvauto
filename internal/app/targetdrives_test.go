package app

import (
	"os"
	"path/filepath"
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
