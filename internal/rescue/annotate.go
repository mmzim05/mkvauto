package rescue

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// decodeWindow is how much of the joined film is decoded around a join.
const decodeWindow = 10

// annotate tells about each gap what a person wants to know: where it is
// by the film's clock, which chapter, how much of the stream is missing,
// and whether the join decodes cleanly.
func (j *job) annotate(ctx context.Context) error {
	if len(j.points) == 0 {
		return fmt.Errorf("report: the film has no entry points")
	}
	origin := j.points[0].Time
	chapters, err := j.chapters()
	if err != nil {
		return err
	}
	gaps := j.result.Gaps.Gaps
	for i := range gaps {
		gap := &gaps[i]
		gap.FilmAt = gap.DiscAt - origin
		gap.Chapter = chapters.At(gap.DiscAt)
		gap.Bytes = j.ripped[i+1].Segment.Range.Start - j.ripped[i].Segment.Range.End
		if gap.DecodeErrors, err = j.decodeErrors(ctx, gap.JoinedAt); err != nil {
			return err
		}
	}
	return nil
}

// chapters reads the chapters of the film from the playlist that names
// the film's stream and has the most of them (the feature's own).
func (j *job) chapters() (Chapters, error) {
	clip := strings.TrimSuffix(filepath.Base(j.result.Film), filepath.Ext(j.result.Film))
	files, err := filepath.Glob(filepath.Join(j.backup(), "BDMV", "PLAYLIST", "*.mpls"))
	if err != nil {
		return nil, fmt.Errorf("report: %w", err)
	}
	var best Chapters
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("report: %w", err)
		}
		found, err := ParseChapters(data, clip)
		if err != nil {
			j.result.Warnings = append(j.result.Warnings,
				fmt.Sprintf("playlist %s was not read: %v", filepath.Base(file), err))
			continue
		}
		if len(found) > len(best) {
			best = found
		}
	}
	return best, nil
}

// decodeErrors decodes the picture around a join in the joined film and
// counts the errors ffmpeg prints.
func (j *job) decodeErrors(ctx context.Context, joinedAt float64) (int, error) {
	from := max(joinedAt-decodeWindow/2, 0)
	out, err := j.runner.Run(ctx, "ffmpeg", "-v", "error", "-ss",
		strconv.FormatFloat(from, 'f', 3, 64), "-t", strconv.Itoa(decodeWindow),
		"-i", j.result.Joined, "-map", "0:v:0", "-f", "null", "-")
	if err != nil {
		return 0, fmt.Errorf("decode around %.1f s: %w", joinedAt, err)
	}
	count := 0
	for _, line := range strings.Split(string(out), "\n") {
		if strings.TrimSpace(line) != "" {
			count++
		}
	}
	return count, nil
}
