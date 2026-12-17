package app

import (
	"testing"

	"github.com/mmzim/mkvauto/internal/config"
)

func TestStorageListsEachDiskOnce(t *testing.T) {
	a, _ := recordingApp()
	dir := t.TempDir()
	a.settings = config.NewStore(&config.Config{EncodedDir: dir, RawDir: dir})
	disks := a.GetStorage()
	if len(disks) != 1 || disks[0].Label != "Library" ||
		disks[0].Total == 0 || disks[0].Free > disks[0].Total {
		t.Fatalf("storage = %+v, want the library's disk once", disks)
	}
	a.UpdateConfig(func(c *config.Config) { c.EncodedDir = dir + "/missing" })
	if got := a.GetStorage(); len(got) != 1 || got[0].Label != "Rips" {
		t.Fatalf("storage = %+v, want only the readable disk", got)
	}
}
