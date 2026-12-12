package profile

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Test clips: short sections of a raw rip kept after the raw is gone, so a
// change to the selector can be tried on every film worked on so far, not
// only the one in front of us (mkvauto clips). The video is copied as it
// is on the disc (no re-encode, so the film's real noise and compression
// stay), without audio or subtitles, one file per film.
const (
	// ClipSections is how many sections of a film are kept, spread from
	// 5% to 95% of its length.
	ClipSections = 10
	// ClipSeconds is the length of each section (the cut starts at the
	// keyframe at or before the spot, so a section is a little longer).
	ClipSeconds = 15
)

// ClipsDir is where the test clips live: $MKVAUTO_CLIPS, else
// $XDG_DATA_HOME/mkvauto/clips (~/.local/share/mkvauto/clips).
func ClipsDir() string {
	if dir := os.Getenv("MKVAUTO_CLIPS"); dir != "" {
		return dir
	}
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "mkvauto", "clips")
}

// ClipsPath is the clips file of a movie (named after its folder or raw
// file, without the " - Raw" ending).
func ClipsPath(name string) string {
	name = strings.TrimSuffix(strings.TrimSuffix(filepath.Base(name), ".mkv"), " - Raw")
	return filepath.Join(ClipsDir(), name+".mkv")
}

// SaveClips copies ClipSections sections of the raw rip src into dst, one
// Matroska file. An existing dst is kept (reported false), so a film's
// clips are cut once from its raw, whenever that runs.
func SaveClips(ctx context.Context, src, dst string,
	step func(done float64)) (bool, error) {
	if _, err := os.Stat(dst); err == nil {
		return false, nil
	}
	info, err := probe(ctx, src)
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return false, err
	}
	work, err := os.MkdirTemp(filepath.Dir(dst), ".clips-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(work)
	var list strings.Builder
	for index := range ClipSections {
		step(float64(index) / ClipSections)
		at := info.Duration * (0.05 + 0.9*float64(index)/(ClipSections-1))
		part := filepath.Join(work, fmt.Sprintf("part-%02d.mkv", index))
		if _, err := run(ctx, 5*time.Minute, "ffmpeg", "-v", "error", "-y",
			"-ss", fmt.Sprintf("%.2f", at), "-i", src, "-avoid_negative_ts", "make_zero",
			"-t", fmt.Sprint(ClipSeconds), "-map", "0:v:0", "-c", "copy",
			"-an", "-sn", part); err != nil {
			return false, fmt.Errorf("cut section %d: %w", index+1, err)
		}
		fmt.Fprintf(&list, "file '%s'\n", part)
	}
	step(1)
	listFile := filepath.Join(work, "list.txt")
	if err := os.WriteFile(listFile, []byte(list.String()), 0o644); err != nil {
		return false, err
	}
	tmp := dst + ".part.mkv"
	if _, err := run(ctx, 10*time.Minute, "ffmpeg", "-v", "error", "-y",
		"-fflags", "+genpts", "-f", "concat", "-safe", "0", "-i", listFile, "-c", "copy", tmp); err != nil {
		os.Remove(tmp)
		return false, fmt.Errorf("join the sections: %w", err)
	}
	return true, os.Rename(tmp, dst)
}
