package setup

import (
	"fmt"
	"os"
	"path/filepath"
)

// DefaultPresetsDir returns the default HandBrake presets directory.
func DefaultPresetsDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("presets directory: %w", err)
	}
	return filepath.Join(home, ".config", "mkvauto", "hbpresets"), nil
}

// EnsurePresetsDir creates the presets directory if it doesn't exist and
// returns it.
func EnsurePresetsDir() (string, error) {
	dir, err := DefaultPresetsDir()
	if err != nil {
		return "", err
	}
	return dir, os.MkdirAll(dir, 0755)
}
