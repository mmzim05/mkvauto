package rescue

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Phase names a step of the recovery.
type Phase string

// The steps, in the order Run takes them.
const (
	PhaseKey     Phase = "key"
	PhaseImage   Phase = "image"
	PhaseExtract Phase = "extract"
	PhaseLocate  Phase = "locate"
	PhaseRip     Phase = "rip"
	PhaseJoin    Phase = "join"
	PhaseReport  Phase = "report"
)

// ErrNoDamage means the film stream has no damaged stretch: a normal rip
// of the disc image's files has nothing to recover.
var ErrNoDamage = errors.New("the film stream has no damaged stretch")

// DefaultMinSegment is the smallest clean stretch worth ripping: 8 MiB,
// about a second and a half of a Blu-ray film. On a real disc the damage
// comes as patches of zero units with short readable islands between; the
// islands are dropped and the patch counts as one gap.
const DefaultMinSegment = 8 << 20

// Plan says what to recover and where to work.
type Plan struct {
	// Device is the optical drive, such as /dev/sr0.
	Device string `json:"device"`
	// Dir is the work folder; the image, the extracted files, the
	// segments and their rips stay in it until the user deletes them.
	Dir string `json:"dir"`
	// Title is the MakeMKV title of the film.
	Title int `json:"title"`
	// Output is the joined film's file.
	Output string `json:"output"`
	// MinSegment is the smallest clean stretch worth ripping, in bytes
	// (0: every stretch; the app uses DefaultMinSegment).
	MinSegment int64 `json:"min_segment"`
	// RetrySeconds is how long the bad areas are retried after the first
	// pass (0: not at all; the app allows two hours).
	RetrySeconds int `json:"retry_seconds"`
	// Progress is the file the running recovery writes its Progress to,
	// and Adaptive runs it at idle priority.
	Progress string `json:"progress"`
	Adaptive bool   `json:"adaptive"`
}

// Progress is reported as the recovery goes on.
type Progress struct {
	Phase Phase `json:"phase"`
	// Fraction is how far the phase is, 0 to 1.
	Fraction float64 `json:"fraction"`
	// Disc is the image's numbers while it is being read.
	Disc *MapStats `json:"disc,omitempty"`
}

// Result is what a recovery found and made.
type Result struct {
	// Disc is what the image holds.
	Disc MapStats `json:"disc"`
	// Film is the stream file the film is in, Damage its bad stretches.
	Film   string  `json:"film"`
	Damage []Range `json:"damage"`
	// Parts are the clean stretches; Failed those MakeMKV could not rip.
	Parts  Parts     `json:"parts"`
	Failed []Segment `json:"failed"`
	// Gaps is the film lost, on the disc's timeline.
	Gaps GapReport `json:"gaps"`
	// Passes and Samples tell how reading the disc went: how long each
	// pass took, and how much was read as time went on.
	Passes  []Pass   `json:"passes"`
	Samples []Sample `json:"samples"`
	// Dropped lists tracks some segments have and others lack; they are
	// not in the joined film.
	Dropped []string `json:"dropped"`
	// Warnings are problems that did not stop the recovery.
	Warnings []string `json:"warnings"`
	// Joined is the finished film.
	Joined string `json:"joined"`
}

// job is one run of Run: the steps share what it knows so far.
type job struct {
	plan   Plan
	runner Runner
	report func(Progress)
	result Result
	ripped []ripped
	// started is when Run began; points are the film's entry points.
	started time.Time
	points  EntryPoints
}

func (j *job) image() string   { return filepath.Join(j.plan.Dir, "disc.iso") }
func (j *job) mapPath() string { return filepath.Join(j.plan.Dir, "disc.map") }
func (j *job) backup() string  { return filepath.Join(j.plan.Dir, "backup") }

func (j *job) progress(phase Phase, fraction float64, disc *MapStats) {
	if j.report != nil {
		j.report(Progress{Phase: phase, Fraction: fraction, Disc: disc})
	}
}

// Run recovers the film: it images the disc, finds the damaged stretches
// of the film stream, rips each clean stretch and joins them into
// plan.Output. It resumes from what plan.Dir already holds. report may be
// nil.
func Run(ctx context.Context, plan Plan, runner Runner, report func(Progress)) (*Result, error) {
	j := &job{plan: plan, runner: runner, report: report, started: time.Now()}
	if err := os.MkdirAll(plan.Dir, 0o755); err != nil {
		return nil, fmt.Errorf("recover: %w", err)
	}
	steps := []struct {
		phase Phase
		run   func(context.Context) error
	}{
		{PhaseKey, j.captureKey},
		{PhaseImage, j.readDisc},
		{PhaseExtract, j.extract},
		{PhaseLocate, j.locate},
		{PhaseRip, j.ripSegments},
		{PhaseJoin, j.join},
		{PhaseReport, j.annotate},
	}
	for _, step := range steps {
		j.progress(step.phase, 0, nil)
		if err := step.run(ctx); err != nil {
			return nil, err
		}
		j.progress(step.phase, 1, nil)
	}
	return &j.result, nil
}

// locate finds the film stream, the biggest one on the disc, and cuts it
// at its damaged stretches.
func (j *job) locate(context.Context) error {
	film, err := biggestStream(filepath.Join(j.backup(), "BDMV", "STREAM"))
	if err != nil {
		return err
	}
	damage, err := FindDamage(film)
	if err != nil {
		return err
	}
	if len(damage) == 0 {
		return fmt.Errorf("recover %s: %w", film, ErrNoDamage)
	}
	segments := filepath.Join(j.plan.Dir, "segments")
	if err := os.MkdirAll(segments, 0o755); err != nil {
		return fmt.Errorf("recover: %w", err)
	}
	parts, err := Split(film, damage, segments, j.plan.MinSegment)
	if err != nil {
		return err
	}
	j.result.Film, j.result.Damage, j.result.Parts = film, damage, parts
	return nil
}

// biggestStream returns the largest m2ts file of dir.
func biggestStream(dir string) (string, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.m2ts"))
	if err != nil {
		return "", fmt.Errorf("find the film stream: %w", err)
	}
	var biggest string
	var size int64
	for _, file := range files {
		info, err := os.Stat(file)
		if err != nil {
			return "", fmt.Errorf("find the film stream: %w", err)
		}
		if info.Size() > size {
			biggest, size = file, info.Size()
		}
	}
	if biggest == "" {
		return "", fmt.Errorf("find the film stream: no m2ts files in %s", dir)
	}
	return biggest, nil
}
