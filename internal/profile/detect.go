package profile

import (
	"context"
	"fmt"
	"os/exec"
	"time"

	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/proc"
)

// Work folders an inspection makes beside the film. They are removed when
// it ends; WorkPatterns finds those a killed process left behind.
const (
	grainWorkDir    = ".mkvauto-grain-*"
	subtitleWorkDir = ".mkvauto-subs-*"
	// grainTableFile is the table ApplyGrainTable hands grav1synth.
	grainTableFile = ".grain-*.tbl"
)

// WorkPatterns match the work folders of an inspection (filepath.Match).
var WorkPatterns = []string{grainWorkDir, subtitleWorkDir, grainTableFile}

// DetectTimeout bounds the detection of one movie's settings, including
// the trial encodes that match its grain.
const DetectTimeout = 30 * time.Minute

// The steps the movie's card shows a tab of their own for (with
// encode.GrainStep): reading the subtitles into text is the slow part.
const (
	measuringStep = "Measuring brightness and grain"
	SubtitleStep  = "Processing subtitles"
)

// Step reports what a detection is doing and how much of it is done
// (0 to 1), for the movie's card.
type Step func(text string, done float64)

// analyzeShare is the part of a detection's progress bar given to Analyze;
// MatchGrain's trial encodes take the rest.
const analyzeShare = 0.35

// detailShareOfBar is what MatchDetail's trial encodes take of the bar, after
// Analyze; MatchGrain takes the rest.
const detailShareOfBar = 0.1

// Detect inspects a movie and picks its encoder settings: Analyze, Select,
// then MatchGrain. step reports what it is doing, for the movie's card.
// A failed inspection gives the settings of a typical disc of discType
// and the reasons say so: detection never blocks an encode. The caller
// checks ctx afterwards, because a cancelled detection fails the same way.
func Detect(ctx context.Context, handbrake, path string, hints Hints,
	discType disk.DiscType, step Step) Settings {
	step(measuringStep, 0)
	analysis, err := analyze(ctx, path, hints, func(text string, done float64) {
		step(text, done*analyzeShare)
	})
	if err != nil {
		typical := Typical(discType)
		typical.Clip = hints.Clip
		settings := Select(typical)
		settings.Reasons = append([]string{fmt.Sprintf(
			"inspection failed (%v): settings for a typical %s", err, discType)},
			settings.Reasons...)
		return settings
	}
	settings := Select(analysis)
	for _, at := range analysis.GrainClips {
		settings.Spots = append(settings.Spots, Spot{At: at, Kind: "grain"})
	}
	detailStep := func(text string, done float64) {
		step(text, analyzeShare+done*detailShareOfBar)
	}
	if err := MatchDetail(ctx, handbrake, path, analysis, &settings,
		hints.Tuning, detailStep); err != nil {
		settings.Reasons = append(settings.Reasons,
			"WARNING: encoder tuning did not run ("+err.Error()+"): the CRF is only the rules' estimate, "+
				"never measured, and may be far too low for a grainy film")
	}
	grainFrom := analyzeShare + detailShareOfBar
	grainStep := func(text string, done float64) {
		step(text, grainFrom+done*(1-grainFrom))
	}
	if err := MatchGrain(ctx, handbrake, path, analysis, hints.Tuning, &settings,
		grainStep); err != nil {
		settings.Reasons = append(settings.Reasons,
			"WARNING: grain matching did not run ("+err.Error()+"): the estimated grain synthesis is kept")
	}
	return settings
}

// Typical describes a typical disc of a type, for when the file cannot be
// inspected.
func Typical(discType disk.DiscType) *Analysis {
	analysis := &Analysis{Width: 1920, Height: 1080, BitDepth: 8, FPS: 23.976,
		Range: SDR, GrainLevel: GrainLight, Luma: 0.3}
	switch discType {
	case disk.DiscTypeUHD4K:
		analysis.Width, analysis.Height = 3840, 2160
		analysis.BitDepth, analysis.Range = 10, HDR10
	case disk.DiscTypeDVD:
		analysis.Width, analysis.Height = 720, 480
	}
	return analysis
}

// command starts a program under the worker's limits in ctx (core limit,
// adaptive priority: see proc.WithLimits).
func command(ctx context.Context, name string, args ...string) *exec.Cmd {
	return proc.Command(ctx, name, args...)
}
