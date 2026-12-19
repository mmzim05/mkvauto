package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteKeepsSavedSettingsItCannotRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	broken := "{\"handbrake\": [unclosed"
	if err := os.WriteFile(SettingsPath(path), []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WritePresetsDir(path, "/presets"); err == nil {
		t.Fatal("wrote over settings that could not be parsed")
	}
	if got, _ := os.ReadFile(SettingsPath(path)); string(got) != broken {
		t.Fatalf("settings changed to %q", got)
	}
}

func TestWriteCreatesTheSettingsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := WritePresetsDir(path, "/presets"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(SettingsPath(path))
	if err != nil || !strings.Contains(string(got), "/presets") {
		t.Fatalf("settings = %q, %v", got, err)
	}
}

func TestSavedSettingsWinAndTheConfigFileIsNeverRewritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	original := "# my notes\nencoded_dir: /lib\nhandbrake:\n  threads: 4 # cores\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteLocalLimits(path, 8, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != original {
		t.Fatalf("config.yaml changed to %q", got)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.HandBrake.Threads != 8 || loaded.HandBrake.Adaptive || loaded.EncodedDir != "/lib" {
		t.Fatalf("loaded %+v; want threads 8 from the saved settings, encoded_dir from the file", loaded.HandBrake)
	}
}

func TestAutomaticRecoveryIsSavedAndLoaded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	saved := RecoveryConfig{Dir: "/mnt/build", RetryMinutes: 30, Auto: true}
	if err := os.WriteFile(path, []byte("encoded_dir: /lib\n"), 0o644); err != nil {
		t.Fatal(err)
	}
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

func TestATuningThresholdIsSavedAndLoaded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("encoded_dir: /lib\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteTuningThreshold(path, "vmaf_mean", 94.5); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.HandBrake.Tuning.VMAFMean != 94.5 || loaded.EncodedDir != "/lib" {
		t.Errorf("loaded %+v", loaded.HandBrake.Tuning)
	}
}
