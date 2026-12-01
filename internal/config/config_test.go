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
