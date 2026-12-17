package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteKeepsAConfigItCannotRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	broken := "encoded_dir: /media\nhandbrake: [unclosed\n"
	if err := os.WriteFile(path, []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WritePresetsDir(path, "/presets"); err == nil {
		t.Fatal("wrote over a config that could not be parsed")
	}
	if got, _ := os.ReadFile(path); string(got) != broken {
		t.Fatalf("config changed to %q", got)
	}
}

func TestWriteCreatesAMissingConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := WritePresetsDir(path, "/presets"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(got), "/presets") {
		t.Fatalf("config = %q, %v", got, err)
	}
}

func TestRecoveryRetryTime(t *testing.T) {
	cases := map[int]int{0: 7200, 30: 1800, -1: 0}
	for minutes, want := range cases {
		got := RecoveryConfig{RetryMinutes: minutes}.RetrySeconds()
		if got != want {
			t.Errorf("%d minutes: %d s; want %d", minutes, got, want)
		}
	}
}

func TestRecoveryWorkFolderDefaultsToAHiddenFolderInTheLibrary(t *testing.T) {
	if got := (RecoveryConfig{}).WorkDir("/lib"); got != "/lib/.mkvauto-recovery" {
		t.Errorf("default %q", got)
	}
	if got := (RecoveryConfig{Dir: "/mnt/build"}).WorkDir("/lib"); got != "/mnt/build" {
		t.Errorf("set %q", got)
	}
}

func TestAutomaticRecoveryIsSavedAndLoaded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	saved := RecoveryConfig{Dir: "/mnt/build", RetryMinutes: 30, Auto: true}
	err := WriteAllSettings(path, AllSettings{EncodedDir: "/lib",
		RecoveryDir: saved.Dir, RecoveryRetryMinutes: saved.RetryMinutes,
		RecoveryAuto: saved.Auto})
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Recovery != saved {
		t.Fatalf("recovery %+v; want %+v", loaded.Recovery, saved)
	}
}

func TestAPresetAssignmentIsSavedForItsDiscType(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("encoded_dir: /lib\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteDiscTypePreset(path, "dvd", "dvd.json", ""); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.HandBrake.DVD.PresetFile != "dvd.json" ||
		loaded.HandBrake.BluRay.PresetFile != "" {
		t.Fatalf("presets %+v; want only the DVD one set", loaded.HandBrake)
	}
	if err := WriteDiscTypePreset(path, "vhs", "x.json", ""); err == nil {
		t.Fatal("saved a preset for an unknown disc type")
	}
}
