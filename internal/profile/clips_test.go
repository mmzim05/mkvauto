package profile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTheClipsFolderIsTheEnvironmentThenTheSettingThenTheDefault(t *testing.T) {
	t.Setenv("MKVAUTO_CLIPS_DIR", "")
	t.Setenv("MKVAUTO_CLIPS", "")
	t.Setenv("XDG_DATA_HOME", "/data")
	defer SetClipsDir("")
	if got := ClipsDir(); got != "/data/mkvauto/clips" {
		t.Fatalf("default = %q", got)
	}
	SetClipsDir("/project/testclips")
	if got := ClipsDir(); got != "/project/testclips" {
		t.Fatalf("setting = %q", got)
	}
	t.Setenv("MKVAUTO_CLIPS", "/old")
	if got := ClipsDir(); got != "/old" {
		t.Fatalf("older variable = %q", got)
	}
	t.Setenv("MKVAUTO_CLIPS_DIR", "/env")
	if got := ClipsDir(); got != "/env" {
		t.Fatalf("variable = %q", got)
	}
	if got := ClipsPath("The Grinch (2018) - Raw.mkv"); got != "/env/The Grinch (2018).mkv" {
		t.Fatalf("clips path = %q", got)
	}
}

func TestSavingClipsWritesTheManifestOfTheFilmBesideThem(t *testing.T) {
	fakeFFmpeg(t)
	dir := t.TempDir()
	raw := filepath.Join(dir, "Heat (1995) - Raw.mkv")
	if err := os.WriteFile(raw, []byte("raw film"), 0o644); err != nil {
		t.Fatal(err)
	}
	clip := filepath.Join(dir, "clips", "Heat (1995).mkv")
	saved, err := SaveClips(t.Context(), raw, clip, "HD, live action, light grain", func(float64) {})
	if err != nil || !saved {
		t.Fatalf("SaveClips = %v, %v", saved, err)
	}
	m, err := LoadManifest(clip)
	if err != nil || m == nil {
		t.Fatalf("manifest = %v, %v", m, err)
	}
	if m.Film != "Heat (1995)" || m.Source != "Heat (1995) - Raw.mkv" || m.RawBytes != 8 ||
		len(m.RawHash) != 64 || len(m.Sections) != ClipSections || m.Seconds != ClipSeconds ||
		m.Codec != "h264" || m.Width != 1920 || m.Category != "HD, live action, light grain" {
		t.Fatalf("manifest = %+v", m)
	}
	// Sections spread from 5% to 95% of the 600 s of the fake film.
	if m.Sections[0] != 30 || m.Sections[ClipSections-1] != 570 {
		t.Fatalf("sections = %v", m.Sections)
	}
	if again, err := SaveClips(t.Context(), raw, clip, "", func(float64) {}); err != nil || again {
		t.Fatalf("a second save = %v, %v; want the clips kept", again, err)
	}
}

func TestAMissingManifestReadsAsNone(t *testing.T) {
	if m, err := LoadManifest(filepath.Join(t.TempDir(), "Old Film.mkv")); m != nil || err != nil {
		t.Fatalf("manifest = %v, %v", m, err)
	}
}
