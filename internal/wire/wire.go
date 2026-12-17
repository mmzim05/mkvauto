// Package wire holds what the main server and its encode workers both
// speak: the job a worker is given and the checksum of a transferred file.
package wire

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"

	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/profile"
)

// Job kinds: a worker encodes a movie, or detects its encoder settings.
const (
	JobEncode = ""
	JobDetect = "detect"
)

// Job is what a worker needs to encode one queue item, or to detect its
// settings (Kind JobDetect, with Hints).
type Job struct {
	ID         string        `json:"id"`
	Kind       string        `json:"kind,omitempty"`
	Title      string        `json:"title"`
	SourceName string        `json:"source_name"`
	SourceSize int64         `json:"source_size"`
	PresetFile string        `json:"preset_file"`
	PresetName string        `json:"preset_name,omitempty"`
	DiscType   disk.DiscType `json:"disc_type"`
	AudioLangs []string      `json:"audio_langs,omitempty"`
	SubLangs   []string      `json:"subtitle_langs,omitempty"`
	OutputExt  string        `json:"output_ext"`
	// Settings are the encoder settings chosen by the profile selector.
	Settings *profile.Settings `json:"profile,omitempty"`
	// Threads is the core limit chosen for this worker in the window; 0
	// leaves the worker's own default.
	Threads int `json:"threads,omitempty"`
	// Foreground: the worker runs the job at normal priority, not adaptive.
	Foreground bool `json:"foreground,omitempty"`
	// Hints are the facts a settings detection needs from the server.
	Hints *profile.Hints `json:"hints,omitempty"`
}

// FileSHA256 returns the SHA-256 and the size of the file at path: both
// ends of an upload compute it to check the file arrived whole.
func FileSHA256(path string) (string, int64, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", 0, fmt.Errorf("open %s: %w", path, err)
	}
	defer file.Close()
	hash := sha256.New()
	size, err := io.Copy(hash, file)
	if err != nil {
		return "", 0, fmt.Errorf("read %s: %w", path, err)
	}
	return hex.EncodeToString(hash.Sum(nil)), size, nil
}
