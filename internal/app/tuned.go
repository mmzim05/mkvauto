package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/logs"
	"github.com/mmzim/mkvauto/internal/proc"
	"github.com/mmzim/mkvauto/internal/profile"
	"github.com/mmzim/mkvauto/internal/tools"
)

// The tuned pipeline (#121, #128) in the app: a film is queued Tuned and
// this machine's encode worker runs profile.RunTuning and RunFinal on it.
// There is no fallback: a missing tool or a failed tuning fails the item
// with the reason. Extras and every film on a machine that does not encode
// itself (handbrake.no_local_encode) are encoded by HandBrake with the disc
// type's preset.

// tunedMissing lists what the tuned pipeline needs that this machine lacks;
// empty means it can run.
func (a *App) tunedMissing(ctx context.Context) []string {
	var missing []string
	if _, err := exec.LookPath("SvtAv1EncApp"); err != nil {
		missing = append(missing, "SvtAv1EncApp (scripts/build-svtav1.sh)")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		missing = append(missing, "ffmpeg")
	}
	if _, err := tools.Grav1synth(); err != nil {
		missing = append(missing, "grav1synth")
	}
	if err := (profile.PythonMeter{}).Check(ctx); err != nil {
		missing = append(missing, "python with opencv and numpy (MKVAUTO_PYTHON)")
	}
	return missing
}

// useTuned reports whether a film queued now goes through the tuned
// pipeline: only this machine runs it, so not when it leaves encoding to
// workers.
func (a *App) useTuned() bool {
	return !a.cfg().HandBrake.NoLocalEncode
}

// tuneDir is the work folder of one queue item.
func (a *App) tuneDir(id string) string {
	base := a.cfg().HandBrake.TuneDir
	if base == "" {
		data := os.Getenv("XDG_DATA_HOME")
		if data == "" {
			home, _ := os.UserHomeDir()
			data = filepath.Join(home, ".local", "share")
		}
		base = filepath.Join(data, "mkvauto", "tune")
	}
	return filepath.Join(base, id)
}

// encodeTuned encodes one film with the tuned pipeline: tuning (kept in the
// work folder, so a restart goes straight to the final encode), the preset
// (the setting, or asked after tuning), the chunk encode into the partial
// file, then the rename that makes it the film's encode.
func (a *App) encodeTuned(ctx context.Context, item *encode.QueueItem,
	progressCh chan<- float64, logCh chan<- logs.Entry) error {
	source := "encode:" + item.ID
	if missing := a.tunedMissing(ctx); len(missing) > 0 {
		return fmt.Errorf("the tuned encode needs %s", strings.Join(missing, ", "))
	}
	cfg := a.cfg()
	ctx = proc.WithLimits(ctx, cfg.HandBrake.Limits())
	dir := a.tuneDir(item.ID)
	title := item.MovieTitle
	if title == "" {
		title = item.TitleName
	}
	step := func(text string, done float64) {
		a.encodeStep(item.ID, text, done)
		progressCh <- done * 100
	}
	// Tuning is the first 35% of the bar, the final encode the rest.
	lastDone := 0.0
	phase := map[string]float64{"Scenes": 0, "Denoise": 0.05, "Encoder sweeps": 0.15, "Grain": 0.25, "Presets": 0.32, "Report": 0.34}
	res, err := profile.LoadTuning(dir)
	if err != nil {
		set := profile.TuneSettings{Preset: cfg.HandBrake.TunePreset, ParallelWithEncoder: cfg.HandBrake.TuneParallel,
			ReportDir: filepath.Dir(item.DestPath), Title: title}
		if item.Extra {
			set.ReportDir = ""
		}
		score := profile.NewScorer(ctx, func(msg string) { a.recordLog(logs.Warnf(source, "%s", msg)) })
		deps := profile.NewTuneDeps(profile.RealOptions{Src: item.SourcePath, Score: score,
			Grain: profile.GrainOptions{Lossless: true, Seconds: 4},
			Ask:   a.askTunePreset(item.ID, title),
			Progress: func(s string) {
				done, known := phase[s]
				if !known { // a progress line inside a step: keep the bar
					done = lastDone
				}
				lastDone = done
				step("Tuning: "+s, done)
				a.recordLog(logs.Infof(source, "Tuning: %s", s))
			}})
		if res, err = profile.RunTuning(ctx, dir, set, deps); err != nil {
			return fmt.Errorf("tuning: %w", err)
		}
		for _, n := range res.Notes {
			a.recordLog(logs.Infof(source, "  - %s", n))
		}
	} else {
		a.recordLog(logs.Infof(source, "Tuning found from before the restart; encoding with the %s preset", res.Chosen))
	}
	for _, pl := range res.Plans {
		if pl.Name == res.Chosen {
			a.recordLog(logs.Infof(source, "Preset %s: about %s, %s", pl.Name, profile.BytesText(pl.EstBytes), profile.TimeText(pl.EstTime)))
		}
	}
	fps, frames, err := profile.TuneFilm(ctx, item.SourcePath)
	if err != nil {
		return err
	}
	partial := encode.PartialPath(item.DestPath)
	fd := profile.FinalDeps{Parallel: 2, CheckSpots: profile.CheckSpots(float64(frames) / fps),
		Score: profile.NewScorer(ctx, func(msg string) { a.recordLog(logs.Warnf(source, "%s", msg)) }),
		Progress: func(done, total int) {
			if total > 0 {
				step(fmt.Sprintf("Encoding scenes %d of %d", done, total), 0.35+0.65*float64(done)/float64(total))
			}
		}}
	out, err := profile.RunFinal(ctx, item.SourcePath, dir, partial, fps, frames, res, nil, fd)
	if err != nil {
		if out == nil || out.Output == "" {
			os.Remove(partial)
			return fmt.Errorf("final encode: %w", err)
		}
		// Only the end-to-end check failed: the film is made.
		a.recordLog(logs.Warnf(source, "End-to-end check did not run: %v", err))
	}
	for _, c := range out.Checks {
		a.recordLog(logs.Infof(source, "Check at %.0f s: %v, grain %.0f%% of the original", c.At, c.Scores, c.GrainRatio*100))
	}
	if err := os.Rename(partial, item.DestPath); err != nil {
		return fmt.Errorf("keep the encode: %w", err)
	}
	if err := os.RemoveAll(dir); err != nil {
		a.recordLog(logs.Warnf(source, "Could not remove the work folder %s: %v", dir, err))
	}
	progressCh <- 100
	return nil
}

// askTunePreset asks which preset to encode with once tuning is done; no
// answer in time takes balanced (the setting's default).
func (a *App) askTunePreset(id, title string) func(context.Context, []profile.PresetPlan) (string, error) {
	return func(ctx context.Context, plans []profile.PresetPlan) (string, error) {
		type option struct {
			Name    string  `json:"name"`
			Bytes   float64 `json:"bytes"`
			Seconds float64 `json:"seconds"`
			Warning string  `json:"warning,omitempty"`
		}
		var opts []option
		for _, p := range plans {
			opts = append(opts, option{p.Name, p.EstBytes, p.EstTime.Seconds(), p.Warning})
		}
		name, answered := askUser(ctx, a, "encode:"+id, "tune:preset",
			map[string]interface{}{"driveID": "encode:" + id, "movie": title, "options": opts},
			a.tunePresetCh)
		if !answered || name == "" {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			a.recordLog(logs.Infof("encode:"+id, "No answer: encoding with the balanced preset"))
			return "balanced", nil
		}
		a.recordLog(logs.Infof("encode:"+id, "Preset %s chosen", name))
		return name, nil
	}
}

// SubmitTunePreset answers a "tune:preset" question.
func (a *App) SubmitTunePreset(name string) {
	select {
	case a.tunePresetCh <- name:
	default:
	}
}
