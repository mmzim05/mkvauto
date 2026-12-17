package setup

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// PresetEntry represents either a custom installed preset or a HandBrake built-in preset.
type PresetEntry struct {
	Name      string // display name (filename for custom, preset name for built-in)
	File      string // JSON filename relative to presets dir (empty for built-in)
	IsBuiltin bool
}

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

// ListPresets returns the filenames of all .json presets in the presets directory.
func ListPresets() ([]string, error) {
	dir, err := DefaultPresetsDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	var presets []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
			presets = append(presets, e.Name())
		}
	}
	return presets, nil
}

// ListCustomPresets returns installed presets as PresetEntry values.
func ListCustomPresets() ([]PresetEntry, error) {
	files, err := ListPresets()
	if err != nil {
		return nil, err
	}
	entries := make([]PresetEntry, len(files))
	for i, f := range files {
		entries[i] = PresetEntry{Name: f, File: f, IsBuiltin: false}
	}
	return entries, nil
}

// ListBuiltinPresets runs HandBrakeCLI --preset-list and parses the output.
// HandBrake writes the preset list to stderr, so we capture that.
// Returns an empty slice (no error) when the binary is unavailable.
func ListBuiltinPresets(hbBinary string) ([]PresetEntry, error) {
	if hbBinary == "" {
		hbBinary = "HandBrakeCLI"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// HandBrake writes its preset list to stderr (log + presets are mixed there).
	// CombinedOutput captures both stdout and stderr.
	out, err := exec.CommandContext(ctx, hbBinary, "--preset-list").CombinedOutput()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("timed out listing HandBrake presets")
	}
	// Some HandBrake versions exit non-zero after listing the presets;
	// only no output at all is a failure.
	if err != nil && len(out) == 0 {
		return nil, fmt.Errorf("list HandBrake presets: %w", err)
	}
	return parseBuiltinPresets(string(out)), nil
}

// parseBuiltinPresets extracts preset names from HandBrakeCLI --preset-list output.
//
// The format HandBrake uses:
//
//	Category/
//	    Preset Name          ← 4-space indent = preset name
//	        Description...   ← 8-space indent = description (skip)
//	[HH:MM:SS] log line      ← HandBrake log messages (skip)
func parseBuiltinPresets(output string) []PresetEntry {
	var presets []PresetEntry
	for _, line := range strings.Split(output, "\n") {
		// Skip log lines, empty lines, and "HandBrake has exited." messages
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "[") || trimmed == "HandBrake has exited." {
			continue
		}

		indent := countLeadingSpaces(line)

		switch indent {
		case 4:
			// Exactly 4-space indent → preset name
			// Skip if it ends with "/" (category header at this level — shouldn't happen, but be safe)
			if !strings.HasSuffix(trimmed, "/") {
				presets = append(presets, PresetEntry{Name: trimmed, IsBuiltin: true})
			}
			// 0-indent: category header (e.g. "General/") — skip
			// 8-indent: description text — skip
		}
	}
	return presets
}

// InstallPreset copies a preset .json file into the presets directory.
// srcPath may be a file:// URI or a raw filesystem path.
// Returns the installed filename on success.
func InstallPreset(srcPath string) (string, error) {
	cleaned, err := resolveDropPath(srcPath)
	if err != nil {
		return "", err
	}

	if !strings.HasSuffix(strings.ToLower(cleaned), ".json") {
		return "", fmt.Errorf("only .json preset files are supported (got %q)", filepath.Base(cleaned))
	}

	dir, err := EnsurePresetsDir()
	if err != nil {
		return "", fmt.Errorf("cannot create presets directory: %w", err)
	}

	data, err := os.ReadFile(cleaned)
	if err != nil {
		return "", fmt.Errorf("cannot read preset file: %w", err)
	}

	filename := filepath.Base(cleaned)
	destPath := filepath.Join(dir, filename)

	if err := os.WriteFile(destPath, data, 0644); err != nil {
		return "", fmt.Errorf("cannot write preset: %w", err)
	}

	return filename, nil
}

// DeletePreset removes a preset file from the presets directory.
func DeletePreset(filename string) error {
	if strings.Contains(filename, string(os.PathSeparator)) || strings.Contains(filename, "..") {
		return fmt.Errorf("invalid preset filename: %q", filename)
	}
	dir, err := DefaultPresetsDir()
	if err != nil {
		return err
	}
	return os.Remove(filepath.Join(dir, filename))
}

// resolveDropPath strips the file:// URI prefix and URL-decodes the path.
func resolveDropPath(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "file://") {
		parsed, err := url.Parse(raw)
		if err != nil {
			return "", fmt.Errorf("invalid file URI: %w", err)
		}
		return parsed.Path, nil
	}
	return raw, nil
}

func countLeadingSpaces(s string) int {
	return len(s) - len(strings.TrimLeft(s, " \t"))
}
