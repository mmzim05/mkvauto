package rescue

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
)

// ripped is a clean stretch MakeMKV turned into an mkv file.
type ripped struct {
	Segment Segment
	MKV     string
}

// ripSegments rips each clean stretch from a copy of the disc's folders
// that holds only that stretch of the film stream. A stretch MakeMKV
// cannot rip is lost and listed in the result. Finished rips are kept, so
// a second run only rips what is missing.
func (j *job) ripSegments(ctx context.Context) error {
	segments := j.result.Parts.Segments
	for i, segment := range segments {
		j.progress(PhaseRip, float64(i)/float64(len(segments)), nil)
		mkv, err := j.ripSegment(ctx, i+1, segment)
		if err != nil {
			return err
		}
		if mkv == "" {
			j.result.Failed = append(j.result.Failed, segment)
			continue
		}
		j.ripped = append(j.ripped, ripped{Segment: segment, MKV: mkv})
	}
	if len(j.ripped) == 0 {
		return fmt.Errorf("rip segments: MakeMKV could not rip any clean stretch")
	}
	return nil
}

// ripSegment returns the mkv of one stretch, or "" when MakeMKV made none.
func (j *job) ripSegment(ctx context.Context, number int, segment Segment) (string, error) {
	base := filepath.Join(j.plan.Dir, "rip", fmt.Sprintf("%02d", number))
	folder, out := filepath.Join(base, "disc"), filepath.Join(base, "out")
	if mkv := firstMKV(out); mkv != "" {
		return mkv, nil
	}
	if err := os.RemoveAll(base); err != nil {
		return "", fmt.Errorf("rip segment %d: %w", number, err)
	}
	if err := j.segmentFolder(folder, segment); err != nil {
		return "", fmt.Errorf("rip segment %d: %w", number, err)
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return "", fmt.Errorf("rip segment %d: %w", number, err)
	}
	_, runErr := j.runner.Run(ctx, "makemkvcon", "-r", "--progress=-stdout",
		"mkv", "file:"+folder, strconv.Itoa(j.plan.Title), out)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	mkv := firstMKV(out)
	if mkv == "" {
		// MakeMKV fails a segment its own way; the lost stretch is
		// reported, and the recovery goes on without it.
		j.result.Warnings = append(j.result.Warnings, fmt.Sprintf(
			"MakeMKV could not rip bytes %d to %d of %s: %v",
			segment.Range.Start, segment.Range.End,
			filepath.Base(j.result.Film), runErr))
	}
	return mkv, nil
}

// segmentFolder links the disc's folders into folder, with the segment in
// place of the film stream.
func (j *job) segmentFolder(folder string, segment Segment) error {
	film := j.result.Film
	err := filepath.WalkDir(j.backup(), func(path string, entry fs.DirEntry, err error) error {
		if err != nil || path == film {
			return err
		}
		relative, err := filepath.Rel(j.backup(), path)
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return os.MkdirAll(filepath.Join(folder, relative), 0o755)
		}
		return os.Link(path, filepath.Join(folder, relative))
	})
	if err != nil {
		return err
	}
	relative, err := filepath.Rel(j.backup(), film)
	if err != nil {
		return err
	}
	return os.Link(segment.Path, filepath.Join(folder, relative))
}

// firstMKV returns the first mkv file in dir, or "".
func firstMKV(dir string) string {
	files, err := filepath.Glob(filepath.Join(dir, "*.mkv"))
	if err != nil || len(files) == 0 {
		return ""
	}
	return files[0]
}
