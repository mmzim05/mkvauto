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
//  2. Real grain plus synthesis (the fallback when no grav1synth runs or
//     its table does not match): the encoder keeps what grain it can and
//     film-grain tops it up. The level whose encode carries as much grain
//     as the source is kept, interpolated between the levels tried:
//     16 for Passion of the Christ (4.82/4.71 against 4.78/4.85) and 14-16
//     for Flyboys. Synthesis can level off below the source (Interstellar
//     4K reached 97%), so the search also stops when a step adds almost
//     nothing.
//
// Preset 8 gives the same grain as preset 4 (5.48/3.89 against 5.42/4.02),
// so the trial encodes use it.
const (
	grainMatchMin     = 0.5  // fine grain below this is not worth matching
	grainKeptEnough   = 0.9  // share of the grain an encode keeps unaided that needs no synthesis
	grainSaturated    = 0.03 // a step that adds less grain than this ends the search
	grainCloseEnough  = 0.95 // share of the best result that counts as matched
	grainTableFine    = 0.2  // largest fine grain error a table may have
	grainTableCoarse  = 0.25 // largest coarse grain (grain size) error
	grainDenoiseMin   = 4    // weakest denoising used for a grain table
	grainDetailLoss   = 0.10 // largest extra structure error denoising may add
	grainMatchSeconds = 4    // length of each trial clip
	grainMatchPreset  = "8"  // trial encodes only measure grain; speed is free
	grainMatchTimeout = 20 * time.Minute
)

// grainLevels are tried in order until one carries enough grain or a step
// adds almost none.
var grainLevels = []int{0, 8, 16, 24, 32, 40, 50}

// trialClip is a short lossless cut of the film and its grain.
type trialClip struct {
	path  string
	grain Grain
}

// grainTrial runs the trial encodes for one film.
type grainTrial struct {
	handbrake string
	dir       string // work folder beside the film (big clips, not /tmp)
	settings  *Settings
	base      string // encoder options without grain settings
	clips     []trialClip
	progress  Step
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
	settings *Settings, progress Step) (err error) {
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
	count := len(analysis.GrainClips)
	trial := &grainTrial{handbrake: handbrake, dir: dir, settings: settings,
		base: withoutGrainOptions(settings.Options), progress: progress,
		total: 5 * count}
	for index, at := range analysis.GrainClips {
		trial.at(fmt.Sprintf("Cutting grain sample %d of %d", index+1,
			count), 1)
		clip, err := trial.cut(ctx, path, at, index)
		if err != nil {
			return err
		}
		if clip.grain.Blocks > 0 && clip.grain.Fine > 0 {
			trial.clips = append(trial.clips, clip)
		}
	}
	if len(trial.clips) == 0 {
		return nil
	}
	// Per clip: a kept-grain encode, a measure and a check; each denoise
	// strength tried adds an encode.
	trial.total = trial.done + 3*len(trial.clips)

	grav1synth, findErr := tools.Grav1synth()
	if findErr == nil {
		accepted, err := trial.tryGrainTable(ctx, grav1synth)
		if err != nil {
			settings.Reasons = append(settings.Reasons,
				"grain table failed ("+err.Error()+"); keeping the real grain instead")
		}
		if accepted {
			return nil
		}
	} else {
		settings.Reasons = append(settings.Reasons,
			"no grav1synth ("+findErr.Error()+"); keeping the real grain instead of a grain table")
	}
	return trial.matchSynthesis(ctx)
}

// cut makes a lossless clip of the film at at, so the trial encodes and the
// grain table diff see exactly the same frames.
func (trial *grainTrial) cut(ctx context.Context, path string, at float64,
	index int) (trialClip, error) {
	clip := trialClip{path: filepath.Join(trial.dir, fmt.Sprintf("clip-%d.mkv", index))}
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
// grav1synth and checks that the table brings back the source's grain. It
// sets the table mode and returns true when it does.
func (trial *grainTrial) tryGrainTable(ctx context.Context,
	grav1synth string) (bool, error) {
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
			return false, err
		}
		keptKbps += kbps
		loss, err := structureError(ctx, kept, clip.path)
		if err != nil {
			return false, err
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
				return false, err
			}
			denoisedKbps += kbps
			loss, err := structureError(ctx, denoised[index], clip.path)
			if err != nil {
				return false, err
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
			"grain table: denoising blurs the picture (detail against keeping the grain: %s): keeping the real grain",
			strings.Join(tried, ", ")))
		return false, nil
	}

	var entries []grainEntry
	for index, clip := range trial.clips {
		step := fmt.Sprintf("%d of %d", index+1, len(trial.clips))
		trial.at("Grain table: measuring the film's grain "+step, 1)
		clean := filepath.Join(trial.dir, fmt.Sprintf("clean-%d.mkv", index))
		if _, err := run(ctx, grainMatchTimeout, grav1synth, "remove",
			denoised[index], "-o", clean, "-y"); err != nil {
			return false, fmt.Errorf("grav1synth remove: %w", err)
		}
		table := filepath.Join(trial.dir, fmt.Sprintf("clip-%d.tbl", index))
		if _, err := run(ctx, grainMatchTimeout, grav1synth, "diff",
			clip.path, clean, "-o", table, "-y"); err != nil {
			return false, fmt.Errorf("grav1synth diff: %w", err)
		}
		text, err := os.ReadFile(table)
		if err != nil {
			return false, fmt.Errorf("read grain table: %w", err)
		}
		clipEntries, err := parseGrainTable(string(text))
		if err != nil {
			return false, err
		}
		entries = append(entries, clipEntries...)
	}
	table, err := filmGrainTable(entries)
	if err != nil {
		return false, err
	}

	trial.at("Grain table: checking it against the film", len(trial.clips))
	fineErr, coarseErr := 0.0, 0.0
	var restored Grain
	for index, clip := range trial.clips {
		out := filepath.Join(trial.dir, fmt.Sprintf("restored-%d.mkv", index))
		if err := applyGrainTable(ctx, grav1synth, denoised[index], out, table); err != nil {
			return false, err
		}
		grain, _, err := measureGrain(ctx, out, 0, grainMatchSeconds, 4)
		if err != nil {
			return false, fmt.Errorf("measure restored grain: %w", err)
		}
		restored = grain
		fineErr = math.Max(fineErr, math.Abs(grain.Fine/clip.grain.Fine-1))
		if clip.grain.Coarse > 0 {
			coarseErr = math.Max(coarseErr, math.Abs(grain.Coarse/clip.grain.Coarse-1))
		}
	}
	source := trial.clips[len(trial.clips)-1].grain
	saving := 100 * (1 - denoisedKbps/keptKbps)
	measured := fmt.Sprintf("source %.1f/%.1f fine/coarse, with the table %.1f/%.1f, "+
		"%.0f%% smaller than keeping the real grain", source.Fine, source.Coarse,
		restored.Fine, restored.Coarse, saving)
	if fineErr > grainTableFine || coarseErr > grainTableCoarse {
		trial.settings.Reasons = append(trial.settings.Reasons, fmt.Sprintf(
			"grain table does not match the film (%s; off by %.0f%% fine, %.0f%% coarse): keeping the real grain",
			measured, fineErr*100, coarseErr*100))
		return false, nil
	}
	trial.settings.Options = options
	trial.settings.GrainTable = table
	trial.settings.Reasons = append(trial.settings.Reasons, fmt.Sprintf(
		"grain table: the encoder denoises (film-grain=%d; detail against keeping the grain: %s) and grav1synth writes the film's own grain into the encode (%s)",
		denoise, strings.Join(tried, ", "), measured))
	return true, nil
}

// matchSynthesis keeps the real grain and finds the film-grain level that
// tops it up to the source's.
func (trial *grainTrial) matchSynthesis(ctx context.Context) error {
	// kept[i] is the share of the source's fine grain the encodes carry
	// at grainLevels[i], averaged over the clips.
	var kept []float64
	trial.total = trial.done + len(grainLevels)
	for _, level := range grainLevels {
		trial.at(fmt.Sprintf("Matching grain synthesis: film-grain %d",
			level), 1)
		share := 0.0
		for index, clip := range trial.clips {
			out := filepath.Join(trial.dir, fmt.Sprintf("trial-%d-%d.mkv", level, index))
			if _, err := trial.encode(ctx, clip.path, out,
				joinOptions(trial.base, grainOptions(level, false))); err != nil {
				return err
			}
			grain, _, err := measureGrain(ctx, out, 0, grainMatchSeconds, 4)
			if err != nil {
				return fmt.Errorf("measure trial grain: %w", err)
			}
			share += grain.Fine / clip.grain.Fine
		}
		kept = append(kept, share/float64(len(trial.clips)))
		count := len(kept)
		if kept[count-1] >= 1 || kept[0] >= grainKeptEnough ||
			count > 1 && kept[count-1]-kept[count-2] < grainSaturated {
			break
		}
	}

	level := matchLevel(kept)
	trial.settings.Options = joinOptions(trial.base, grainOptions(level, false))
	var trials []string
	for index, share := range kept {
		trials = append(trials, fmt.Sprintf("%d keeps %.0f%%", grainLevels[index], share*100))
	}
	source := trial.clips[0].grain
	result := fmt.Sprintf("film-grain=%d brings it back to the source's, replacing the estimate", level)
	if level == 0 {
		result = "the encode keeps it unaided, no grain synthesis"
	}
	trial.settings.Reasons = append(trial.settings.Reasons, fmt.Sprintf(
		"grain matched by trial encodes on %d clips (source %.1f/%.1f fine/coarse; film-grain %s): %s",
		len(trial.clips), source.Fine, source.Coarse, strings.Join(trials, ", "), result))
	return nil
}

// matchLevel picks the film-grain level from the grain kept at each tried
// level: none when the encode keeps enough unaided, else the level where
// the kept share reaches 1, interpolated between the two levels around
// it. When synthesis levels off below the source's grain (Interstellar
// 4K: 97% at 20 and 24), it is the lowest tried level within
// grainCloseEnough of the best: more only coarsens the grain.
func matchLevel(kept []float64) int {
	if len(kept) == 0 || kept[0] >= grainKeptEnough {
		return 0
	}
	for index := 1; index < len(kept); index++ {
		if kept[index] >= 1 {
			low, high := float64(grainLevels[index-1]), float64(grainLevels[index])
			span := kept[index] - kept[index-1]
			if span <= 0 {
				return grainLevels[index]
			}
			level := low + (1-kept[index-1])/span*(high-low)
			return int(level + 0.5)
		}
	}
	best := 0.0
	for _, share := range kept {
		best = max(best, share)
	}
	for index, share := range kept {
		if share >= best*grainCloseEnough {
			return grainLevels[index]
		}
	}
	return grainLevels[len(kept)-1]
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
// settings have no table.
func (s Settings) ApplyGrainTable(ctx context.Context, path string) error {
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
	if err := applyGrainTable(ctx, grav1synth, path, out, s.GrainTable); err != nil {
		return errors.Join(err, removeIfExists(out))
	}
	if err := os.Rename(out, path); err != nil {
		return errors.Join(fmt.Errorf("grain table: %w", err), removeIfExists(out))
	}
	return nil
}

// applyGrainTable writes table into the AV1 file in as out.
func applyGrainTable(ctx context.Context, grav1synth, in, out,
	table string) (err error) {
	tableFile, err := os.CreateTemp(filepath.Dir(out), ".grain-*.tbl")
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

// structureError is how far an encode's picture is from the source's under
// the grain: 1 - SSIM after hqdn3d smooths the grain away in both. The
// encode's grain synthesis is not drawn (film grain side data is exported,
// not applied).
func structureError(ctx context.Context, encode, source string) (float64, error) {
	out, err := run(ctx, grainMatchTimeout, "ffmpeg", "-v", "error",
		"-export_side_data", "film_grain", "-i", encode, "-i", source,
		"-lavfi", "[0:v]format=yuv420p,hqdn3d=6:4:6:4[e];"+
			"[1:v]format=yuv420p,hqdn3d=6:4:6:4[s];[e][s]ssim=stats_file=-",
		"-f", "null", "-")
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
