package setup

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ConfigExists returns true if a readable config file exists at path.
func ConfigExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Defaults are the values a first-run config starts with.
type Defaults struct {
	RawDir     string   // rip staging
	EncodedDir string   // library root
	Drives     []string // optical drives
}

// EnsureConfig writes a config file with sensible defaults if there is
// none, without asking anything: every value can be changed later in
// Settings. Unset defaults become folders under ~/Videos and the optical
// drives found on this machine.
func EnsureConfig(path string, d Defaults) (created bool, err error) {
	if ConfigExists(path) {
		return false, nil
	}
	home, _ := os.UserHomeDir()
	if d.RawDir == "" {
		d.RawDir = filepath.Join(home, "Videos", "mkvauto-staging")
	}
	if d.EncodedDir == "" {
		d.EncodedDir = filepath.Join(home, "Videos", "mkvauto")
	}
	if len(d.Drives) == 0 {
		d.Drives = DetectDrives()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return false, fmt.Errorf("cannot create config directory: %w", err)
	}
	if err := WriteDefaultConfig(path, d.RawDir, d.EncodedDir, "", d.Drives, ""); err != nil {
		return false, fmt.Errorf("cannot write config file: %w", err)
	}
	return true, nil
}

// DetectDrives lists the optical drives (/dev/sr0, /dev/sr1, ...) on this
// machine, or /dev/sr0 when none is connected yet.
func DetectDrives() []string {
	drives, _ := filepath.Glob("/dev/sr[0-9]*")
	sort.Strings(drives)
	if len(drives) == 0 {
		return []string{"/dev/sr0"}
	}
	return drives
}

// WriteDefaultConfig writes a commented config file with the given values.
func WriteDefaultConfig(path, rawDir, encodedDir, discordWebhook string, drives []string, presetsDir string) error {
	presetsDirLine := `  presets_dir: ""`
	if presetsDir != "" {
		presetsDirLine = fmt.Sprintf(`  presets_dir: %q`, presetsDir)
	}
	var driveLines strings.Builder
	driveLines.WriteString("drive:\n  paths:\n")
	for _, d := range drives {
		fmt.Fprintf(&driveLines, "    - %q\n", d)
	}

	template := `# mkvauto configuration
# Most of this can be changed in Settings inside the app.

# Directory where ripped discs are staged while MakeMKV works.
raw_dir: %q

# Library: movies are stored under <encoded_dir>/Movies/<name>/.
encoded_dir: %q

# Discord webhook for notifications (leave empty to disable)
discord_webhook: %q

%s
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

	content := fmt.Sprintf(template, rawDir, encodedDir, discordWebhook, driveLines.String(), presetsDirLine)
	return os.WriteFile(path, []byte(content), 0644)
}
