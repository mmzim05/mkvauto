package profile

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// No film may take longer than CapHours to tune and encode, and it should
// take TargetHours or less. The tuning times a trial encode of one typical
// clip at the film's preset on this worker, projects the whole film's encode
// from it and takes the slowest preset (the best compression) whose
// projection fits the target; failing that the slowest that fits the cap;
// failing that the fastest, saying the cap is exceeded.
const (
	DefaultCapHours    = 6.0
	DefaultTargetHours = 4.0
	// budgetOverhead covers what an encode adds to the encoder's own time:
	// the grain table written afterwards, muxing, and clips that are easier
	// than the film's average.
	budgetOverhead = 1.15
	// fastestPreset is the fastest SVT-AV1 preset the search may use.
	fastestPreset = 10
)

// presetChoice is what choosePreset decided.
type presetChoice struct {
	Preset    int
	Projected time.Duration
	// Fits is "target", "cap" or "" when even the fastest preset is over the cap.
	Fits  string
	Tried []presetTry
}

type presetTry struct {
	Preset    int
	Projected time.Duration
}

// choosePreset walks the presets from start (the slowest wanted) to
// fastest, asks measure for the projected encode time of each, and returns
// the slowest that fits target, else the slowest that fits cap, else
// fastest. It stops at the first that fits the target.
func choosePreset(start, fastest int, target, limit time.Duration,
	measure func(preset int) (time.Duration, error)) (presetChoice, error) {
	var choice presetChoice
	capPreset := -1
	var capTime time.Duration
	var last presetTry
	for preset := start; preset <= max(fastest, start); preset++ {
		projected, err := measure(preset)
		if err != nil {
			return choice, err
		}
		last = presetTry{preset, projected}
		choice.Tried = append(choice.Tried, last)
		if projected <= target {
			choice.Preset, choice.Projected, choice.Fits = preset, projected, "target"
			return choice, nil
		}
		if capPreset < 0 && projected <= limit {
			capPreset, capTime = preset, projected
		}
	}
	if capPreset >= 0 {
		choice.Preset, choice.Projected, choice.Fits = capPreset, capTime, "cap"
		return choice, nil
	}
	choice.Preset, choice.Projected = last.Preset, last.Projected
	return choice, nil
}

// project is the encode time of a film of frames frames from a clip that
// took clipTime for clipFrames frames, of which startup is the program's own
// start.
func project(frames, clipFrames float64, clipTime, startup time.Duration) time.Duration {
	work := clipTime - startup
	if work <= 0 || clipFrames <= 0 {
		return 0
	}
	seconds := work.Seconds() / clipFrames * frames * budgetOverhead
	return time.Duration(seconds * float64(time.Second))
}

// budget says the limits the tuning keeps: the unset ones are the defaults.
func (t Tuning) budget() (target, limit time.Duration) {
	hours := func(h, fallback float64) time.Duration {
		if h <= 0 {
			h = fallback
		}
		return time.Duration(h * float64(time.Hour))
	}
	target = hours(t.TargetHours, DefaultTargetHours)
	return target, max(hours(t.CapHours, DefaultCapHours), target)
}

// fitBudget times a trial encode of the clip at each preset and sets the
// film's encoder preset and projected time. A failure keeps the preset.
func (trial *detailTrial) fitBudget(ctx context.Context, tuning Tuning, analysis *Analysis,
	settings *Settings) {
	target, limit := tuning.budget()
	start, err := strconv.Atoi(settings.EncoderPreset)
	if err != nil || analysis.FPS <= 0 || len(trial.clips) == 0 {
		return
	}
	index := trial.typicalClip()
	frames := analysis.Duration * analysis.FPS
	clipFrames := grainMatchSeconds * analysis.FPS
	trial.progress("Timing the encode", 0.95)
	startup, err := trial.startup(ctx)
	if err != nil {
		settings.Reasons = append(settings.Reasons, "the encode time could not be projected ("+err.Error()+"): the preset is kept")
		return
	}
	choice, err := choosePreset(start, fastestPreset, target, limit,
		func(preset int) (time.Duration, error) {
			took, err := trial.timeEncode(ctx, index, settings, strconv.Itoa(preset))
			if err != nil {
				return 0, err
			}
			return project(frames, clipFrames, took, startup), nil
		})
	if err != nil {
		settings.Reasons = append(settings.Reasons, "the encode time could not be projected ("+err.Error()+"): the preset is kept")
		return
	}
	settings.EncoderPreset = strconv.Itoa(choice.Preset)
	settings.ProjectedSeconds = int64(choice.Projected.Seconds())
	settings.Reasons = append(settings.Reasons, budgetReason(choice, start, target, limit))
}

// budgetReason says the preset taken and the time it should need.
func budgetReason(choice presetChoice, start int, target, limit time.Duration) string {
	tried := ""
	for _, t := range choice.Tried {
		tried += fmt.Sprintf("; preset %d would take about %s", t.Preset, hoursMinutes(t.Projected))
	}
	switch choice.Fits {
	case "target":
		if choice.Preset == start {
			return fmt.Sprintf("time budget: preset %d, the encode should take about %s (target %s, cap %s)",
				choice.Preset, hoursMinutes(choice.Projected), hoursMinutes(target), hoursMinutes(limit))
		}
		return fmt.Sprintf("time budget: preset %d instead of %d so the encode takes about %s, within the %s target (cap %s)%s",
			choice.Preset, start, hoursMinutes(choice.Projected), hoursMinutes(target), hoursMinutes(limit), tried)
	case "cap":
		return fmt.Sprintf("time budget: preset %d, about %s: over the %s target, within the %s cap; no faster preset was needed for the cap%s",
			choice.Preset, hoursMinutes(choice.Projected), hoursMinutes(target), hoursMinutes(limit), tried)
	}
	return fmt.Sprintf("time budget EXCEEDED: even the fastest preset %d needs about %s, over the %s cap; going on with it%s",
		choice.Preset, hoursMinutes(choice.Projected), hoursMinutes(limit), tried)
}

func hoursMinutes(d time.Duration) string {
	minutes := int(d.Round(time.Minute) / time.Minute)
	return fmt.Sprintf("%d h %02d min", minutes/60, minutes%60)
}

// typicalClip is the clip that stands for the film's average: the typical
// one, else the heaviest-weighted.
func (trial *detailTrial) typicalClip() int {
	best := 0
	for i, spot := range trial.spots {
		if spot.Kind == difficultyTypical {
			return i
		}
		if spot.Weight > trial.spots[best].Weight {
			best = i
		}
	}
	return best
}

// startup is how long the encoder takes to start and finish one frame, the
// part of a trial's time that does not grow with the film.
func (trial *detailTrial) startup(ctx context.Context) (time.Duration, error) {
	out := filepath.Join(trial.dir, "startup.mkv")
	defer os.Remove(out)
	began := time.Now()
	if err := detailEncodeWith(ctx, trial.handbrake, trial.clips[trial.typicalClip()], out,
		trial.settings, trial.settings.Quality, detailPreset, "--stop-at", "frames:1"); err != nil {
		return 0, err
	}
	return time.Since(began), nil
}

// timeEncode is how long a trial encode of clip index takes at preset.
func (trial *detailTrial) timeEncode(ctx context.Context, index int, settings *Settings,
	preset string) (time.Duration, error) {
	out := filepath.Join(trial.dir, "timed.mkv")
	defer os.Remove(out)
	began := time.Now()
	if err := detailEncodeWith(ctx, trial.handbrake, trial.clips[index], out, settings,
		settings.Quality, preset); err != nil {
		return 0, err
	}
	return time.Since(began), nil
}
