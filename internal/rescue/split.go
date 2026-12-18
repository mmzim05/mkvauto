package rescue

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Segment is a clean stretch of the stream, written to its own file.
type Segment struct {
	Path  string `json:"path"`
	Range Range  `json:"range"`
	// Clip is the clip it is cut from (its stream file's name).
	Clip string `json:"clip,omitempty"`
}

// Parts is what Split made of a stream.
type Parts struct {
	Segments []Segment `json:"segments"`
	// Skipped lists clean stretches too small to rip; they count as lost.
	Skipped []Range `json:"skipped"`
}

// Split writes each clean stretch between the damaged ranges (sorted, and
// inside the stream) to dir as segment-NN.m2ts. A stretch under minSize
// bytes is skipped.
func Split(src string, damage []Range, dir string, minSize int64) (Parts, error) {
	info, err := os.Stat(src)
	if err != nil {
		return Parts{}, fmt.Errorf("split: %w", err)
	}
	var parts Parts
	next := int64(0)
	stretches := make([]Range, 0, len(damage)+1)
	for _, bad := range damage {
		stretches = append(stretches, Range{Start: next, End: bad.Start})
		next = bad.End
	}
	stretches = append(stretches, Range{Start: next, End: info.Size()})
	for _, stretch := range stretches {
		switch {
		case stretch.Size() <= 0:
		case stretch.Size() < minSize:
			parts.Skipped = append(parts.Skipped, stretch)
		default:
			path := filepath.Join(dir,
				fmt.Sprintf("segment-%02d.m2ts", len(parts.Segments)+1))
			if err := copyRange(src, path, stretch); err != nil {
				return Parts{}, err
			}
			parts.Segments = append(parts.Segments,
				Segment{Path: path, Range: stretch})
		}
	}
	return parts, nil
}

// copyRange writes the bytes of src inside stretch to a new file.
func copyRange(src, dest string, stretch Range) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("copy %v of %s: %w", stretch, src, err)
	}
	defer in.Close()
	out, err := os.Create(dest)
	if err != nil {
		return fmt.Errorf("copy %v of %s: %w", stretch, src, err)
	}
	defer func() {
		if closeErr := out.Close(); err == nil && closeErr != nil {
			err = fmt.Errorf("copy %v of %s: %w", stretch, src, closeErr)
		}
	}()
	section := io.NewSectionReader(in, stretch.Start, stretch.Size())
	if _, err := io.Copy(out, section); err != nil {
		return fmt.Errorf("copy %v of %s: %w", stretch, src, err)
	}
	return nil
}
