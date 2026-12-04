package profile

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mmzim/mkvauto/internal/tools"
)

// A grainy film's grain is kept one of two ways, chosen by trying both on
// short clips from the samples with the most plain dark area:
//
//  1. Grain table (preferred, smaller): SVT-AV1 denoises the film and codes
//     the clean picture, and grav1synth writes a grain table measured from
//     the film itself (the source against the denoised encode) into the
//     finished file, so players draw the film's own grain back on.
//     Measured 2026-11-28 on a Flyboys clip: 3437 kbps against 5320 kbps
//     (-35%) for keeping the real grain, with grain 4.91/3.58 (fine/coarse)
//     against the source's 5.17/3.96. SVT-AV1's own table on the same
//     denoised encode gave 5.14/3.04: too fine, hence grav1synth.
//     Denoising also takes fine detail the grain cannot bring back, so a
//     denoise strength is used only if the picture under the grain stays
//     close to the kept-grain encode's (grainDetailLoss: SSIM error of
//     both against the source, grain smoothed away with hqdn3d). Measured
//     2026-12-02 on two Flyboys clips against the kept-grain encode:
//     film-grain-denoise at film-grain=17 lost 20-24% more structure
//     (softer brick and faces, seen on the finished film), 8 lost 4-8%
//     and 4 under 1%; they saved 23-45%, 14-35% and 7-17%. Weaker
//     strengths are tried in turn (denoiseLevels).
//  2. Real grain plus synthesis (when no grav1synth runs, denoising
//     blurs the picture, or the table fits the film worse): the encoder
//     keeps what grain it can and film-grain tops it up. The level is
//     tuned like the table's strength (tuneLevel): 16 for Passion of the
//     Christ (4.82/4.71 against 4.78/4.85) and 14-16 for Flyboys.
//     Synthesis can level off below the source (Interstellar 4K reached
//     97% at 20 and 24), which the plateau stop catches.
//
// Both are tuned as a feedback loop: try, measure the grain against the
// spots' own, correct, try again; it stops once the error is within the
// tolerance, when a pass gains less than tuningPlateau on the best one, or
// after the passes the tuning allows, and keeps the best pass.
//
// Preset 8 gives the same grain as preset 4 (5.48/3.89 against 5.42/4.02),
// so the trial encodes use it.
const (
	grainMatchMin     = 0.5  // fine grain below this is not worth matching
	grainLevelMax     = 50   // strongest film-grain level
	grainLevelStep    = 8    // the second try's step from the first
	tuningPlateau     = 0.02 // a pass that gains less than this on the best ends tuning
	grainTableFine    = 0.2  // largest fine grain error a table may have
	grainTableCoarse  = 0.25 // largest coarse grain (grain size) error
	grainDenoiseMin   = 4    // weakest denoising used for a grain table
	grainDetailLoss   = 0.10 // largest extra structure error denoising may add
	grainMatchSeconds = 4    // length of each trial clip
	grainMatchPreset  = "8"  // trial encodes only measure grain; speed is free
	grainMatchTimeout = 40 * time.Minute
	randomSpotTries   = 4 // random places tried for a spot with plain dark area
)

// trialClip is a short lossless cut of the film and its grain.
type trialClip struct {
	path  string
	at    float64 // where in the film (seconds)
	grain Grain
	// denoised is its trial encode with the chosen denoising, once made.
	denoised string
}

// grainTrial runs the trial encodes for one film.
type grainTrial struct {
	handbrake string
	dir       string // work folder beside the film (big clips, not /tmp)
	settings  *Settings
	base      string // encoder options without grain settings
	clips     []trialClip
	progress  Step
	path      string  // the film
	duration  float64 // seconds
	tuning    Tuning
	cuts      int // clips cut so far, for unique names
	// done and total count the units of work (a clip cut, a trial encode,
	// a grain measure) for the progress bar.
	done, total int
}

// at reports the work starting now and counts units of it as done.
func (trial *grainTrial) at(text string, units int) {
	trial.progress(text, min(float64(trial.done)/float64(trial.total), 1))
	trial.done += units
}

// MatchGrain chooses how the encode keeps the film's grain (see above) and
// sets settings to it. handbrake is the HandBrakeCLI binary; progress is
// told each step, for the card. It leaves settings alone for clips and for
// films without grain, and adds a reason either way.
func MatchGrain(ctx context.Context, handbrake, path string, analysis *Analysis,
	tuning Tuning, settings *Settings, progress Step) (err error) {
	tuning = tuning.withDefaults()
	if analysis.Clip || len(analysis.GrainClips) == 0 ||
		analysis.Grain.Fine < grainMatchMin {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, grainMatchTimeout)
	defer cancel()
	dir, err := os.MkdirTemp(filepath.Dir(path), grainWorkDir)
	if err != nil {
		return fmt.Errorf("grain work folder: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()

	// Each clip: a cut, then for the grain table two trial encodes, a
	// measure and a check.
	// The first spots are the samples with the most plain dark area, where
	// grain measures best; random spots make up the rest.
	trial := &grainTrial{handbrake: handbrake, dir: dir, settings: settings,
		base: withoutGrainOptions(settings.Options), progress: progress,
		path: path, duration: analysis.Duration, tuning: tuning,
		total: 5 * tuning.Spots}
	for _, at := range analysis.GrainClips[:min(len(analysis.GrainClips), tuning.Spots)] {
		trial.at(fmt.Sprintf("Cutting grain spot %d of %d", len(trial.clips)+1,
			tuning.Spots), 1)
		clip, err := trial.cut(ctx, path, at, trial.nextClip())
		if err != nil {
			return err
		}
		if clip.grain.Blocks > 0 && clip.grain.Fine > 0 {
			trial.clips = append(trial.clips, clip)
		}
	}
	for len(trial.clips) < tuning.Spots {
		trial.at(fmt.Sprintf("Cutting grain spot %d of %d", len(trial.clips)+1,
			tuning.Spots), 1)
		clip, ok, err := trial.randomClip(ctx)
		if err != nil {
			return err
		}
		if !ok {
			break
		}
		trial.clips = append(trial.clips, clip)
	}
	if len(trial.clips) == 0 {
		return nil
	}
	// Per clip: a kept-grain encode, a measure and a check; each denoise
	// strength tried adds an encode.
	trial.total = trial.done + 3*len(trial.clips)

	var table *tableChoice
	grav1synth, findErr := tools.Grav1synth()
	if findErr == nil {
		var err error
		table, err = trial.tryGrainTable(ctx, grav1synth)
		if err != nil {
			settings.Reasons = append(settings.Reasons,
				"grain table failed ("+err.Error()+"); using the encoder's grain instead")
		}
		if table != nil && table.matches() {
			table.apply(settings)
			return nil
		}
	} else {
		settings.Reasons = append(settings.Reasons,
			"no grav1synth ("+findErr.Error()+"); using the encoder's grain instead of a grain table")
	}
	// No table within the bounds: the encoder's grain synthesis, unless a
	// table came closer to the film's grain (the best fit wins).
	synthesis, err := trial.matchSynthesis(ctx)
	if table == nil || errors.Is(err, context.Canceled) {
		return err
	}
	if err != nil || table.fit.score() <= synthesis.score() {
		table.apply(settings)
		if err != nil {
			settings.Reasons = append(settings.Reasons, fmt.Sprintf(
				"encoder grain could not be matched (%v): the grain table is the best fit", err))
		} else {
			settings.Reasons = append(settings.Reasons, fmt.Sprintf(
				"best fit: the grain table (off %.0f%% fine, %.0f%% coarse) beats the encoder's grain (off %.0f%% fine, %.0f%% coarse)",
				table.fit.fine*100, table.fit.coarse*100, synthesis.fine*100, synthesis.coarse*100))
		}
		return nil
	}
	settings.Reasons = append(settings.Reasons, fmt.Sprintf(
		"best fit: the encoder's grain (off %.0f%% fine, %.0f%% coarse) beats the grain table (off %.0f%% fine, %.0f%% coarse)",
		synthesis.fine*100, synthesis.coarse*100, table.fit.fine*100, table.fit.coarse*100))
	return nil
}

// tableChoice is a tuned grain table and the encoder options it goes with.
type tableChoice struct {
	options, table, reason string
	fit                    tableFit
}

// matches reports whether the table brings back the film's grain within
// the bounds a table is taken at without comparing.
func (c *tableChoice) matches() bool {
	return c.fit.fine <= grainTableFine && c.fit.coarse <= grainTableCoarse
}

func (c *tableChoice) apply(settings *Settings) {
	settings.Options = c.options
	settings.GrainTable = c.table
	settings.Reasons = append(settings.Reasons, c.reason)
}

// cut makes a lossless clip of the film at at, so the trial encodes and the
// grain table diff see exactly the same frames.
func (trial *grainTrial) cut(ctx context.Context, path string, at float64,
	index int) (trialClip, error) {
	clip := trialClip{at: at,
		path: filepath.Join(trial.dir, fmt.Sprintf("clip-%d.mkv", index))}
	_, err := run(ctx, grainMatchTimeout, "ffmpeg", "-v", "error",
		"-ss", strconv.FormatFloat(at, 'f', 2, 64), "-i", path,
		"-t", strconv.Itoa(grainMatchSeconds), "-map", "0:v:0",
		"-c:v", "ffv1", "-level", "3", "-an", "-sn", "-dn", clip.path)
	if err != nil {
		return clip, fmt.Errorf("cut grain sample: %w", err)
	}
	clip.grain, _, err = measureGrain(ctx, clip.path, 0, grainMatchSeconds, 4)
	if err != nil {
		return clip, fmt.Errorf("measure grain sample: %w", err)
	}
	return clip, nil
}

// tryGrainTable encodes the clips denoised, measures a grain table with
// grav1synth and tunes its strength on the spots. It returns the table and
// how close it comes to the source's grain, or nil when denoising would
// blur the picture.
func (trial *grainTrial) tryGrainTable(ctx context.Context,
	grav1synth string) (*tableChoice, error) {
	levels := denoiseLevels(estimateGrainLevel(trial.clips[0].grain.Fine))
	// The clips with the real grain kept: the detail to hold and the size
	// to compare with.
	var keptKbps, keptErr float64
	for index, clip := range trial.clips {
		trial.at(fmt.Sprintf("Grain table: kept-grain trial encode %d of %d",
			index+1, len(trial.clips)), 1)
		kept := filepath.Join(trial.dir, fmt.Sprintf("kept-%d.mkv", index))
		kbps, err := trial.encode(ctx, clip.path, kept,
			joinOptions(trial.base, grainOptions(levels[0], false)))
		if err != nil {
			return nil, err
		}
		keptKbps += kbps
		loss, err := structureError(ctx, kept, clip.path)
		if err != nil {
			return nil, err
		}
		keptErr += loss
	}

	// The strongest denoising that keeps the detail.
	denoise := 0
	options := ""
	denoised := make([]string, len(trial.clips))
	var denoisedKbps float64
	var tried []string
	for _, level := range levels {
		trial.total += len(trial.clips)
		options = joinOptions(trial.base, grainOptions(level, true))
		denoisedKbps = 0
		denoisedErr := 0.0
		for index, clip := range trial.clips {
			trial.at(fmt.Sprintf("Grain table: denoised trial encode %d of %d (film-grain %d)",
				index+1, len(trial.clips), level), 1)
			denoised[index] = filepath.Join(trial.dir, fmt.Sprintf("denoised-%d-%d.mkv", level, index))
			kbps, err := trial.encode(ctx, clip.path, denoised[index], options)
			if err != nil {
				return nil, err
			}
			denoisedKbps += kbps
			loss, err := structureError(ctx, denoised[index], clip.path)
			if err != nil {
				return nil, err
			}
			denoisedErr += loss
		}
		extra := 0.0
		if keptErr > 0 {
			extra = denoisedErr/keptErr - 1
		}
		tried = append(tried, fmt.Sprintf("film-grain %d loses %.0f%%", level, max(extra, 0)*100))
		if extra <= grainDetailLoss {
			denoise = level
			break
		}
	}
	if denoise == 0 {
		trial.settings.Reasons = append(trial.settings.Reasons, fmt.Sprintf(
			"grain table: denoising blurs the picture (detail against keeping the grain: %s): using the encoder's grain",
			strings.Join(tried, ", ")))
		return nil, nil
	}

	for index := range trial.clips {
		trial.clips[index].denoised = denoised[index]
	}
	var entries []grainEntry
	for index, clip := range trial.clips {
		step := fmt.Sprintf("%d of %d", index+1, len(trial.clips))
		trial.at("Grain table: measuring the film's grain "+step, 1)
		clean := filepath.Join(trial.dir, fmt.Sprintf("clean-%d.mkv", index))
		if _, err := run(ctx, grainMatchTimeout, grav1synth, "remove",
			clip.denoised, "-o", clean, "-y"); err != nil {
			return nil, fmt.Errorf("grav1synth remove: %w", err)
		}
		table := filepath.Join(trial.dir, fmt.Sprintf("clip-%d.tbl", index))
		if _, err := run(ctx, grainMatchTimeout, grav1synth, "diff",
			clip.path, clean, "-o", table, "-y"); err != nil {
			return nil, fmt.Errorf("grav1synth diff: %w", err)
		}
		text, err := os.ReadFile(table)
		if err != nil {
			return nil, fmt.Errorf("read grain table: %w", err)
		}
		clipEntries, err := parseGrainTable(string(text))
		if err != nil {
			return nil, err
		}
		entries = append(entries, clipEntries...)
	}
	table, err := filmGrainTable(entries)
	if err != nil {
		return nil, err
	}

	best, passes, err := trial.tuneTable(ctx, grav1synth, table, options)
	if err != nil {
		return nil, err
	}
	saving := 100 * (1 - denoisedKbps/keptKbps)
	measured := fmt.Sprintf("strength x%.2f after %s; the grain at %d spots of the film is off by %.0f%% fine, %.0f%% coarse on average; "+
		"%.0f%% smaller than keeping the real grain", best.scale,
		strings.Join(passes, ", "), len(trial.clips), best.fine*100,
		best.coarse*100, saving)
	return &tableChoice{options: options, table: scaleGrainTable(table, best.scale),
		fit: best, reason: fmt.Sprintf(
			"grain table: the encoder denoises (film-grain=%d; detail against keeping the grain: %s) and grav1synth writes the film's own grain into the encode (%s)",
			denoise, strings.Join(tried, ", "), measured)}, nil
}

// tableFit is how well a grain table at a strength (or an encoder grain
// level) brings back the grain of the spots: the mean error of fine and
// coarse grain, each spot weighted by how much grain it has. A plain mean
// let a nearly grainless spot rule: The Polar Express's fine 0.41 spot read
// 320% at film-grain 4 while the others were near 100%, and the tuning
// settled on film-grain 8, 53% off; weighted, film-grain 4 is 24% off.
type tableFit struct {
	scale, fine, coarse, ratio float64
	// The sums over the spots the fields are worked out from: the
	// source's grain, the encode's, and the absolute differences.
	srcFine, outFine, diffFine, srcCoarse, diffCoarse float64
}

// score is how far off the grain is, fine and coarse together.
func (f tableFit) score() float64 { return (f.fine + f.coarse) / 2 }

// add counts an encode of clip into the fit.
func (f *tableFit) add(ctx context.Context, clip trialClip, out string, _ int) error {
	grain, _, err := measureGrain(ctx, out, 0, grainMatchSeconds, 4)
	if err != nil {
		return err
	}
	f.srcFine += clip.grain.Fine
	f.outFine += grain.Fine
	f.diffFine += math.Abs(grain.Fine - clip.grain.Fine)
	if clip.grain.Coarse > 0 {
		f.srcCoarse += clip.grain.Coarse
		f.diffCoarse += math.Abs(grain.Coarse - clip.grain.Coarse)
	}
	if f.srcFine > 0 {
		f.ratio = f.outFine / f.srcFine
		f.fine = f.diffFine / f.srcFine
	}
	if f.srcCoarse > 0 {
		f.coarse = f.diffCoarse / f.srcCoarse
	}
	return nil
}

// tuneTable tunes the strength of the grain table on the film's spots:
// each pass writes the table into every spot's denoised encode, measures
// the grain against the spot's own and corrects the strength by the mean
// ratio. It stops once the mean fine grain error is within the tolerance
// or after the passes the tuning allows. Between passes most spots
// (tuningKeep) are kept, to compare with, and the rest are swapped for new
// random ones, so the strength fits the film and not a few scenes. It returns the best pass
// and a line per pass.
func (trial *grainTrial) tuneTable(ctx context.Context, grav1synth, table,
	options string) (tableFit, []string, error) {
	best := tableFit{fine: math.Inf(1), coarse: math.Inf(1)}
	scale := 1.0
	var passes []string
	for pass := 1; pass <= trial.tuning.Passes; pass++ {
		trial.total += 2 * len(trial.clips)
		fit := tableFit{scale: scale}
		scaled := scaleGrainTable(table, scale)
		for index := range trial.clips {
			clip := &trial.clips[index]
			if clip.denoised == "" {
				trial.at(fmt.Sprintf("Grain tuning pass %d: encoding new spot %d",
					pass, index+1), 1)
				clip.denoised = filepath.Join(trial.dir,
					fmt.Sprintf("denoised-spot-%d.mkv", trial.nextClip()))
				if _, err := trial.encode(ctx, clip.path, clip.denoised, options); err != nil {
					return best, passes, err
				}
			} else {
				trial.done++
			}
			trial.at(fmt.Sprintf("Grain tuning pass %d of %d: spot %d of %d",
				pass, trial.tuning.Passes, index+1, len(trial.clips)), 1)
			out := filepath.Join(trial.dir, fmt.Sprintf("restored-%d.mkv", index))
			if err := applyGrainTable(ctx, grav1synth, clip.denoised, out, scaled); err != nil {
				return best, passes, err
			}
			err := fit.add(ctx, *clip, out, len(trial.clips))
			if err := errors.Join(err, removeIfExists(out)); err != nil {
				return best, passes, fmt.Errorf("measure restored grain: %w", err)
			}
		}
		passes = append(passes, fmt.Sprintf("pass %d x%.2f off %.0f%%",
			pass, scale, fit.fine*100))
		gain := best.score() - fit.score()
		if gain > 0 {
			best = fit
		}
		if fit.fine <= trial.tuning.Tolerance || pass == trial.tuning.Passes ||
			fit.ratio <= 0 || pass > 1 && gain < tuningPlateau {
			break
		}
		// Grain grows with the table's scaling values, so the next
		// strength divides by how far off the spots were.
		scale = min(max(scale/fit.ratio, 0.2), 3)
		if err := trial.swapSpots(ctx, pass); err != nil {
			return best, passes, err
		}
	}
	return best, passes, nil
}

// swapSpots keeps a random tuningKeep of the spots and cuts new random
// ones for the rest.
func (trial *grainTrial) swapSpots(ctx context.Context, pass int) error {
	rand.Shuffle(len(trial.clips), func(i, j int) {
		trial.clips[i], trial.clips[j] = trial.clips[j], trial.clips[i]
	})
	keep := max(1, int(math.Round(tuningKeep*float64(len(trial.clips)))))
	kept := trial.clips[:keep]
	for len(kept) < len(trial.clips) {
		trial.at(fmt.Sprintf("Grain tuning pass %d: cutting a new spot", pass+1), 0)
		clip, ok, err := trial.randomClip(ctx)
		if err != nil {
			return err
		}
		if !ok {
			break
		}
		kept = append(kept, clip)
	}
	trial.clips = kept
	return nil
}

// randomClip cuts a spot at a random place in the film that has plain
// dark area to measure; ok is false when a few tries found none.
func (trial *grainTrial) randomClip(ctx context.Context) (trialClip, bool, error) {
	if trial.duration < 10*grainMatchSeconds {
		return trialClip{}, false, nil
	}
	for range randomSpotTries {
		// Leave out the titles and credits at either end.
		at := trial.duration * (0.05 + 0.85*rand.Float64())
		clip, err := trial.cut(ctx, trial.path, at, trial.nextClip())
		if err != nil {
			return clip, false, err
		}
		if clip.grain.Blocks > 0 && clip.grain.Fine > 0 {
			return clip, true, nil
		}
		if err := removeIfExists(clip.path); err != nil {
			return clip, false, err
		}
	}
	return trialClip{}, false, nil
}

// nextClip numbers a new clip.
func (trial *grainTrial) nextClip() int {
	trial.cuts++
	return trial.cuts
}

// matchSynthesis keeps the real grain and tunes the film-grain level that
// tops it up to the source's (see tuneLevel). It sets the options and
// returns how close the best level comes.
func (trial *grainTrial) matchSynthesis(ctx context.Context) (tableFit, error) {
	best := tableFit{fine: math.Inf(1), coarse: math.Inf(1)}
	var tries []levelTry
	level := estimateGrainLevel(trial.clips[0].grain.Fine)
	trial.total = trial.done + trial.tuning.Passes
	for pass := 1; pass <= trial.tuning.Passes; pass++ {
		trial.at(fmt.Sprintf("Matching encoder grain: pass %d of %d, film-grain %d",
			pass, trial.tuning.Passes, level), 1)
		fit := tableFit{scale: float64(level)}
		options := joinOptions(trial.base, grainOptions(level, false))
		for index, clip := range trial.clips {
			out := filepath.Join(trial.dir, fmt.Sprintf("synth-%d-%d.mkv", level, index))
			if _, err := trial.encode(ctx, clip.path, out, options); err != nil {
				return best, err
			}
			err := fit.add(ctx, clip, out, len(trial.clips))
			if err := errors.Join(err, removeIfExists(out)); err != nil {
				return best, fmt.Errorf("measure trial grain: %w", err)
			}
		}
		tries = append(tries, levelTry{level, fit.ratio})
		gain := best.score() - fit.score()
		if gain > 0 {
			best = fit
		}
		// The second pass only steps to learn the slope; a plateau is judged
		// from the first aimed pass on.
		if fit.fine <= trial.tuning.Tolerance || pass > 2 && gain < tuningPlateau {
			break
		}
		next, ok := nextLevel(tries)
		if !ok {
			break
		}
		level = next
	}

	level = int(best.scale)
	trial.settings.Options = joinOptions(trial.base, grainOptions(level, false))
	var passes []string
	for index, try := range tries {
		passes = append(passes, fmt.Sprintf("pass %d film-grain %d keeps %.0f%%",
			index+1, try.level, try.ratio*100))
	}
	source := trial.clips[0].grain
	result := fmt.Sprintf("film-grain=%d", level)
	if level == 0 {
		result = "no grain synthesis, the encode keeps it unaided"
	}
	trial.settings.Reasons = append(trial.settings.Reasons, fmt.Sprintf(
		"encoder grain tuned on %d spots (source %.1f/%.1f fine/coarse; %s): %s, off %.0f%% fine, %.0f%% coarse",
		len(trial.clips), source.Fine, source.Coarse, strings.Join(passes, ", "),
		result, best.fine*100, best.coarse*100))
	return best, nil
}

// levelTry is a film-grain level tried and the share of the source's fine
// grain its encodes carry.
type levelTry struct {
	level int
	ratio float64
}

// nextLevel is the film-grain level to try after tries: a step up or
// down from the first, then the secant through the last two different
// levels toward a ratio of 1. ok is false when there is nowhere new to go:
// the grain no longer follows the level, or the level was tried.
func nextLevel(tries []levelTry) (int, bool) {
	last := tries[len(tries)-1]
	next := last.level + grainLevelStep
	if last.ratio > 1 {
		next = last.level - grainLevelStep
	}
	for index := len(tries) - 2; index >= 0; index-- {
		prev := tries[index]
		if prev.level == last.level {
			continue
		}
		slope := (last.ratio - prev.ratio) / float64(last.level-prev.level)
		if slope <= 0 {
			return 0, false // more synthesis adds no grain: levelled off
		}
		next = int(math.Round(float64(last.level) + (1-last.ratio)/slope))
		break
	}
	next = min(max(next, 0), grainLevelMax)
	for _, try := range tries {
		if try.level == next {
			return 0, false
		}
	}
	return next, true
}

// encode encodes a trial clip with the film's quality and the given
// options, uncropped so it lines up with the clip, and returns its bitrate.
func (trial *grainTrial) encode(ctx context.Context, clip, out,
	options string) (float64, error) {
	args := []string{"-i", clip, "-o", out, "--crop-mode", "none",
		"-f", "av_mkv", "-e", trial.settings.Encoder,
		"-q", fmt.Sprintf("%g", trial.settings.Quality),
		"--encoder-preset", grainMatchPreset, "--vfr", "-a", "none", "-s", "none"}
	if options != "" {
		args = append(args, "--encopts", options)
	}
	if trial.settings.Deinterlace {
		args = append(args, "--comb-detect", "--decomb")
	}
	if _, err := run(ctx, grainMatchTimeout, trial.handbrake, args...); err != nil {
		return 0, fmt.Errorf("trial encode: %w", err)
	}
	info, err := os.Stat(out)
	if err != nil {
		return 0, fmt.Errorf("trial encode: %w", err)
	}
	return float64(info.Size()) * 8 / grainMatchSeconds / 1000, nil
}

// ApplyGrainTable writes the settings' grain table into a finished encode
// at path, replacing the encoder's own grain. It does nothing when the
// settings have no table. progress (0 to 1) follows the rewritten file's
// size, as grav1synth reports none.
func (s Settings) ApplyGrainTable(ctx context.Context, path string,
	progress func(done float64)) error {
	if s.GrainTable == "" {
		return nil
	}
	grav1synth, err := tools.Grav1synth()
	if err != nil {
		return fmt.Errorf("grain table: %w", err)
	}
	// grav1synth picks the container from the extension, so keep it.
	ext := filepath.Ext(path)
	out := strings.TrimSuffix(path, ext) + ".grain-tmp" + ext
	stop := watchSize(path, out, progress)
	err = applyGrainTable(ctx, grav1synth, path, out, s.GrainTable)
	stop()
	if err != nil {
		return errors.Join(err, removeIfExists(out))
	}
	if err := os.Rename(out, path); err != nil {
		return errors.Join(fmt.Errorf("grain table: %w", err), removeIfExists(out))
	}
	return nil
}

// watchSize reports how big out has grown against in, every second,
// until the returned stop is called.
func watchSize(in, out string, progress func(done float64)) (stop func()) {
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		source, err := os.Stat(in)
		if err != nil || source.Size() == 0 {
			return
		}
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
			}
			if written, err := os.Stat(out); err == nil {
				progress(min(1, float64(written.Size())/float64(source.Size())))
			}
		}
	}()
	return func() {
		close(done)
		<-finished
	}
}

// applyGrainTable writes table into the AV1 file in as out.
func applyGrainTable(ctx context.Context, grav1synth, in, out,
	table string) (err error) {
	tableFile, err := os.CreateTemp(filepath.Dir(out), grainTableFile)
	if err != nil {
		return fmt.Errorf("grain table: %w", err)
	}
	defer func() { err = errors.Join(err, removeIfExists(tableFile.Name())) }()
	if _, err := tableFile.WriteString(table); err != nil {
		return errors.Join(fmt.Errorf("grain table: %w", err), tableFile.Close())
	}
	if err := tableFile.Close(); err != nil {
		return fmt.Errorf("grain table: %w", err)
	}
	// Generous: grav1synth rewrites the whole file, which is big.
	if _, err := run(ctx, 2*time.Hour, grav1synth, "apply", in, "-o", out,
		"-g", tableFile.Name(), "--replace", "-y"); err != nil {
		return fmt.Errorf("grav1synth apply: %w", err)
	}
	return nil
}

func removeIfExists(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// denoiseLevels are the denoise strengths tried for a grain table,
// strongest first: the film's estimated grain level, half of it, then
// grainDenoiseMin.
func denoiseLevels(estimate int) []int {
	levels := []int{}
	for _, level := range []int{estimate, estimate / 2, grainDenoiseMin} {
		level = max(level, grainDenoiseMin)
		if len(levels) == 0 || level < levels[len(levels)-1] {
			levels = append(levels, level)
		}
	}
	return levels
}

// structureError (span: input options such as -ss and -t, for both files)
// is how far an encode's picture is from the source's under
// the grain: 1 - SSIM after hqdn3d smooths the grain away in both. The
// encode's grain synthesis is not drawn (film grain side data is exported,
// not applied).
func structureError(ctx context.Context, encode, source string,
	span ...string) (float64, error) {
	args := []string{"-v", "error", "-export_side_data", "film_grain"}
	args = append(append(args, span...), "-i", encode)
	args = append(append(args, span...), "-i", source)
	out, err := run(ctx, grainMatchTimeout, "ffmpeg", append(args,
		"-lavfi", "[0:v]format=yuv420p,hqdn3d=6:4:6:4[e];"+
			"[1:v]format=yuv420p,hqdn3d=6:4:6:4[s];[e][s]ssim=stats_file=-",
		"-f", "null", "-")...)
	if err != nil {
		return 0, fmt.Errorf("measure detail: %w", err)
	}
	var values []float64
	for _, line := range strings.Split(string(out), "\n") {
		_, rest, ok := strings.Cut(line, "All:")
		fields := strings.Fields(rest)
		if !ok || len(fields) == 0 {
			continue
		}
		value, err := strconv.ParseFloat(fields[0], 64)
		if err == nil {
			values = append(values, value)
		}
	}
	if len(values) == 0 {
		return 0, errors.New("measure detail: ffmpeg gave no SSIM")
	}
	return 1 - mean(values), nil
}

// grainOptions are the SVT-AV1 options for a film-grain level; denoise
// makes the encoder code a denoised picture (for a grain table).
func grainOptions(level int, denoise bool) string {
	if level <= 0 {
		return ""
	}
	flag := 0
	if denoise {
		flag = 1
	}
	return fmt.Sprintf("film-grain=%d:film-grain-denoise=%d", level, flag)
}

// withoutGrainOptions drops film-grain settings from an options string.
func withoutGrainOptions(options string) string {
	var keep []string
	for _, option := range strings.Split(options, ":") {
		if option != "" && !strings.HasPrefix(option, "film-grain") {
			keep = append(keep, option)
		}
	}
	return strings.Join(keep, ":")
}

func joinOptions(parts ...string) string {
	var keep []string
	for _, part := range parts {
		if part != "" {
			keep = append(keep, part)
		}
	}
	return strings.Join(keep, ":")
}
