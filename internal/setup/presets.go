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

// UpdateDiscTypePreset updates the preset_file and preset_name for a disc type section
// in the YAML config file, preserving all comments and other settings.
// discType must be "bluray", "dvd", or "uhd4k".
func UpdateDiscTypePreset(configPath, discType, presetFile, presetName string) error {
	data, err := os.ReadFile(configPath)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	patched, err := patchYAMLPreset(string(data), discType, presetFile, presetName)
	if err != nil {
		return err
	}
	return os.WriteFile(configPath, []byte(patched), 0644)
}

// patchYAMLPreset performs an in-place update of preset_file / preset_name within
// the handbrake.{discType} section of a YAML string.
func patchYAMLPreset(src, discType, presetFile, presetName string) (string, error) {
	lines := strings.Split(src, "\n")

	hbFound := false
	sectionStart := -1
	sectionEnd := -1
	sectionKeyIndent := -1

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		if !hbFound {
			if trimmed == "handbrake:" {
				hbFound = true
			}
			continue
		}

		indent := countLeadingSpaces(line)

		// Left the handbrake block (back to top-level key)
		if indent == 0 {
			if sectionStart >= 0 && sectionEnd < 0 {
				sectionEnd = i
			}
			break
		}

		if sectionStart < 0 {
			if trimmed == discType+":" {
				sectionStart = i + 1
				sectionKeyIndent = indent
			}
		} else if sectionEnd < 0 {
			if indent <= sectionKeyIndent {
				sectionEnd = i
			}
		}
	}

	if sectionStart < 0 {
		return "", fmt.Errorf("'%s' section not found in handbrake config", discType)
	}
	if sectionEnd < 0 {
		sectionEnd = len(lines)
	}

	// Determine item indentation from first non-empty content line
	itemIndent := strings.Repeat(" ", sectionKeyIndent+2)
	for _, line := range lines[sectionStart:sectionEnd] {
		if t := strings.TrimSpace(line); t != "" && !strings.HasPrefix(t, "#") {
			itemIndent = line[:countLeadingSpaces(line)]
			break
		}
	}

	// Rebuild section content, replacing/inserting preset_file and preset_name
	var sectionLines []string
	presetFileWritten := false
	presetNameWritten := false

	for _, line := range lines[sectionStart:sectionEnd] {
		trimmed := strings.TrimSpace(line)

		if strings.HasPrefix(trimmed, "preset_file:") {
			sectionLines = append(sectionLines, fmt.Sprintf(`%spreset_file: "%s"`, itemIndent, presetFile))
			presetFileWritten = true
			// Insert preset_name immediately after preset_file if it wasn't in the original
			if !presetNameWritten {
				sectionLines = append(sectionLines, fmt.Sprintf(`%spreset_name: "%s"`, itemIndent, presetName))
				presetNameWritten = true
			}
			continue
		}
		if strings.HasPrefix(trimmed, "preset_name:") {
			if !presetNameWritten {
				sectionLines = append(sectionLines, fmt.Sprintf(`%spreset_name: "%s"`, itemIndent, presetName))
				presetNameWritten = true
			}
			continue
		}

		sectionLines = append(sectionLines, line)
	}

	// If preset_file wasn't in the original section, prepend both fields
	if !presetFileWritten {
		prepend := []string{
			fmt.Sprintf(`%spreset_file: "%s"`, itemIndent, presetFile),
			fmt.Sprintf(`%spreset_name: "%s"`, itemIndent, presetName),
		}
		sectionLines = append(prepend, sectionLines...)
	}

	// Reassemble
	result := make([]string, 0, len(lines))
	result = append(result, lines[:sectionStart]...)
	result = append(result, sectionLines...)
	result = append(result, lines[sectionEnd:]...)
	return strings.Join(result, "\n"), nil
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
