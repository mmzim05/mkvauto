package profile

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"time"

	"github.com/mmzim/mkvauto/internal/disk"
)

// Work folders an inspection makes beside the film. They are removed when
// it ends; WorkPatterns finds those a killed process left behind.
const (
	grainWorkDir    = ".mkvauto-grain-*"
	subtitleWorkDir = ".mkvauto-subs-*"
)

// WorkPatterns match the work folders of an inspection (filepath.Match).
var WorkPatterns = []string{grainWorkDir, subtitleWorkDir}

// DetectTimeout bounds the detection of one movie's settings, including
// the trial encodes that match its grain.
const DetectTimeout = 30 * time.Minute

// Step reports what a detection is doing and how much of it is done
// (0 to 1), for the movie's card.
type Step func(text string, done float64)

// analyzeShare is the part of a detection's progress bar given to Analyze;
// MatchGrain's trial encodes take the rest.
const analyzeShare = 0.35

// Detect inspects a movie and picks its encoder settings: Analyze, Select,
// then MatchGrain. step reports what it is doing, for the movie's card.
// A failed inspection gives the settings of a typical disc of discType
// and the reasons say so: detection never blocks an encode. The caller
// checks ctx afterwards, because a cancelled detection fails the same way.
func Detect(ctx context.Context, handbrake, path string, hints Hints,
	discType disk.DiscType, step Step) Settings {
	const measuring = "Measuring brightness, grain and subtitles"
	step(measuring, 0)
	analysis, err := analyze(ctx, path, hints, func(done float64) {
		step(measuring, done*analyzeShare)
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
	grainStep := func(text string, done float64) {
		step(text, analyzeShare+done*(1-analyzeShare))
	}
	if err := MatchGrain(ctx, handbrake, path, analysis, &settings,
		grainStep); err != nil {
		settings.Reasons = append(settings.Reasons,
			"grain matching failed ("+err.Error()+"); the estimated grain synthesis is kept")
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

type coresKey struct{}

// WithCores limits the programs a detection runs (ffmpeg, HandBrake,
// grav1synth) to the first cores CPU cores, like the encoder's core
// limit; 0 leaves them all.
func WithCores(ctx context.Context, cores int) context.Context {
	return context.WithValue(ctx, coresKey{}, cores)
}

// command starts a program under the core limit of ctx (see WithCores),
// with taskset.
func command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cores, _ := ctx.Value(coresKey{}).(int)
	if cores <= 0 || cores >= runtime.NumCPU() {
		return exec.CommandContext(ctx, name, args...)
	}
	cpus := "0"
	if cores > 1 {
		cpus = fmt.Sprintf("0-%d", cores-1)
	}
	return exec.CommandContext(ctx, "taskset",
		append([]string{"-c", cpus, name}, args...)...)
}
