package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	a.settings = config.NewStore(&config.Config{EncodedDir: encoded})
	a.queue = encode.NewQueue(filepath.Join(dir, "queue.json"))
	a.cluster = newCluster(filepath.Join(dir, "workers.json"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// No preset set: the profile selector decides. This machine detects
	// the movie; the file cannot be inspected, so the settings fall back
	// to the disc type and the item is released with a profile that says
	// why.
	if err := a.EncodeRip(name); err != nil {
		t.Fatalf("EncodeRip without a preset: %v", err)
	}
	auto := a.queue.GetAll()[0]
	if auto.PresetFile != "" || auto.PresetLabel != "Auto" {
		t.Fatalf("auto item = %+v, want no preset file and label Auto", auto)
	}
	if !a.detectNext(ctx) {
		t.Fatal("detectNext found no movie to detect")
	}
	got, _ := a.queue.Get(auto.ID)
	if got.Analyzing || got.Settings == nil {
		t.Fatal("the item never left the analyzing state")
	}
	if !strings.Contains(strings.Join(got.Settings.Reasons, " "), "inspection failed") {
		t.Fatalf("fallback reasons = %v, want the failed inspection named", got.Settings.Reasons)
	}
	a.queue.Remove(auto.ID)

	a.UpdateConfig(func(c *config.Config) { c.HandBrake.BluRay.PresetFile = "bluray.json" })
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

func TestRemoveLeftoversKeepsMovies(t *testing.T) {
	dir := t.TempDir()
	movie := filepath.Join(dir, "Movies", "Heat (1995) [tmdbid-949]")
	keep := []string{"Heat (1995) [tmdbid-949] - Raw.mkv", ".mkvauto.json",
		".Heat (1995) [tmdbid-949] - Encoded.mkv.job1.part"}
	gone := []string{".Heat (1995) [tmdbid-949] - Encoded.encoding.mkv",
		".mkvauto-grain-123/clip-0.mkv", ".mkvauto-subs-9/0.sup"}
	for _, name := range append(keep, gone...) {
		path := filepath.Join(movie, name)
		os.MkdirAll(filepath.Dir(path), 0755)
		if err := os.WriteFile(path, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	a, _ := recordingApp()
	a.settings = config.NewStore(&config.Config{EncodedDir: dir})
	a.removeLeftovers()
	for _, name := range keep {
		if _, err := os.Stat(filepath.Join(movie, name)); err != nil {
			t.Errorf("removed %s", name)
		}
	}
	for _, name := range gone {
		if _, err := os.Stat(filepath.Join(movie, strings.Split(name, "/")[0])); err == nil {
			t.Errorf("kept %s", name)
		}
	}
}
