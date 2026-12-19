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
// Both are judged by compareGrain (compare.go): the trial encodes against
// their clips block by block, at every brightness, grain added counting
// twice as much as grain missing. The table's strength is picked from a
// sweep of strengths written into the same denoised encodes (no new
// encode per strength), then shaped by brightness, and follows the
// film's grain scene by scene (scenes.go). The encoder's level is
// searched around the best level so far. The lower loss wins.
// Spots: the plainest dark samples, then random places; between table
// passes most spots stay and the rest are new random places.
//
// Preset 8 gives the same grain as preset 4 (5.48/3.89 against 5.42/4.02),
// so the trial encodes use it.
const (
	grainMatchMin     = 0.5  // fine grain below this is not worth matching
	grainLevelMax     = 50   // strongest film-grain level
	grainLevelStep    = 8    // the second try's step from the first
	tuningPlateau     = 0.02 // a pass that gains less than this on the best ends tuning
	grainDenoiseMin   = 4    // weakest denoising used for a grain table
	grainDetailLoss   = 0.10 // largest extra structure error denoising may add
	grainMatchSeconds = 4    // length of each trial clip
	grainMatchPreset  = "8"  // trial encodes only measure grain; speed is free
	grainMatchTimeout = 40 * time.Minute
	randomSpotTries   = 4 // random places tried for a spot with plain dark area
	// synthesisExtraPasses: the encoder's level is searched on both sides
	// of the best, so it gets more passes than the table (each is a trial
	// encode per spot at preset 8, about 30 s for 8 spots).
	synthesisExtraPasses = 2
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
	scenes    sceneGrain // the film's grain scene by scene, if scanned
	cuts      int        // clips cut so far, for unique names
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
	if err := trial.cutSpots(ctx, analysis.GrainClips); err != nil {
		return err
	}
	if len(trial.clips) == 0 {
		return nil
	}
	// Per clip: a kept-grain encode, a measure and a check; each denoise
	// strength tried adds an encode.
	trial.total = trial.done + 3*len(trial.clips)

	if err := trial.scanScenes(ctx); err != nil {
		return err
	}
	table, err := trial.grainTable(ctx)
	if err != nil {
		return err
	}
	return trial.chooseBest(ctx, table)
}

// cutSpots cuts the clips the trial works on: the given places first, then
// random ones, until there are tuning.Spots of them or the film has no
// more.
func (trial *grainTrial) cutSpots(ctx context.Context, places []float64) error {
	spots := trial.tuning.Spots
	for _, at := range places[:min(len(places), spots)] {
		trial.at(fmt.Sprintf("Cutting grain spot %d of %d", len(trial.clips)+1,
			spots), 1)
		clip, err := trial.cut(ctx, trial.path, at, trial.nextClip())
		if err != nil {
			return err
		}
		if clip.grain.Blocks > 0 && clip.grain.Fine > 0 {
			trial.clips = append(trial.clips, clip)
		}
	}
	for len(trial.clips) < spots {
		trial.at(fmt.Sprintf("Cutting grain spot %d of %d", len(trial.clips)+1,
			spots), 1)
		clip, ok, err := trial.randomClip(ctx)
		if err != nil {
			return err
		}
		if !ok {
			break
		}
		trial.clips = append(trial.clips, clip)
	}
	return nil
}

// scanScenes measures the film's grain scene by scene, so the table's
// strength can follow it (scenes.go). Without it the table has one
// strength. Only a stopped context is an error.
func (trial *grainTrial) scanScenes(ctx context.Context) error {
	trial.at("Measuring the film's grain scene by scene", 0)
	scenes, err := scanSceneGrain(ctx, trial.path)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		trial.settings.Reasons = append(trial.settings.Reasons,
			"grain scene scan failed ("+err.Error()+"): one grain strength for the whole film")
	}
	trial.scenes = scenes
	return nil
}

// grainTable tries a grain table; nil means none (no grav1synth, a failed
// try, or denoising that blurs), with the reason in the settings. Only a
// stopped context is an error.
func (trial *grainTrial) grainTable(ctx context.Context) (*tableChoice, error) {
	grav1synth, err := tools.Grav1synth()
	if err != nil {
		trial.settings.Reasons = append(trial.settings.Reasons,
			"no grav1synth ("+err.Error()+"); using the encoder's grain instead of a grain table")
		return nil, nil
	}
	table, err := trial.tryGrainTable(ctx, grav1synth)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		trial.settings.Reasons = append(trial.settings.Reasons,
			"grain table failed ("+err.Error()+"); using the encoder's grain instead")
	}
	return table, nil
}

// chooseBest tunes the encoder's own grain too and applies the better fit
// of it and the grain table; without a table the settings are left alone.
func (trial *grainTrial) chooseBest(ctx context.Context, table *tableChoice) error {
	settings := trial.settings
	synthesis, err := trial.matchSynthesis(ctx)
	if table == nil || errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if err != nil || table.fit.score() <= synthesis.score() {
		table.apply(settings)
		if err != nil {
			settings.Reasons = append(settings.Reasons, fmt.Sprintf(
				"encoder grain could not be matched (%v): the grain table is the best fit", err))
		} else {
			settings.Reasons = append(settings.Reasons, fmt.Sprintf(
				"best fit: the grain table (%s) beats the encoder's grain (%s)",
				table.fit.describe(), synthesis.describe()))
		}
		return nil
	}
	settings.Reasons = append(settings.Reasons, fmt.Sprintf(
		"best fit: the encoder's grain (%s) beats the grain table (%s)",
		synthesis.describe(), table.fit.describe()))
	return nil
}

// tableChoice is a tuned grain table and the encoder options it goes with.
type tableChoice struct {
	options, table, reason string
	scenes                 []GrainScene
	fit                    grainFit
}

func (c *tableChoice) apply(settings *Settings) {
	settings.Options = c.options
	settings.GrainTable = c.table
	settings.GrainScenes = c.scenes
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
	kept, err := trial.encodeClips(ctx, "kept-grain", "kept",
		joinOptions(trial.base, grainOptions(levels[0], false)), "")
	if err != nil {
		return nil, err
	}
	denoise, err := trial.strongestDenoise(ctx, levels, kept.loss)
	if err != nil {
		return nil, err
	}
	if denoise.level == 0 {
		trial.settings.Reasons = append(trial.settings.Reasons, fmt.Sprintf(
			"grain table: denoising blurs the picture (detail against keeping the grain: %s): using the encoder's grain",
			strings.Join(denoise.tried, ", ")))
		return nil, nil
	}
	for index := range trial.clips {
		trial.clips[index].denoised = denoise.encodes[index]
	}
	table, err := trial.measureTable(ctx, grav1synth)
	if err != nil {
		return nil, err
	}

	tuned, best, passes, err := trial.tuneTable(ctx, grav1synth, table,
		denoise.options)
	if err != nil {
		return nil, err
	}
	var scenes []GrainScene
	if trial.scenes.typical > 0 {
		scenes = trial.scenes.scenes()
	}
	saving := 100 * (1 - denoise.kbps/kept.kbps)
	measured := fmt.Sprintf("strength x%.2f after %s, on %d spots of the film: %s; %s; "+
		"%.0f%% smaller than keeping the real grain", best.scale,
		strings.Join(passes, ", "), len(trial.clips), best.describe(),
		sceneSummary(scenes), saving)
	return &tableChoice{options: denoise.options, table: tuned, scenes: scenes, fit: best, reason: fmt.Sprintf(
		"grain table: the encoder denoises (film-grain=%d; detail against keeping the grain: %s) and grav1synth writes the film's own grain into the encode (%s)",
		denoise.level, strings.Join(denoise.tried, ", "), measured)}, nil
}

// clipEncodes are the trial encodes of every clip with one set of options:
// the files, their summed bitrate and their summed structure error.
type clipEncodes struct {
	files   []string
	kbps    float64
	loss    float64
	options string
}

// encodeClips trial-encodes every clip with options. what and suffix name
// the step; prefix names the files.
func (trial *grainTrial) encodeClips(ctx context.Context, what, prefix,
	options, suffix string) (clipEncodes, error) {
	encodes := clipEncodes{options: options}
	for index, clip := range trial.clips {
		trial.at(fmt.Sprintf("Grain table: %s trial encode %d of %d%s", what,
			index+1, len(trial.clips), suffix), 1)
		out := filepath.Join(trial.dir, fmt.Sprintf("%s-%d.mkv", prefix, index))
		kbps, err := trial.encode(ctx, clip.path, out, options)
		if err != nil {
			return encodes, err
		}
		loss, err := structureError(ctx, out, clip.path)
		if err != nil {
			return encodes, err
		}
		encodes.files = append(encodes.files, out)
		encodes.kbps += kbps
		encodes.loss += loss
	}
	return encodes, nil
}

// denoising is the strongest denoise level that keeps the detail, with its
// encodes; level is 0 when none does. tried says what each level lost.
type denoising struct {
	level   int
	options string
	encodes []string
	kbps    float64
	tried   []string
}

// strongestDenoise tries the levels in turn and takes the first whose
// picture loses at most grainDetailLoss more detail than keeping the grain
// (keptLoss).
func (trial *grainTrial) strongestDenoise(ctx context.Context, levels []int,
	keptLoss float64) (denoising, error) {
	var result denoising
	for _, level := range levels {
		trial.total += len(trial.clips)
		options := joinOptions(trial.base, grainOptions(level, true))
		encodes, err := trial.encodeClips(ctx, "denoised",
			fmt.Sprintf("denoised-%d", level), options,
			fmt.Sprintf(" (film-grain %d)", level))
		if err != nil {
			return result, err
		}
		extra := 0.0
		if keptLoss > 0 {
			extra = encodes.loss/keptLoss - 1
		}
		result.tried = append(result.tried,
			fmt.Sprintf("film-grain %d loses %.0f%%", level, max(extra, 0)*100))
		if extra <= grainDetailLoss {
			result.level, result.options = level, options
			result.encodes, result.kbps = encodes.files, encodes.kbps
			return result, nil
		}
	}
	return result, nil
}

// measureTable measures the film's grain on every clip, against its
// denoised encode, and merges the readings into one grain table.
func (trial *grainTrial) measureTable(ctx context.Context,
	grav1synth string) (string, error) {
	var entries []grainEntry
	for index, clip := range trial.clips {
		step := fmt.Sprintf("%d of %d", index+1, len(trial.clips))
		trial.at("Grain table: measuring the film's grain "+step, 1)
		clean := filepath.Join(trial.dir, fmt.Sprintf("clean-%d.mkv", index))
		if _, err := run(ctx, grainMatchTimeout, grav1synth, "remove",
			clip.denoised, "-o", clean, "-y"); err != nil {
			return "", fmt.Errorf("grav1synth remove: %w", err)
		}
		table := filepath.Join(trial.dir, fmt.Sprintf("clip-%d.tbl", index))
		if _, err := run(ctx, grainMatchTimeout, grav1synth, "diff",
			clip.path, clean, "-o", table, "-y"); err != nil {
			return "", fmt.Errorf("grav1synth diff: %w", err)
		}
		text, err := os.ReadFile(table)
		if err != nil {
			return "", fmt.Errorf("read grain table: %w", err)
		}
		clipEntries, err := parseGrainTable(string(text))
		if err != nil {
			return "", err
		}
		entries = append(entries, clipEntries...)
	}
	return filmGrainTable(entries)
}

// grainFit is how well a grain table at a strength (or an encoder grain
// level) brings back the grain of the spots, compared block by block
// (compareGrain): its loss counts grain added where the source is clean
// twice as much as grain missing.
type grainFit struct {
	scale float64 // the table's strength, or the encoder's film-grain level
	diff  grainDiff
}

// score is the fit's loss; a fit of nothing scores worst.
func (f grainFit) score() float64 {
	if f.diff.blocks == 0 {
		return math.Inf(1)
	}
	return f.diff.loss()
}

// describe says how far off the fit is, for the reasons.
func (f grainFit) describe() string {
	return fmt.Sprintf("loss %.2f, %.0f%% of the source's grain", f.score(),
		f.diff.ratio()*100)
}

// compareClip compares an encode of clip with it and adds it to the fit.
func (f *grainFit) compareClip(ctx context.Context, clip trialClip, out string) error {
	diff, err := compareGrain(ctx, clip.path, out, grainMatchSeconds, 4)
	if err != nil {
		return err
	}
	f.diff.addDiff(diff)
	return nil
}

// tableScales are the strengths the first tuning pass tries: writing a
// table into a trial encode needs no new encode, so a whole range costs
// little. Later passes try steps around the best (tableSteps).
var (
	tableScales = []float64{0.3, 0.45, 0.6, 0.75, 0.9, 1.05, 1.2, 1.4}
	tableSteps  = []float64{0.8, 0.9, 1, 1.1, 1.25}
)

// tuneTable tunes the strength of the grain table on the film's spots:
// each pass writes the table at several strengths into every spot's
// denoised encode, each spot scaled by its scene's grain (sceneGrain), and
// keeps the strength whose grain fits best. Between passes most spots
// (tuningKeep) are kept and the rest are swapped for new random ones, so
// the strength fits the film and not a few scenes. Then the table's
// strength is shaped by brightness (shapeByBand). It returns the tuned
// table, its fit and a line per pass.
func (trial *grainTrial) tuneTable(ctx context.Context, grav1synth, table,
	options string) (string, grainFit, []string, error) {
	best := grainFit{}
	var passes []string
	var last map[float64]grainFit
	for pass := 1; pass <= trial.tuning.Passes; pass++ {
		scales := tableScales
		if pass > 1 {
			scales = nil
			for _, step := range tableSteps {
				scales = append(scales, math.Round(best.scale*step*100)/100)
			}
		}
		trial.total += len(trial.clips) * (1 + len(scales))
		if err := trial.denoiseNew(ctx, pass, options); err != nil {
			return "", best, passes, err
		}
		fits, err := trial.tryScales(ctx, grav1synth, table, scales,
			fmt.Sprintf("Encoder tuning, grain pass %d of %d", pass, trial.tuning.Passes))
		if err != nil {
			return "", best, passes, err
		}
		passBest := grainFit{}
		for _, fit := range fits {
			if fit.score() < passBest.score() {
				passBest = fit
			}
		}
		passes = append(passes, fmt.Sprintf("pass %d x%.2f %s", pass,
			passBest.scale, passBest.describe()))
		gain := best.score() - passBest.score()
		best, last = passBest, fits
		if pass == trial.tuning.Passes || pass > 1 && math.Abs(gain) < tuningPlateau {
			break
		}
		if err := trial.swapSpots(ctx, pass); err != nil {
			return "", best, passes, err
		}
	}
	tuned := scaleGrainTable(table, best.scale)
	factors := bandFactors(last, best.scale)
	if factors == nil {
		return tuned, best, passes, nil
	}
	shaped := shapeGrainTable(tuned, factors)
	trial.total += len(trial.clips)
	fits, err := trial.tryScales(ctx, grav1synth, shaped, []float64{1},
		"Encoder tuning, grain: shaping by brightness")
	if err != nil {
		return "", best, passes, err
	}
	if fit := fits[1]; fit.score() < best.score() {
		passes = append(passes, fmt.Sprintf("shaped by brightness (dark, mid, bright x%.2f, x%.2f, x%.2f) %s",
			factors[0], factors[1], factors[2], fit.describe()))
		fit.scale = best.scale
		return shaped, fit, passes, nil
	}
	return tuned, best, passes, nil
}

// denoiseNew makes the denoised trial encode of every spot that has none.
func (trial *grainTrial) denoiseNew(ctx context.Context, pass int, options string) error {
	for index := range trial.clips {
		clip := &trial.clips[index]
		if clip.denoised != "" {
			trial.done++
			continue
		}
		trial.at(fmt.Sprintf("Encoder tuning, grain pass %d: encoding new spot %d",
			pass, index+1), 1)
		clip.denoised = filepath.Join(trial.dir,
			fmt.Sprintf("denoised-spot-%d.mkv", trial.nextClip()))
		if _, err := trial.encode(ctx, clip.path, clip.denoised, options); err != nil {
			return err
		}
	}
	return nil
}

// tryScales writes the table at each strength into every spot's denoised
// encode, each spot also scaled by its scene's grain, and compares it with
// the spot. It returns the fit per strength.
func (trial *grainTrial) tryScales(ctx context.Context, grav1synth, table string,
	scales []float64, step string) (map[float64]grainFit, error) {
	fits := map[float64]grainFit{}
	for index, clip := range trial.clips {
		trial.at(fmt.Sprintf("%s: spot %d of %d", step, index+1, len(trial.clips)),
			len(scales))
		for _, scale := range scales {
			out := filepath.Join(trial.dir, fmt.Sprintf("restored-%d.mkv", index))
			scaled := scaleGrainTable(table, scale*trial.scenes.scale(clip.at))
			if err := applyGrainTable(ctx, grav1synth, clip.denoised, out, scaled); err != nil {
				return nil, err
			}
			fit := fits[scale]
			fit.scale = scale
			err := fit.compareClip(ctx, clip, out)
			if err := errors.Join(err, removeIfExists(out)); err != nil {
				return nil, fmt.Errorf("measure restored grain: %w", err)
			}
			fits[scale] = fit
		}
	}
	return fits, nil
}

// bandFactors is, for each brightness band, the strength that fits that
// band best among fits, against best: how much stronger or weaker the
// table's grain should be there. nil when every band fits best at best.
func bandFactors(fits map[float64]grainFit, best float64) []float64 {
	if best <= 0 || len(fits) == 0 {
		return nil
	}
	factors := make([]float64, len(compareBands))
	changed := false
	for band := range compareBands {
		bandBest, bandScore := best, math.Inf(1)
		for scale, fit := range fits {
			if band >= len(fit.diff.bands) || fit.diff.bands[band].blocks == 0 {
				continue
			}
			if score := fit.diff.bands[band].loss(); score < bandScore {
				bandBest, bandScore = scale, score
			}
		}
		factors[band] = bandBest / best
		changed = changed || factors[band] != 1
	}
	if !changed {
		return nil
	}
	return factors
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
		trial.at(fmt.Sprintf("Encoder tuning, grain pass %d: cutting a new spot", pass+1), 0)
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
// tops it up (see nextLevel). It sets the options and returns how close
// the best level comes.
func (trial *grainTrial) matchSynthesis(ctx context.Context) (grainFit, error) {
	best := grainFit{}
	var tries []levelTry
	level := estimateGrainLevel(trial.clips[0].grain.Fine)
	passes := trial.tuning.Passes + synthesisExtraPasses
	trial.total = trial.done + passes
	for pass := 1; pass <= passes; pass++ {
		trial.at(fmt.Sprintf("Encoder tuning, encoder grain: pass %d of %d, film-grain %d",
			pass, passes, level), 1)
		fit := grainFit{scale: float64(level)}
		options := joinOptions(trial.base, grainOptions(level, false))
		for index, clip := range trial.clips {
			out := filepath.Join(trial.dir, fmt.Sprintf("synth-%d-%d.mkv", level, index))
			if _, err := trial.encode(ctx, clip.path, out, options); err != nil {
				return best, err
			}
			err := fit.compareClip(ctx, clip, out)
			if err := errors.Join(err, removeIfExists(out)); err != nil {
				return best, fmt.Errorf("measure trial grain: %w", err)
			}
		}
		tries = append(tries, levelTry{level, fit.diff.ratio(), fit.score()})
		if fit.score() < best.score() {
			best = fit
		}
		next, ok := nextLevel(tries)
		if !ok {
			break
		}
		level = next
	}

	level = int(best.scale)
	trial.settings.Options = joinOptions(trial.base, grainOptions(level, false))
	var lines []string
	for index, try := range tries {
		lines = append(lines, fmt.Sprintf("pass %d film-grain %d loss %.2f, %.0f%% of the source's grain",
			index+1, try.level, try.loss, try.ratio*100))
	}
	result := fmt.Sprintf("film-grain=%d", level)
	if level == 0 {
		result = "no grain synthesis, the encode keeps it unaided"
	}
	trial.settings.Reasons = append(trial.settings.Reasons, fmt.Sprintf(
		"encoder grain tuned on %d spots (%s): %s, %s",
		len(trial.clips), strings.Join(lines, "; "), result, best.describe()))
	return best, nil
}

// levelTry is a film-grain level tried, the share of the source's grain
// its encodes carry and its loss.
type levelTry struct {
	level       int
	ratio, loss float64
}

// nextLevel is the film-grain level to try after tries: the nearest
// untried level around the best one so far, a step of grainLevelStep
// first, then halved. At each step the side with fewer tries goes first
// (both sides of the best get looked at before the steps shrink); on a
// tie, the side toward the source's amount of grain. ok is false when
// there is nowhere new to go.
func nextLevel(tries []levelTry) (int, bool) {
	tried := map[int]bool{}
	best := tries[0]
	for _, try := range tries {
		tried[try.level] = true
		if try.loss < best.loss {
			best = try
		}
	}
	first := 1
	if best.ratio > 1 {
		first = -1
	}
	above, below := 0, 0
	for level := range tried {
		if level > best.level {
			above++
		} else if level < best.level {
			below++
		}
	}
	if first == 1 && above > below || first == -1 && below > above {
		first = -first
	}
	for step := grainLevelStep; step >= 1; step /= 2 {
		for _, direction := range []int{first, -first} {
			next := min(max(best.level+direction*step, 0), grainLevelMax)
			if !tried[next] {
				return next, true
			}
		}
	}
	return 0, false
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
	table := s.GrainTable
	if len(s.GrainScenes) > 0 {
		if table, err = timedGrainTable(table, s.GrainScenes); err != nil {
			return fmt.Errorf("grain table: %w", err)
		}
	}
	stop := watchSize(path, out, progress)
	err = applyGrainTable(ctx, grav1synth, path, out, table)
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
// not applied). Frames are paired by position, not by timestamp: a raw
// rip such as VC-1 has frames with no timestamp, which the filter pairs
// with the wrong frame (Robin Hood: 0.86 at every quality, 0.95 paired by
// position).
func structureError(ctx context.Context, encode, source string,
	span ...string) (float64, error) {
	return structureErrorCropped(ctx, encode, source, Crop{}, span...)
}

// structureErrorCropped is structureError with the source cut as the
// encode was.
func structureErrorCropped(ctx context.Context, encode, source string, crop Crop,
	span ...string) (float64, error) {
	args := []string{"-v", "error", "-export_side_data", "film_grain"}
	args = append(append(args, span...), "-i", encode)
	args = append(append(args, span...), "-i", source)
	out, err := run(ctx, grainMatchTimeout, "ffmpeg", append(args,
		"-lavfi", "[0:v]setpts=N/24/TB,format=yuv420p,hqdn3d=6:4:6:4[e];"+
			"[1:v]"+withCrop(crop, "setpts=N/24/TB,format=yuv420p,hqdn3d=6:4:6:4")+"[s];[e][s]ssim=stats_file=-",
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
