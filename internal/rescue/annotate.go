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
	origin, err := j.filmStart()
	if err != nil {
		return err
	}
	chapters, err := j.chapters()
	if err != nil {
		return err
	}
	gaps := j.result.Gaps.Gaps
	for i := range gaps {
		gap := &gaps[i]
		gap.FilmAt = gap.DiscAt - origin
		gap.Chapter = chapters.At(gap.DiscAt)
		gap.Bytes = j.missingBytes(gap.pair)
		if gap.DecodeErrors, err = j.decodeErrors(ctx, gap.JoinedAt); err != nil {
			return err
		}
	}
	return nil
}

// filmStart is where the film starts on the disc's timeline: the playlist's
// start for a film of several clips, else the clip's first entry point.
func (j *job) filmStart() (float64, error) {
	if j.playlist != nil {
		return 0, nil
	}
	first := j.result.Streams[0]
	points := j.points[first.Clip]
	if len(points) == 0 {
		return 0, fmt.Errorf("report: the film has no entry points")
	}
	return points[0].Time + first.Shift, nil
}

// missingBytes is how much of the stream the gap before ripped stretch
// number pair leaves out: the rest of one clip's stream and the start of
// the next one's when the gap spans clips.
func (j *job) missingBytes(pair int) int64 {
	before, after := j.ripped[pair-1].Segment, j.ripped[pair].Segment
	if before.Clip == after.Clip {
		return after.Range.Start - before.Range.End
	}
	return j.streamSize(before.Clip) - before.Range.End + after.Range.Start
}

// streamSize is the size of a clip's stream file, 0 when it cannot be read.
func (j *job) streamSize(clip string) int64 {
	info, err := os.Stat(j.stream(clip).File)
	if err != nil {
		return 0
	}
	return info.Size()
}

// chapters reads the chapters of the film: the title's playlist when the
// film plays several clips, else from the playlist that names the film's
// stream and has the most of them (the feature's own).
func (j *job) chapters() (Chapters, error) {
	if j.playlist != nil {
		chapters, err := PlaylistChapters(j.playlist)
		if err != nil {
			return nil, fmt.Errorf("report: %w", err)
		}
		return chapters, nil
	}
	clip := j.result.Streams[0].Clip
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
