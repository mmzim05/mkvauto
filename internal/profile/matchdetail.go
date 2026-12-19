package profile

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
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
	detailCandidates = 24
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
	trial, rawTotal, cleanup, err := prepareTrial(ctx, handbrake, path, analysis,
		settings, tuning, nil, progress)
	if err != nil || trial == nil {
		return err
	}
	defer func() { err = errors.Join(err, cleanup()) }()
	base := settings.Quality
	start, warmWhy := warmStart(analysis, base)
	plan := loop{Start: start,
		Lowest: base - detailMaxDrop, Highest: math.Min(base+detailMaxRise, detailCeiling),
		Target: 1, Attempts: tuning.Attempts, MinGain: detailMinGain,
		MinSaving: kneeSaving}
	// Earlier films of this category came out this much bigger or smaller
	// than their clips predicted: aim the goal at the corrected size.
	factor, films := SizeFactor(settings.Class)
	plan.Goal = int64(float64(rawTotal) * (1 - tuning.MinSaving) / factor)
	avoided := applyLedger(&plan, settings)
	best, trials, stop, err := search(ctx, plan, trial.measure)
	if err != nil {
		return err
	}
	settings.Quality = best.X
	settings.Reasons = append(settings.Reasons, warmWhy)
	settings.Reasons = append(settings.Reasons, avoided...)
	settings.Reasons = append(settings.Reasons,
		trial.reason(start, best, trials, stop, rawTotal, tuning.MinSaving))
	trial.noteFailures(settings, trials)
	trial.fitBudget(ctx, tuning, analysis, settings)
	if best.Estimate > 0 {
		settings.SizeEstimate = best.Estimate
		settings.PredictedBytes = int64(float64(best.Estimate) * factor)
		settings.Reasons = append(settings.Reasons, predictionReason(settings, rawTotal, factor, films))
	}
	return nil
}

// predictionReason says the size the encode is expected to have and how
// sure that is.
func predictionReason(settings *Settings, rawTotal int64, factor float64, films int) string {
	text := fmt.Sprintf("expected size of the encode: %.1f GB (%.0f%% smaller than the raw), from the clips weighted by the share of the film each stands for (%s)",
		float64(settings.PredictedBytes)/1e9, saving(rawTotal, settings.PredictedBytes),
		difficultySummary(settings.Spots))
	if films >= calibrationMin {
		return text + fmt.Sprintf("; corrected by x%.2f, the median error of the last %d %s films",
			factor, films, SizeCategory(settings.Class))
	}
	return text + "; not yet corrected (fewer than 3 earlier films of its category)"
}

// applyLedger narrows the search by what the ledger knows is bad for this
// film's class, and returns a reason line for each finding that did.
func applyLedger(plan *loop, settings *Settings) []string {
	k, err := Ledger()
	if err != nil {
		return []string{"the knowledge ledger could not be read (" + err.Error() + "): no constraints applied"}
	}
	var lines []string
	for _, f := range k.constrain(plan, settings.Encoder, settings.Class) {
		lines = append(lines, fmt.Sprintf("avoided CRF %g to %g for %s: %s (%s, %s)",
			f.From, f.To, f.Category, f.Problem, f.ID, f.Date))
	}
	return lines
}

// noteFailures records the lowest CRF that failed a floor as a candidate
// for the ledger (never a ledger entry by itself).
func (trial *detailTrial) noteFailures(settings *Settings, trials []Trial) {
	var lowest *Trial
	for i := range trials {
		if trials[i].Loss > 1 && (lowest == nil || trials[i].X < lowest.X) {
			lowest = &trials[i]
		}
	}
	if lowest == nil {
		return
	}
	m := trial.scores[lowest.X]
	category := ""
	if c := categoriesOf(settings.Class); len(c) > 0 {
		category = c[0]
	}
	RecordCandidate(Finding{
		ID:        fmt.Sprintf("candidate-%s-crf%g-%s", strings.ReplaceAll(settings.Class, " ", "-"), lowest.X, time.Now().Format("20060102-150405")),
		Parameter: "crf", From: lowest.X, To: 63, Encoder: settings.Encoder,
		Category: category, Verdict: "bad",
		Problem: trial.thresholds.Binding(m) + " over its limit",
		Evidence: fmt.Sprintf("%s: detail loss %.1f%%, softness %.1f%%, VMAF %.1f (1%% low %.1f), banding %.2f over %.2f",
			settings.Class, 100*m.Detail, 100*m.Softness, m.VMAF, m.Low, m.Cambi, m.SourceCambi),
		Date: time.Now().Format("2006-01-02")})
}

// RawSizes says what the whole raw file is when the file tuned is only a
// sample of it (a clips file): its size, how much of it the encode copies
// and its length, so a trial's estimate is of the whole encode.
type RawSizes struct {
	Total    int64
	NonVideo int64
	Duration float64
}

// prepareTrial finds the busiest places of the film, cuts them as lossless
// clips and measures what the trials are judged against. It returns nil
// for a file with no busy place. The cleanup removes the work folder.
func prepareTrial(ctx context.Context, handbrake, path string, analysis *Analysis,
	settings *Settings, tuning Tuning, raw *RawSizes, progress Step) (
	*detailTrial, int64, func() error, error) {
	dir, err := os.MkdirTemp(filepath.Dir(path), grainWorkDir)
	if err != nil {
		return nil, 0, nil, fmt.Errorf("detail work folder: %w", err)
	}
	cleanup := func() error { return os.RemoveAll(dir) }
	fail := func(err error) (*detailTrial, int64, func() error, error) {
		return nil, 0, nil, errors.Join(err, cleanup())
	}
	progress("Finding the busiest places", 0)
	spots, err := difficultySpots(ctx, path, analysis.Duration, max((tuning.Spots+1)/2, 3))
	if err != nil || len(spots) == 0 {
		return nil, 0, nil, errors.Join(err, cleanup())
	}
	for _, s := range spots {
		settings.Spots = append(settings.Spots, Spot{At: s.At, Kind: s.Kind, Weight: s.Weight})
	}
	trial := &detailTrial{handbrake: handbrake, dir: dir, settings: settings,
		progress: progress, thresholds: tuning.Thresholds, attempts: tuning.Attempts}
	trial.spots = spots
	if err := trial.cut(ctx, path, spots); err != nil {
		return fail(err)
	}
	if err := trial.sourceBaselines(ctx); err != nil {
		return fail(err)
	}
	trial.duration = analysis.Duration
	if raw != nil {
		trial.duration, trial.nonVideo = raw.Duration, raw.NonVideo
		return trial, raw.Total, cleanup, nil
	}
	rawTotal, err := trial.rawSizes(ctx, path)
	if err != nil {
		return fail(err)
	}
	return trial, rawTotal, cleanup, nil
}

// CurvePoint is one CRF's trial scores, for finding where the floors and
// the saving goals lie on a film.
type CurvePoint struct {
	CRF      float64
	Measures Measures
	Score    float64
	// Estimate is the estimated size of the whole encode; Saving its
	// percent below the raw.
	Estimate int64
	Saving   float64
	Binding  string
}

// Curve trial-encodes the busiest places at each CRF and scores every one:
// the whole curve at once, from which the CRF for any saving goal can be
// read (the loop finds the same by searching). raw describes the whole raw
// file when path is only a sample of it.
func Curve(ctx context.Context, handbrake, path string, analysis *Analysis,
	settings *Settings, tuning Tuning, crfs []float64, raw *RawSizes,
	progress Step) ([]CurvePoint, error) {
	tuning = tuning.withDefaults()
	tuning.Attempts = len(crfs)
	trial, rawTotal, cleanup, err := prepareTrial(ctx, handbrake, path, analysis,
		settings, tuning, raw, progress)
	if err != nil || trial == nil {
		return nil, err
	}
	defer cleanup()
	points := make([]CurvePoint, 0, len(crfs))
	for _, crf := range crfs {
		t, err := trial.measure(ctx, crf)
		if err != nil {
			return nil, err
		}
		m := trial.scores[crf]
		points = append(points, CurvePoint{CRF: crf, Measures: m, Score: t.Loss,
			Estimate: t.Estimate, Saving: saving(rawTotal, t.Estimate),
			Binding: trial.thresholds.Binding(m)})
	}
	return points, nil
}

// detailTrial is the clips of the busiest places and the trial encodes
// made of them.
type detailTrial struct {
	handbrake  string
	dir        string
	settings   *Settings
	progress   Step
	clips      []string
	spots      []weightedSpot // one per clip: its difficulty and weight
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
	// score encodes and scores one clip (scoreClip when nil) and parallel is
	// how many clips run at once: a runner that spreads clips over other
	// machines sets both (see scoreClips).
	score    func(ctx context.Context, index int, quality float64) (clipScore, error)
	parallel int
}

// cut cuts a lossless clip at each of the places.
func (trial *detailTrial) cut(ctx context.Context, path string, spots []weightedSpot) error {
	for index, spot := range spots {
		at := spot.At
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

// clipScore is what one trial encode of one clip scored against the
// lossless clip: plain numbers, so a worker on another machine can send
// them back.
type clipScore struct {
	Size                        int64
	Detail, Edges, XPSNR, Cambi float64
	VMAF                        []float64
}

// scoreClip encodes clip index at quality and scores the encode.
func (trial *detailTrial) scoreClip(ctx context.Context, index int, quality float64) (clipScore, error) {
	clip := trial.clips[index]
	out := filepath.Join(trial.dir, fmt.Sprintf("detail-%d-q%g.mkv", index, quality))
	defer os.Remove(out)
	if err := detailEncode(ctx, trial.handbrake, clip, out, trial.settings, quality); err != nil {
		return clipScore{}, err
	}
	var score clipScore
	var err error
	if score.Detail, err = compareDetail(ctx, clip, out, grainMatchSeconds, 4); err != nil {
		return clipScore{}, err
	}
	scored, err := libvmafFrames(ctx, clip, out)
	if err != nil {
		return clipScore{}, err
	}
	score.VMAF, score.Cambi = scored.vmaf, scored.cambi
	if score.Edges, err = edgeEnergy(ctx, out); err != nil {
		return clipScore{}, err
	}
	if score.XPSNR, err = xpsnrOf(ctx, clip, out, Crop{}, 0, 0); err != nil {
		return clipScore{}, err
	}
	if info, statErr := os.Stat(out); statErr == nil {
		score.Size = info.Size()
	}
	return score, nil
}

// scoreClips scores every clip at quality, up to trial.parallel at a time
// (1 when unset; the encoders already use every core of a machine, so more
// only helps when the runner puts clips on other machines). The scores are
// returned in clip order whatever order they finish in, so the combined
// result does not depend on how many ran at once.
func (trial *detailTrial) scoreClips(ctx context.Context, quality float64) ([]clipScore, error) {
	run := trial.score
	if run == nil {
		run = trial.scoreClip
	}
	scores := make([]clipScore, len(trial.clips))
	width := max(trial.parallel, 1)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	next, done := 0, 0
	for range min(width, len(trial.clips)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				mu.Lock()
				index := next
				next++
				failed := firstErr != nil
				mu.Unlock()
				if index >= len(trial.clips) || failed {
					return
				}
				score, err := run(ctx, index, quality)
				mu.Lock()
				if err != nil && firstErr == nil {
					firstErr = err
					cancel()
				}
				scores[index] = score
				done++
				finished := done
				mu.Unlock()
				trial.progress(fmt.Sprintf("Encoder tuning: tried CRF %g on %d of %d spots",
					quality, finished, len(trial.clips)),
					0.1+0.9*(float64(trial.tries*len(trial.clips)+finished))/float64(trial.attempts*len(trial.clips)))
			}
		}()
	}
	wg.Wait()
	return scores, firstErr
}

// measure encodes the clips at quality and scores them against the
// thresholds: the trial's loss is the Score, 1 being at the limit.
func (trial *detailTrial) measure(ctx context.Context, quality float64) (Trial, error) {
	scores, err := trial.scoreClips(ctx, quality)
	if err != nil {
		return Trial{}, err
	}
	trial.tries++
	m, sizes := trial.combine(scores)
	if trial.scores == nil {
		trial.scores = map[float64]Measures{}
	}
	trial.scores[quality] = m
	var size int64
	for _, n := range sizes {
		size += n
	}
	return Trial{X: quality, Loss: trial.thresholds.Score(m), Size: size,
		Estimate: trial.estimate(sizes)}, nil
}

// combine turns the clips' scores into the trial's measures: the VMAF mean
// and XPSNR weighted by the share of the film each clip stands for, the
// floors against blur from the hard clips only, banding from every clip.
func (trial *detailTrial) combine(scores []clipScore) (Measures, []int64) {
	var detail, soft, cambi, meanSum, weightSum, xpsnrSum float64
	var frames []float64
	var hard int
	for index := range scores {
		if trial.isHard(index) {
			hard++
		}
	}
	sizes := make([]int64, len(scores))
	for index, score := range scores {
		sizes[index] = score.Size
		weight := trial.weight(index)
		clipMean, _ := meanAndLow(score.VMAF)
		meanSum += weight * clipMean
		xpsnrSum += weight * score.XPSNR
		weightSum += weight
		if trial.isHard(index) {
			detail += score.Detail / float64(hard)
			soft += softness(trial.sourceEdges[index], score.Edges) / float64(hard)
			frames = append(frames, score.VMAF...)
		}
		cambi = math.Max(cambi, score.Cambi)
	}
	_, low := meanAndLow(frames)
	return Measures{Detail: detail, VMAF: meanSum / weightSum, Low: low, Cambi: cambi,
		SourceCambi: trial.sourceCambi, Softness: soft, XPSNR: xpsnrSum / weightSum}, sizes
}

// kneeSaving is the share of size a step up must save per CRF to be worth
// it: below it a climb has stopped paying.
const kneeSaving = 0.02

// weight is the share of the film clip index stands for; clips with no
// difficulty (a trial built without spots) count equally.
func (trial *detailTrial) weight(index int) float64 {
	if index < len(trial.spots) && trial.spots[index].Weight > 0 {
		return trial.spots[index].Weight
	}
	return 1 / float64(len(trial.clips))
}

// isHard says a clip's floors are judged: the hard ones, or every clip when
// none is marked.
func (trial *detailTrial) isHard(index int) bool {
	for _, spot := range trial.spots {
		if spot.Kind == difficultyHard {
			return index < len(trial.spots) && trial.spots[index].Kind == difficultyHard
		}
	}
	return true
}

// estimate is the size of the whole encode from the clips' sizes: their
// bytes a second weighted by the share of the film each stands for, times
// the film's length, plus what is copied.
func (trial *detailTrial) estimate(sizes []int64) int64 {
	weights := make([]float64, len(sizes))
	for i := range weights {
		weights[i] = trial.weight(i)
	}
	video := weightedSize(sizes, weights, grainMatchSeconds, trial.duration)
	if video == 0 {
		return 0
	}
	return video + trial.nonVideo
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
		lines[i] = fmt.Sprintf("CRF %g: detail loss %.1f%%, softness %.1f%%, VMAF %.1f (1%% low %.1f), XPSNR %.1f dB, banding %.2f over %.2f, %.0f%% smaller than the raw (%s)",
			t.X, 100*m.Detail, 100*m.Softness, m.VMAF, m.Low, m.XPSNR, m.Cambi, m.SourceCambi,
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
	return fmt.Sprintf("encoder tuning of the CRF on %d places of the film, easy to hard (%s; floors judged on the hard ones; goal: %.0f%% smaller than the raw): started at CRF %g; %s; chose %s, about %.1f GB for the film (%.0f%% smaller than the raw): %s",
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
	return detailEncodeWith(ctx, handbrake, clip, out, settings, quality, detailPreset)
}

// detailEncodeWith is detailEncode at an encoder preset, with extra
// HandBrake arguments.
func detailEncodeWith(ctx context.Context, handbrake, clip, out string,
	settings *Settings, quality float64, preset string, extra ...string) error {
	args := []string{"-i", clip, "-o", out, "--crop-mode", "none",
		"-f", "av_mkv", "-e", settings.Encoder, "-q", fmt.Sprintf("%g", quality),
		"--encoder-preset", preset, "--vfr", "-a", "none", "-s", "none"}
	args = append(args, extra...)
	if options := withoutGrainOptions(settings.Options); options != "" {
		args = append(args, "--encopts", options)
	}
	args = append(args, settings.combArgs()...)
	if _, err := run(ctx, grainMatchTimeout, handbrake, args...); err != nil {
		return fmt.Errorf("trial encode: %w", err)
	}
	return nil
}

// difficultySpots are the clips to cut: a frame at each of
// detailCandidates places is scored by the source's own detail energy and
// chooseByDifficulty picks count places across the film's difficulty.
func difficultySpots(ctx context.Context, path string, duration float64, count int) ([]weightedSpot, error) {
	var samples []candidate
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
		samples = append(samples, candidate{at, detail})
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return chooseByDifficulty(samples, duration, count), nil
}

func abs(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}

// RawSizesOf reads a raw file's sizes for Curve: the whole file, what is
// not its video (copied by the encode) and its length.
func RawSizesOf(ctx context.Context, raw string) (*RawSizes, error) {
	info, err := os.Stat(raw)
	if err != nil {
		return nil, err
	}
	video, err := videoBytes(ctx, raw)
	if err != nil {
		return nil, err
	}
	analysis, err := probe(ctx, raw)
	if err != nil {
		return nil, err
	}
	return &RawSizes{Total: info.Size(), NonVideo: max(info.Size()-video, 0),
		Duration: analysis.Duration}, nil
}
