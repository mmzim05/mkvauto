package setup

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// recommendedPresets are HandBrake presets built from VMAF measurements
// (see the comment in internal/profile/select.go). They ship inside the
// binary so every install lists them in the Presets dialog.
//
//go:embed recommended/*.json
var recommendedPresets embed.FS

// InstallRecommendedPresets writes the recommended presets into the
// presets directory. They are named mkvauto-*.json and refreshed on every
// start, so a newer build brings newer measurements; copy one under
// another name to change it.
func InstallRecommendedPresets() error {
	if err := EnsurePresetsDir(); err != nil {
		return fmt.Errorf("cannot create presets directory: %w", err)
	}
	files, err := fs.Glob(recommendedPresets, "recommended/*.json")
	if err != nil {
		return err
	}
	for _, name := range files {
		data, err := recommendedPresets.ReadFile(name)
		if err != nil {
			return err
		}
		dest := filepath.Join(DefaultPresetsDir(), filepath.Base(name))
		if current, err := os.ReadFile(dest); err == nil && string(current) == string(data) {
			continue
		}
		if err := os.WriteFile(dest, data, 0644); err != nil {
			return fmt.Errorf("cannot write preset %s: %w", filepath.Base(name), err)
		}
	}
	return nil
}
