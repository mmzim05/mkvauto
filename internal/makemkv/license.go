package makemkv

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// IsActivated returns true when MakeMKV can run without a license error.
// It first checks settings.conf for a stored key (fast path), then falls back
// to actually running makemkvcon to detect the evaluation/trial state, because
// MakeMKV works normally during the trial period even without an explicit key.
func IsActivated() bool {
	// Fast path: a key is already stored — assume it's valid.
	key, _ := GetCurrentKey()
	if key != "" {
		return true
	}

	// No stored key — probe makemkvcon directly to see if it's still usable.
	return probeActivation()
}

// probeActivation runs a harmless makemkvcon command and checks whether its
// output contains any license-expired / registration-required messages.
func probeActivation() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "makemkvcon", "-r", "--noscan", "info", "disc:999")
	out, _ := cmd.CombinedOutput()
	return !containsLicenseError(string(out))
}

func containsLicenseError(output string) bool {
	lower := strings.ToLower(output)
	return strings.Contains(lower, "evaluation period has ended") ||
		strings.Contains(lower, "time-limited") ||
		strings.Contains(lower, "not registered") ||
		strings.Contains(lower, "registration required") ||
		strings.Contains(lower, "trial has expired")
}

// GetCurrentKey reads the license key from ~/.MakeMKV/settings.conf.
// Returns an empty string (no error) when the file or key is absent.
func GetCurrentKey() (string, error) {
	settingsPath, err := settingsFilePath()
	if err != nil {
		return "", err
	}

	data, err := os.ReadFile(settingsPath)
	if err != nil {
		// File doesn't exist yet — that's fine, just means no key is set.
		return "", nil
	}

	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "app_Key") {
			parts := strings.SplitN(line, "=", 2)
			if len(parts) == 2 {
				key := strings.TrimSpace(parts[1])
				key = strings.Trim(key, "\"")
				return key, nil
			}
		}
	}

	return "", nil
}

// SetKey writes the given license key to ~/.MakeMKV/settings.conf,
// replacing any existing app_Key entry. The key is never stored in
// the application config file.
func SetKey(key string) error {
	key = strings.TrimSpace(key)
	if !licenseKeyPattern.MatchString(key) {
		return fmt.Errorf("not a MakeMKV registration key (those start " +
			"with T- or M-); a disc decryption key goes in a KEYDB.cfg " +
			"(\"Add key file\")")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("cannot determine home directory: %w", err)
	}

	settingsDir := filepath.Join(home, ".MakeMKV")
	if err := os.MkdirAll(settingsDir, 0755); err != nil {
		return fmt.Errorf("cannot create MakeMKV settings directory: %w", err)
	}

	settingsPath := filepath.Join(settingsDir, "settings.conf")

	// Preserve all existing settings except app_Key
	var lines []string
	if data, err := os.ReadFile(settingsPath); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if !strings.HasPrefix(strings.TrimSpace(line), "app_Key") {
				lines = append(lines, line)
			}
		}
	}

	lines = append(lines, fmt.Sprintf("app_Key = \"%s\"", key))

	return os.WriteFile(settingsPath, []byte(strings.Join(lines, "\n")), 0644)
}

// licenseKeyPattern matches a MakeMKV beta (T-) or purchased (M-) key. It
// also keeps quotes and line breaks out of settings.conf.
var licenseKeyPattern = regexp.MustCompile(`^[TM]-[!#-~]+$`)

func settingsFilePath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot determine home directory: %w", err)
	}
	return filepath.Join(home, ".MakeMKV", "settings.conf"), nil
}
