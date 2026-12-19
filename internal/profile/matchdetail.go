package profile

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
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
	detailPreset     = "6"
	detailMaxDrop    = 8.0
	// detailMaxRise is how far above the film's base CRF the search may go
	// (CRF 23 to 31 halved a clean animation's size for 2 VMAF); the base
	// plus it is capped at detailCeiling.
	detailMaxRise = 8.0
	detailCeiling = 40.0
	detailMinGain = 0.08
)

// MatchDetail is the encoder tuning of the CRF, a feedback loop (tuneloop.go):
// it trial-encodes the film's busiest places at a CRF, scores the encodes
// against the lossless clips (the detail lost, VMAF mean and 1% low, banding)
// by tuning.Thresholds, and lets the trials so far pick the next CRF, up as
// well as down, until the highest CRF that meets the thresholds is bracketed,
// a step down gains too little, or tuning.Attempts encodes are spent. It
// leaves clips and short files alone and adds the trials as reasons.
func MatchDetail(ctx context.Context, handbrake, path string, analysis *Analysis,
	settings *Settings, tuning Tuning, progress Step) (err error) {
	if analysis.Clip || analysis.Duration < 60 {
		return nil
	}
	tuning = tuning.withDefaults()
	dir, err := os.MkdirTemp(filepath.Dir(path), grainWorkDir)
	if err != nil {
		return fmt.Errorf("detail work folder: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()

	progress("Finding the busiest places", 0)
	spots, err := busiestSpots(ctx, path, analysis.Duration, max((tuning.Spots+1)/2, 2))
	if err != nil || len(spots) == 0 {
		return err
	}
	for _, at := range spots {
		settings.Spots = append(settings.Spots, Spot{At: at, Kind: "busy"})
	}
	trial := &detailTrial{handbrake: handbrake, dir: dir, settings: settings,
		progress: progress, thresholds: tuning.Thresholds, attempts: tuning.Attempts}
	if err := trial.cut(ctx, path, spots); err != nil {
		return err
	}
	if err := trial.sourceBaselines(ctx); err != nil {
		return err
	}
	trial.duration = analysis.Duration
	rawTotal, err := trial.rawSizes(ctx, path)
	if err != nil {
		return err
	}
	start := settings.Quality
	best, trials, stop, err := search(ctx, loop{Start: start,
		Lowest: start - detailMaxDrop, Highest: math.Min(start+detailMaxRise, detailCeiling),
		Target: 1, Attempts: tuning.Attempts, MinGain: detailMinGain,
		MinSaving: kneeSaving, Goal: int64(float64(rawTotal) * (1 - tuning.MinSaving))},
		trial.measure)
	if err != nil {
		return err
	}
	settings.Quality = best.X
	settings.Reasons = append(settings.Reasons,
		trial.reason(start, best, trials, stop, rawTotal, tuning.MinSaving))
	return nil
}

// detailTrial is the clips of the busiest places and the trial encodes
// made of them.
type detailTrial struct {
	handbrake  string
	dir        string
	settings   *Settings
	progress   Step
	clips      []string
	tries      int
	attempts   int
	thresholds Thresholds
	// sourceCambi is the worst banding of the clips themselves, sourceEdges
	// the edge strength of each clip, duration the film's length (for the
	// size of the whole encode).
	sourceCambi float64
	sourceEdges []float64
	duration    float64
	// nonVideo is what the encode copies from the raw (audio, subtitles):
	// the size of the whole encode is its video's estimate plus this.
	nonVideo int64
	scores   map[float64]Measures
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

// sourceBaselines measures what the clips have themselves: the banding
// (only what the encode adds counts against the threshold) and the edge
// strength the softness is judged against.
func (trial *detailTrial) sourceBaselines(ctx context.Context) error {
	for _, clip := range trial.clips {
		m, err := libvmafFrames(ctx, clip, clip)
		if err != nil {
			return err
		}
		trial.sourceCambi = math.Max(trial.sourceCambi, m.cambi)
		edges, err := edgeEnergy(ctx, clip)
		if err != nil {
			return err
		}
		trial.sourceEdges = append(trial.sourceEdges, edges)
	}
	return nil
}

// measure encodes the clips at quality and scores them against the
// thresholds: the trial's loss is the Score, 1 being at the limit.
func (trial *detailTrial) measure(ctx context.Context, quality float64) (Trial, error) {
	var detail, soft, cambi float64
	var frames []float64
	var size int64
	for index, clip := range trial.clips {
		trial.progress(fmt.Sprintf("Trying quality %g on detail spot %d of %d",
			quality, index+1, len(trial.clips)),
			0.1+0.9*float64(trial.tries*len(trial.clips)+index)/float64(trial.attempts*len(trial.clips)))
		out := filepath.Join(trial.dir, fmt.Sprintf("detail-%d-q%g.mkv", index, quality))
		if err := detailEncode(ctx, trial.handbrake, clip, out, trial.settings, quality); err != nil {
			return Trial{}, err
		}
		value, err := compareDetail(ctx, clip, out, grainMatchSeconds, 4)
		var scored frameMetrics
		var edges float64
		if err == nil {
			scored, err = libvmafFrames(ctx, clip, out)
		}
		if err == nil {
			edges, err = edgeEnergy(ctx, out)
		}
		if info, statErr := os.Stat(out); statErr == nil {
			size += info.Size()
		}
		os.Remove(out)
		if err != nil {
			return Trial{}, err
		}
		detail += value / float64(len(trial.clips))
		soft += softness(trial.sourceEdges[index], edges) / float64(len(trial.clips))
		frames = append(frames, scored.vmaf...)
		cambi = math.Max(cambi, scored.cambi)
	}
	trial.tries++
	mean, low := meanAndLow(frames)
	m := Measures{Detail: detail, VMAF: mean, Low: low, Cambi: cambi,
		SourceCambi: trial.sourceCambi, Softness: soft}
	if trial.scores == nil {
		trial.scores = map[float64]Measures{}
	}
	trial.scores[quality] = m
	return Trial{X: quality, Loss: trial.thresholds.Score(m), Size: size,
		Estimate: trial.estimate(size)}, nil
}

// kneeSaving is the share of size a step up must save per CRF to be worth
// it: below it a climb has stopped paying.
const kneeSaving = 0.02

// estimate is the size of the whole encode from the clips' sizes: their
// bytes a second times the film's length, plus what is copied.
func (trial *detailTrial) estimate(clipBytes int64) int64 {
	seconds := float64(len(trial.clips) * grainMatchSeconds)
	if seconds <= 0 || trial.duration <= 0 {
		return 0
	}
	return int64(float64(clipBytes)/seconds*trial.duration) + trial.nonVideo
}

// rawSizes reads the raw file's size and how much of it is not its video,
// which the encode copies; it returns the file's size.
func (trial *detailTrial) rawSizes(ctx context.Context, path string) (int64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	video, err := videoBytes(ctx, path)
	if err != nil {
		return 0, err
	}
	trial.nonVideo = max(info.Size()-video, 0)
	return info.Size(), nil
}

// videoBytes is the bytes the first video stream of a file takes, from its
// packets.
func videoBytes(ctx context.Context, path string) (int64, error) {
	out, err := run(ctx, grainMatchTimeout, "ffprobe", "-v", "error", "-select_streams",
		"v:0", "-show_entries", "packet=size", "-of", "csv=p=0", path)
	if err != nil {
		return 0, fmt.Errorf("size of the video: %w", err)
	}
	var total int64
	for _, line := range strings.Fields(string(out)) {
		if n, err := strconv.ParseInt(strings.TrimSuffix(line, ","), 10, 64); err == nil {
			total += n
		}
	}
	return total, nil
}

// reason says what MatchDetail did: the trials, the thresholds, the saving
// reached against the goal and why it stopped.
func (trial *detailTrial) reason(start float64, best Trial, trials []Trial, stop string,
	rawTotal int64, goal float64) string {
	lines := make([]string, len(trials))
	for i, t := range trials {
		m := trial.scores[t.X]
		verdict := "fails " + trial.thresholds.Binding(m)
		if t.Loss <= 1 {
			verdict = "passes"
		}
		lines[i] = fmt.Sprintf("CRF %g: detail loss %.1f%%, softness %.1f%%, VMAF %.1f (1%% low %.1f), banding %.2f over %.2f, %.0f%% smaller than the raw (%s)",
			t.X, 100*m.Detail, 100*m.Softness, m.VMAF, m.Low, m.Cambi, m.SourceCambi,
			saving(rawTotal, t.Estimate), verdict)
	}
	chosen := "CRF " + strconv.FormatFloat(best.X, 'g', -1, 64)
	why := stop
	switch {
	case best.Loss > 1:
		chosen += " (nothing met the thresholds: the least loss)"
	case 100*goal > saving(rawTotal, best.Estimate)+0.5:
		why = fmt.Sprintf("saving %.0f%%, below the %.0f%% goal, because of %s",
			saving(rawTotal, best.Estimate), 100*goal,
			trial.limiting(trials, best))
	}
	return fmt.Sprintf("encoder tuning of the CRF on the film's %d busiest places (%s; goal: %.0f%% smaller than the raw): started at CRF %g; %s; chose %s, about %.1f GB for the film (%.0f%% smaller than the raw): %s",
		len(trial.clips), trial.thresholds.describe(), 100*goal, start,
		strings.Join(lines, "; "), chosen, float64(best.Estimate)/1e9,
		saving(rawTotal, best.Estimate), why)
}

// limiting names the measure that stopped the climb above best: the worst
// of the nearest failing trial, else the ceiling.
func (trial *detailTrial) limiting(trials []Trial, best Trial) string {
	var nearest *Trial
	for i := range trials {
		if trials[i].Loss > 1 && trials[i].X > best.X && (nearest == nil || trials[i].X < nearest.X) {
			nearest = &trials[i]
		}
	}
	if nearest == nil {
		return "the highest CRF the loop allows or the attempts spent"
	}
	return trial.thresholds.Binding(trial.scores[nearest.X])
}

// saving is how many percent smaller than raw an estimate is.
func saving(raw, estimate int64) float64 {
	if raw <= 0 {
		return 0
	}
	return 100 * (1 - float64(estimate)/float64(raw))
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
// of the film apart are kept (count of them), in film order.
func busiestSpots(ctx context.Context, path string, duration float64, count int) ([]float64, error) {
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
		if len(kept) == count {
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
