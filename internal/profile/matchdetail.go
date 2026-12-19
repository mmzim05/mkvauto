package profile

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
)

// MatchDetail is the first of two steps that tune the encode on trial
// clips: it picks the quality (CRF) that keeps the film's fine detail,
// judged on the busiest places of the film with no grain handling at all
// (the second step, MatchGrain, then adds the grain at that quality). Each
// step has one question and one measure, so a change to one cannot throw
// the other off.
//
// The film's busiest places are found from a frame at each of
// detailCandidates spots; the best detailSpots, kept apart, are cut as
// lossless clips and encoded at the film's quality and then lower, until
// the encode loses no more than detailTarget of the clips' fine detail,
// a step gains less than detailMinGain of the loss (a lower quality then
// only keeps the disc's noise: Robin Hood loses 2.5% at CRF 26 and 2.0% at
// CRF 12 for 2.7 times the size) or the quality has fallen detailMaxDrop.
// Measured on Taken (1.3% lost at CRF 26) and Robin Hood (2.5%); a film
// that loses more at its CRF, and gains from a lower one, gets it lowered.
const (
	detailCandidates = 16
	detailSpots      = 4
	detailPreset     = "6"
	detailStep       = 2.0
	detailMaxDrop    = 8.0
	detailTarget     = 0.02
	detailMinGain    = 0.08
)

// MatchDetail lowers settings.Quality until the trial encodes keep the
// film's fine detail (see above). It leaves clips and settings with no
// room alone, and adds a reason either way.
func MatchDetail(ctx context.Context, handbrake, path string, analysis *Analysis,
	settings *Settings, progress Step) (err error) {
	if analysis.Clip || analysis.Duration < 60 {
		return nil
	}
	dir, err := os.MkdirTemp(filepath.Dir(path), grainWorkDir)
	if err != nil {
		return fmt.Errorf("detail work folder: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()

	progress("Finding the busiest places", 0)
	spots, err := busiestSpots(ctx, path, analysis.Duration)
	if err != nil || len(spots) == 0 {
		return err
	}
	for _, at := range spots {
		settings.Spots = append(settings.Spots, Spot{At: at, Kind: "busy"})
	}
	trial := &detailTrial{handbrake: handbrake, dir: dir, settings: settings,
		progress: progress}
	if err := trial.cut(ctx, path, spots); err != nil {
		return err
	}

	start := settings.Quality
	quality := start
	current, err := trial.loss(ctx, quality)
	if err != nil {
		return err
	}
	first := current
	for current > detailTarget && start-quality < detailMaxDrop {
		next := quality - detailStep
		value, err := trial.loss(ctx, next)
		if err != nil {
			return err
		}
		if current-value < detailMinGain*current {
			break
		}
		quality, current = next, value
	}
	settings.Quality = quality
	settings.Reasons = append(settings.Reasons,
		detailReason(start, quality, first, current, len(trial.clips)))
	return nil
}

// detailTrial is the clips of the busiest places and the trial encodes
// made of them.
type detailTrial struct {
	handbrake string
	dir       string
	settings  *Settings
	progress  Step
	clips     []string
	tries     int
}

// cut cuts a lossless clip at each of the places.
func (trial *detailTrial) cut(ctx context.Context, path string, spots []float64) error {
	for index, at := range spots {
		trial.progress(fmt.Sprintf("Cutting detail spot %d of %d", index+1, len(spots)),
			0.1*float64(index)/float64(len(spots)))
		clip := filepath.Join(trial.dir, fmt.Sprintf("detail-%d.mkv", index))
		if _, err := run(ctx, grainMatchTimeout, "ffmpeg", "-v", "error",
			"-ss", strconv.FormatFloat(at, 'f', 2, 64), "-i", path,
			"-t", strconv.Itoa(grainMatchSeconds), "-map", "0:v:0",
			"-c:v", "ffv1", "-level", "3", "-an", "-sn", "-dn", clip); err != nil {
			return fmt.Errorf("cut detail spot: %w", err)
		}
		trial.clips = append(trial.clips, clip)
	}
	return nil
}

// loss is the mean detail the encodes at quality lose over the clips.
func (trial *detailTrial) loss(ctx context.Context, quality float64) (float64, error) {
	maxTries := int(detailMaxDrop/detailStep) + 1
	total := 0.0
	for index, clip := range trial.clips {
		trial.progress(fmt.Sprintf("Trying quality %g on detail spot %d of %d",
			quality, index+1, len(trial.clips)),
			0.1+0.9*float64(trial.tries*len(trial.clips)+index)/float64(maxTries*len(trial.clips)))
		out := filepath.Join(trial.dir, fmt.Sprintf("detail-%d-q%g.mkv", index, quality))
		if err := detailEncode(ctx, trial.handbrake, clip, out, trial.settings, quality); err != nil {
			return 0, err
		}
		value, err := compareDetail(ctx, clip, out, grainMatchSeconds, 4)
		os.Remove(out)
		if err != nil {
			return 0, err
		}
		total += value
	}
	trial.tries++
	return total / float64(len(trial.clips)), nil
}

// detailReason says what MatchDetail did: start is the quality before,
// quality the one chosen; first and current are the detail lost at each.
func detailReason(start, quality, first, current float64, clips int) string {
	switch {
	case quality == start && first <= detailTarget:
		return fmt.Sprintf(
			"fine detail: CRF %g loses %.0f%% of the detail on the film's %d busiest places (limit %.0f%%)",
			start, 100*first, clips, 100*detailTarget)
	case quality == start:
		return fmt.Sprintf(
			"fine detail: CRF %g loses %.0f%% of the detail on the film's %d busiest places, over the %.0f%% limit, but a lower CRF gains under %.0f%% of that: kept",
			start, 100*first, clips, 100*detailTarget, 100*detailMinGain)
	}
	return fmt.Sprintf(
		"fine detail: CRF %g lost %.0f%% of the detail on the film's %d busiest places; CRF %g loses %.0f%% (limit %.0f%%)",
		start, 100*first, clips, quality, 100*current, 100*detailTarget)
}

// detailEncode is a trial encode of a clip at quality, without grain
// handling, uncropped so it lines up with the clip.
func detailEncode(ctx context.Context, handbrake, clip, out string,
	settings *Settings, quality float64) error {
	args := []string{"-i", clip, "-o", out, "--crop-mode", "none",
		"-f", "av_mkv", "-e", settings.Encoder, "-q", fmt.Sprintf("%g", quality),
		"--encoder-preset", detailPreset, "--vfr", "-a", "none", "-s", "none"}
	if options := withoutGrainOptions(settings.Options); options != "" {
		args = append(args, "--encopts", options)
	}
	if settings.Deinterlace {
		args = append(args, "--comb-detect", "--decomb")
	}
	if _, err := run(ctx, grainMatchTimeout, handbrake, args...); err != nil {
		return fmt.Errorf("trial encode: %w", err)
	}
	return nil
}

// busiestSpots are the places of a film of duration seconds with the most
// fine detail: a frame at each of detailCandidates places is judged by the
// source's own detail energy, and the best detailSpots at least a twentieth
// of the film apart are kept, in film order.
func busiestSpots(ctx context.Context, path string, duration float64) ([]float64, error) {
	type spot struct{ at, detail float64 }
	var spots []spot
	for index := range detailCandidates {
		at := duration * (0.05 + 0.9*(float64(index)+0.5)/detailCandidates)
		reader, err := openFrames(ctx, path, at, 0.5, 1)
		if err != nil {
			return nil, err
		}
		frame, err := reader.next()
		if err != nil {
			return nil, reader.fail(err)
		}
		if frame == nil {
			reader.close()
			continue
		}
		_, detail := detailFrame(frame, frame, reader.width, reader.height)
		reader.fail(errors.New("one frame is enough"))
		spots = append(spots, spot{at, detail})
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	sort.Slice(spots, func(i, j int) bool { return spots[i].detail > spots[j].detail })
	var kept []float64
	for _, s := range spots {
		apart := true
		for _, k := range kept {
			if abs(s.at-k) < duration/20 {
				apart = false
			}
		}
		if apart && s.detail > 0 {
			kept = append(kept, s.at)
		}
		if len(kept) == detailSpots {
			break
		}
	}
	sort.Float64s(kept)
	return kept, nil
}

func abs(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}
