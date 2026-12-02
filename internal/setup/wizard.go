package setup

import (
	"fmt"
	"os"
	"path/filepath"
)

// ConfigExists returns true if a readable config file exists at path.
func ConfigExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Defaults are the values a first-run config starts with.
type Defaults struct {
	RawDir     string // rip staging; empty stages inside the library
	EncodedDir string // library root
}

// EnsureConfig writes a config file with sensible defaults if there is
// none, without asking anything: every value can be changed later in
// Settings. The library defaults to ~/Videos/mkvauto (rips stage in a
// hidden folder inside it); drives are found automatically.
func EnsureConfig(path string, d Defaults) (created bool, err error) {
	if ConfigExists(path) {
		return false, nil
	}
	if d.EncodedDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return false, fmt.Errorf("default library folder: %w", err)
		}
		d.EncodedDir = filepath.Join(home, "Videos", "mkvauto")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return false, fmt.Errorf("cannot create config directory: %w", err)
	}
	if err := WriteDefaultConfig(path, d.RawDir, d.EncodedDir, "", ""); err != nil {
		return false, fmt.Errorf("cannot write config file: %w", err)
	}
	return true, nil
}

// WriteDefaultConfig writes a commented config file with the given values.
func WriteDefaultConfig(path, rawDir, encodedDir, discordWebhook, presetsDir string) error {
	presetsDirLine := `  presets_dir: ""`
	if presetsDir != "" {
		presetsDirLine = fmt.Sprintf(`  presets_dir: %q`, presetsDir)
	}

	template := `# mkvauto configuration
# Most of this can be changed in Settings inside the app.

# Library: movies are stored under <encoded_dir>/Movies/<name>/, raw and
# encoded versions side by side.
encoded_dir: %q

# Optional folder where MakeMKV writes while ripping. Empty: a hidden
# folder inside the library, so finished rips move without a copy.
raw_dir: %q

# Discord webhook for notifications (leave empty to disable)
discord_webhook: %q

# Optical drives are found automatically.

thresholds:
  movie_min_minutes: 60     # Minimum duration to treat a title as a movie
  episode_min_minutes: 18   # Minimum duration for TV episode titles

makemkv:
  binary_path: "makemkvcon"
  # The MakeMKV license key is stored in ~/.MakeMKV/settings.conf, not here.

handbrake:
  binary_path: "HandBrakeCLI"
%s
  threads: 0   # CPU cores HandBrake may use (0 = all)

  # With no preset set, mkvauto inspects each movie and picks encoder
  # settings for it. Set preset_file / preset_name to use your own instead.
  bluray:
    preset_file: ""
    audio_languages: ["eng"]
    subtitle_languages: ["eng"]

  dvd:
    preset_file: ""
    audio_languages: ["eng"]
    subtitle_languages: ["eng"]

  uhd4k:
    preset_file: ""
    audio_languages: ["eng"]
    subtitle_languages: ["eng"]

# Set to true to skip transcoding and keep the raw MKV for that disc type.
skip_encoding:
  bluray: false
  dvd: false
  uhd4k: false

tmdb:
  enabled: false
  api_key: ""   # Free key from https://www.themoviedb.org/
`

	content := fmt.Sprintf(template, encodedDir, rawDir, discordWebhook, presetsDirLine)
	return os.WriteFile(path, []byte(content), 0644)
}
