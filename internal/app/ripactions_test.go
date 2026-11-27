package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/library"
)

func TestEncodeRip(t *testing.T) {
	dir := t.TempDir()
	encoded := filepath.Join(dir, "enc")
	src := filepath.Join(dir, "title_t05.mkv")
	if err := os.WriteFile(src, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	name := "Heat (1995) [tmdbid-949]"
	if _, err := library.New(encoded).AddRaw(name, src, library.Info{
		DiscType: disk.DiscTypeBluRay, MovieTitle: "Heat (1995)"}, false); err != nil {
		t.Fatal(err)
	}
	a, _ := recordingApp()
	a.config = &config.Config{EncodedDir: encoded}
	a.queue = encode.NewQueue(filepath.Join(dir, "queue.json"))

	// No preset set: the profile selector decides. The file cannot be
	// inspected, so the settings fall back to the disc type and the item
	// is released with a profile that says why.
	if err := a.EncodeRip(name); err != nil {
		t.Fatalf("EncodeRip without a preset: %v", err)
	}
	auto := a.queue.GetAll()[0]
	if auto.PresetFile != "" || auto.PresetLabel != "Auto" {
		t.Fatalf("auto item = %+v, want no preset file and label Auto", auto)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		got, _ := a.queue.Get(auto.ID)
		if !got.Analyzing && got.Settings != nil {
			if !strings.Contains(strings.Join(got.Settings.Reasons, " "), "inspection failed") {
				t.Fatalf("fallback reasons = %v, want the failed inspection named", got.Settings.Reasons)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the item never left the analyzing state")
		}
		time.Sleep(10 * time.Millisecond)
	}
	a.queue.Remove(auto.ID)

	a.config.HandBrake.BluRay.PresetFile = "bluray.json"
	if err := a.EncodeRip(name); err != nil {
		t.Fatalf("EncodeRip: %v", err)
	}
	items := a.queue.GetAll()
	wantDest := filepath.Join(encoded, "Movies", name, name+" - Encoded.mkv")
	if len(items) != 1 || items[0].PresetFile != "bluray.json" ||
		items[0].DestPath != wantDest || items[0].MovieTitle != "Heat (1995)" {
		t.Fatalf("queue = %+v, want the rip queued to %s", items, wantDest)
	}
	if err := a.EncodeRip(name); err == nil {
		t.Error("EncodeRip queued the same rip twice")
	}
	if err := a.EncodeRip("../etc"); err == nil {
		t.Error("EncodeRip accepted a name outside the library")
	}
}
