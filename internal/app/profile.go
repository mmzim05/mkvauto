package app

import (
	"context"

	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/logs"
	"github.com/mmzim/mkvauto/internal/proc"
	"github.com/mmzim/mkvauto/internal/profile"
)

// detectNext detects the settings of the next movie that waits for them,
// on this machine; it reports whether there was one. The local encode
// worker calls it before taking an encode, so this machine, like every
// worker, does one job at a time and detects before it encodes.
func (a *App) detectNext(ctx context.Context) bool {
	item := a.queue.ClaimAnalysis(localWorkerID, a.hub.LocalName(), 0)
	if item == nil {
		return false
	}
	a.emit("queue:update", map[string]interface{}{})
	a.detectLocally(ctx, *item)
	return true
}

// detectLocally inspects a claimed movie on this machine and stores the
// encoder settings picked for it, which lets encoders take it.
func (a *App) detectLocally(parent context.Context, item encode.QueueItem) {
	source := "encode:" + item.ID
	ctx, cancel := context.WithTimeout(parent, profile.DetectTimeout)
	defer cancel()
	ctx = proc.WithLimits(ctx, a.cfg().HandBrake.Limits())
	ctx = a.visionContext(ctx)
	step := func(text string, done float64) {
		if a.queue.SetAnalysisStep(item.ID, text, done*100) {
			a.recordLog(logs.Infof(source, "%s", text))
		}
		a.emit("queue:update", map[string]interface{}{})
	}
	settings := profile.Detect(ctx, a.cfg().HandBrake.BinaryPath, item.SourcePath,
		a.detectHints(item), item.DiscType, step)
	if parent.Err() != nil {
		// Shutting down: the movie is detected again on the next start.
		a.queue.Release(item.ID, localWorkerID)
		return
	}
	a.finishDetect(item.ID, localWorkerID, settings)
}

// finishDetect stores the settings a worker detected for a movie, after
// the config's encoder preset override, and logs why each was chosen.
func (a *App) finishDetect(id, worker string, settings profile.Settings) error {
	source := "encode:" + id
	if p := a.cfg().HandBrake.EncoderPreset; p != "" {
		settings.EncoderPreset = p
		settings.Reasons = append(settings.Reasons,
			"encoder preset "+p+" set in the config (handbrake.encoder_preset)")
	}
	if err := a.queue.SetProfile(id, worker, &settings); err != nil {
		// The item was removed or handed elsewhere during the inspection.
		a.recordLog(logs.Errorf(source, "Dropped the detected settings: %v", err))
		return err
	}
	a.recordLog(logs.Infof(source, "Profile: %s", settings.Class))
	for _, reason := range settings.Reasons {
		a.recordLog(logs.Infof(source, "  - %s", reason))
	}
	a.emit("queue:update", map[string]interface{}{})
	return nil
}

// detectHints are the facts about a queued movie that come from outside
// the file: its TMDB genres, whether it is a loose clip, and how its
// subtitles are read.
func (a *App) detectHints(item encode.QueueItem) profile.Hints {
	hints := a.profileHints(a.tmdbIDOf(item))
	hints.Clip = item.Clip
	tuning := a.cfg().HandBrake.Tuning
	hints.Tuning = profile.Tuning{Spots: tuning.Spots, Passes: tuning.Passes,
		Tolerance: tuning.Tolerance, Attempts: tuning.Attempts,
		MinSaving: tuning.MinSaving,
		CapHours:  tuning.CapHours, TargetHours: tuning.TargetHours,
		Thresholds: profile.Thresholds{VMAFMean: tuning.VMAFMean,
			VMAFLow: tuning.VMAFLow, CambiMargin: tuning.CambiMargin,
			DetailLoss: tuning.DetailLoss, Softness: tuning.Softness}}
	a.subtitleHints(&hints)
	return hints
}

// profileHints are the facts about a movie that come from TMDB.
func (a *App) profileHints(tmdbID int) profile.Hints {
	client := a.tmdbClient
	if client == nil || tmdbID == 0 {
		return profile.Hints{}
	}
	movie, err := client.MovieByID(tmdbID)
	if err != nil {
		return profile.Hints{}
	}
	hints := profile.Hints{}
	for _, g := range movie.Genres {
		hints.Genres = append(hints.Genres, g.Name)
	}
	return hints
}

// tmdbIDOf is the TMDB ID of the movie a queue item belongs to: its own
// raw file's, or for an extra the film's.
func (a *App) tmdbIDOf(item encode.QueueItem) int {
	if item.Extra {
		if movie, err := a.lib().Get(item.Movie); err == nil {
			return movie.TMDBID
		}
		return 0
	}
	return a.tmdbIDForSource(item.SourcePath)
}

// tmdbIDForSource finds the TMDB ID of the library movie with this raw file.
func (a *App) tmdbIDForSource(path string) int {
	movies, err := a.lib().Movies()
	if err != nil {
		return 0
	}
	for _, m := range movies {
		if m.Path == path {
			return m.TMDBID
		}
	}
	return 0
}

// encodeStep shows a step after this machine's HandBrake ends (the grain
// table) on the movie's card, with its own progress.
func (a *App) encodeStep(id, text string, done float64) {
	if a.queue.SetAnalysisStep(id, text, done*100) {
		a.recordLog(logs.Infof("encode:"+id, "%s", text))
	}
	a.emit("queue:update", map[string]interface{}{})
}
