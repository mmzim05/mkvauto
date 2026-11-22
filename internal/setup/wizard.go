package setup

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// RunWizard runs the first-time setup wizard in the terminal (before the TUI starts).
// It checks for missing dependencies, prompts for required config values, and writes
// the config file to configPath.
func RunWizard(configPath string) error {
	fmt.Println()
	fmt.Println("╔══════════════════════════════════════════╗")
	fmt.Println("║        mkvauto — First-time Setup        ║")
	fmt.Println("╚══════════════════════════════════════════╝")
	fmt.Println()
	fmt.Printf("Config will be created at: %s\n\n", configPath)

	// --- Step 1: Ensure dependencies ---
	fmt.Println("Checking for required dependencies…")
	if err := CheckAndInstallDeps(); err != nil {
		return fmt.Errorf("dependency check failed: %w", err)
	}
	fmt.Println("All dependencies found.")
	fmt.Println()

	// --- Step 2: Gather config values ---
	rawDir := promptRequired("Directory for raw ripped MKV files (e.g. ~/Videos/raw)", "")
	encodedDir := promptRequired("Directory for encoded/transcoded files (e.g. ~/Videos/encoded)", "")

	discordWebhook := promptOptional("Discord webhook URL (optional, press Enter to skip)", "")

	drivePath := promptOptional("Optical drive device path", "/dev/sr0")

	presetsDir := promptOptional("HandBrake presets directory (optional, press Enter to skip)", "")

	// --- Step 3: Write config file ---
	if err := os.MkdirAll(filepath.Dir(configPath), 0755); err != nil {
		return fmt.Errorf("cannot create config directory: %w", err)
	}

	if err := WriteDefaultConfig(configPath, rawDir, encodedDir, discordWebhook, drivePath, presetsDir); err != nil {
		return fmt.Errorf("cannot write config file: %w", err)
	}

	fmt.Println()
	fmt.Printf("Config saved to %s\n", configPath)
	fmt.Println("You can edit it at any time (press S in the TUI to open it).")
	fmt.Println()

	return nil
}

// ConfigExists returns true if a readable config file exists at path.
func ConfigExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// promptRequired keeps asking until the user enters a non-empty value.
func promptRequired(label, defaultVal string) string {
	for {
		if defaultVal != "" {
			fmt.Printf("%s [%s]: ", label, defaultVal)
		} else {
			fmt.Printf("%s: ", label)
		}
		answer := readLine()
		answer = strings.TrimSpace(answer)
		if answer == "" {
			answer = defaultVal
		}
		if answer != "" {
			return answer
		}
		fmt.Println("  This field is required.")
	}
}

// promptOptional shows a prompt and returns the user's input or the default value.
func promptOptional(label, defaultVal string) string {
	if defaultVal != "" {
		fmt.Printf("%s [%s]: ", label, defaultVal)
	} else {
		fmt.Printf("%s: ", label)
	}
	answer := strings.TrimSpace(readLine())
	if answer == "" {
		return defaultVal
	}
	return answer
}

// WriteDefaultConfig writes a commented config file with the given values.
func WriteDefaultConfig(path, rawDir, encodedDir, discordWebhook, drivePath, presetsDir string) error {
	// Build presets_dir line
	presetsDirLine := `  presets_dir: ""`
	if presetsDir != "" {
		presetsDirLine = fmt.Sprintf(`  presets_dir: "%s"`, presetsDir)
	}

	template := `# mkvauto configuration
# Edit this file to customise behaviour.
# Press S inside the TUI to open it in your default editor.

# Directory where raw ripped MKV files are stored. Each disc gets a subfolder.
raw_dir: %q

# Directory where encoded/transcoded files are stored. Each disc gets a subfolder.
encoded_dir: %q

# Discord webhook for notifications (leave empty to disable)
discord_webhook: %q

drive:
  path: %q
  # For multiple drives, replace the line above with:
  # paths:
  #   - "/dev/sr0"
  #   - "/dev/sr1"

thresholds:
  movie_min_minutes: 60     # Minimum duration to treat a title as a movie
  episode_min_minutes: 18   # Minimum duration for TV episode titles

makemkv:
  binary_path: "makemkvcon"
  # No license key stored here — the TUI will prompt you if MakeMKV is not activated.

handbrake:
  binary_path: "HandBrakeCLI"
%s
  threads: 0   # CPU cores HandBrake may use (0 = all)

  # Create presets in the HandBrake GUI, export them as JSON, and set preset_file below.
  bluray:
    preset_file: ""   # e.g. "bluray.json"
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

	content := fmt.Sprintf(template, rawDir, encodedDir, discordWebhook, drivePath, presetsDirLine)
	return os.WriteFile(path, []byte(content), 0644)
}
