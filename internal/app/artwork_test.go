package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/disk"
)

func TestArtworkFileStaysInEncodedDir(t *testing.T) {
	encoded := t.TempDir()
	movie := filepath.Join(encoded, "Movies", "Heat_(1995)")
	if err := os.MkdirAll(movie, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(movie, "poster.png"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	a := &App{settings: config.NewStore(&config.Config{EncodedDir: encoded})}

	path, err := a.ArtworkFile("Heat_(1995)", "cover")
	if err != nil || path != filepath.Join(movie, "poster.png") {
		t.Fatalf("ArtworkFile = %q, %v; want the cover", path, err)
	}
	for _, folder := range []string{"", ".", "..", "../etc", "a/b", "/etc"} {
		if _, err := a.ArtworkFile(folder, "cover"); err == nil {
			t.Errorf("ArtworkFile(%q) accepted a folder outside encoded_dir", folder)
		}
	}
	if _, err := a.ArtworkFile("Heat_(1995)", "../../passwd"); err == nil {
		t.Error("ArtworkFile accepted an unknown kind")
	}
	if _, err := a.ArtworkFile("Heat_(1995)", "backdrop"); err == nil {
		t.Error("ArtworkFile found a backdrop that does not exist")
	}
}

func TestRetryScanChecksDrive(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "sr9")
	cfg := &config.Config{}
	a := &App{settings: config.NewStore(cfg), activeDrives: map[string]bool{},
		drives:   map[string]bool{missing: true},
		rescanCh: make(chan disk.DetectedDisc, 1)}

	if err := a.RetryScan("/dev/not-connected"); err == nil {
		t.Error("RetryScan accepted a drive that is not connected")
	}
	if err := a.RetryScan(missing); err == nil {
		t.Error("RetryScan accepted a drive with no disc")
	}
	if len(a.rescanCh) != 0 {
		t.Error("a rejected retry was queued")
	}
}
