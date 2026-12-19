package profile

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ClipManifest says which film a clips file came from, so a tune can name
// it and a clip is never taken for another version of the same title. It
// sits beside the clips as <film>.json.
type ClipManifest struct {
	Version int    `json:"version"`
	Film    string `json:"film"`
	// Source is the raw file the clips were cut from; RawBytes its size
	// and RawHash the SHA-256 of its first MiB.
	Source   string `json:"source,omitempty"`
	RawBytes int64  `json:"raw_bytes,omitempty"`
	RawHash  string `json:"raw_hash,omitempty"`
	// Sections are the times (seconds) of the sections in the raw, each
	// Seconds long.
	Sections []float64 `json:"sections,omitempty"`
	Seconds  int       `json:"seconds"`
	Codec    string    `json:"codec,omitempty"`
	Width    int       `json:"width,omitempty"`
	Height   int       `json:"height,omitempty"`
	// Category is the film's class from the analysis ("HD, animation,
	// heavy grain"), when known.
	Category string    `json:"category,omitempty"`
	Saved    time.Time `json:"saved"`
}

// ManifestPath is the manifest of the clips file at clip.
func ManifestPath(clip string) string {
	return strings.TrimSuffix(clip, filepath.Ext(clip)) + ".json"
}

// LoadManifest reads the manifest of a clips file; none gives (nil, nil).
func LoadManifest(clip string) (*ClipManifest, error) {
	data, err := os.ReadFile(ManifestPath(clip))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var m ClipManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("read %s: %w", ManifestPath(clip), err)
	}
	return &m, nil
}

// WriteManifest writes the manifest of the clips file at clip, cut from
// the raw file src (read for its size, the hash of its first MiB, its
// codec and picture size).
func WriteManifest(ctx context.Context, clip, src, category string) error {
	m := ClipManifest{Version: 1, Seconds: ClipSeconds, Category: category,
		Film:   strings.TrimSuffix(filepath.Base(clip), filepath.Ext(clip)),
		Source: filepath.Base(src), Saved: time.Now()}
	info, err := probe(ctx, src)
	if err != nil {
		return err
	}
	m.Codec, m.Width, m.Height = info.Codec, info.Width, info.Height
	for index := range ClipSections {
		m.Sections = append(m.Sections, info.Duration*(0.05+0.9*float64(index)/(ClipSections-1)))
	}
	if m.RawBytes, m.RawHash, err = fingerprint(src); err != nil {
		return err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(ManifestPath(clip), data, 0o644)
}

// fingerprint is a file's size and the SHA-256 of its first MiB.
func fingerprint(path string) (int64, string, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		return 0, "", err
	}
	hash := sha256.New()
	if _, err := io.CopyN(hash, file, 1<<20); err != nil && err != io.EOF {
		return 0, "", err
	}
	return stat.Size(), hex.EncodeToString(hash.Sum(nil)), nil
}
