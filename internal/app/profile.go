package app

import (
	"context"
	"fmt"
	"time"

	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/profile"
)

// analyzeTimeout bounds the inspection of one movie.
const analyzeTimeout = 15 * time.Minute

// analyzeSlots limits how many movies are inspected at once; each
// inspection runs several ffmpeg decodes, so queuing a whole folder must
// not start them all together.
var analyzeSlots = make(chan struct{}, 2)

// chooseProfile inspects a movie and stores the encoder settings picked
// for it on its queue item, which then becomes available to encoders. If
// the inspection fails, settings follow from the disc type alone and the
// reasons say so: a failed inspection never blocks an encode.
func (a *App) chooseProfile(id, path string, discType disk.DiscType, tmdbID int, clip bool) {
	tag := fmt.Sprintf("[encode:%s] ", id)
	analyzeSlots <- struct{}{}
	defer func() { <-analyzeSlots }()
	ctx, cancel := context.WithTimeout(context.Background(), analyzeTimeout)
	defer cancel()

	if tmdbID == 0 {
		tmdbID = a.tmdbIDForSource(path)
	}
	a.recordLog(tag + "Inspecting the movie to choose encoder settings")
	hints := a.profileHints(tmdbID)
	hints.Clip = clip
	analysis, err := profile.Analyze(ctx, path, hints)
	var settings profile.Settings
	if err != nil {
		a.recordLog(fmt.Sprintf("%sInspection failed (%v); using settings for a typical %s",
			tag, err, discType.String()))
		fallback := fallbackAnalysis(discType)
		fallback.Clip = clip
		settings = profile.Select(fallback)
		settings.Reasons = append([]string{"inspection failed: " + err.Error()}, settings.Reasons...)
	} else {
		settings = profile.Select(analysis)
	}
	if p := a.config.HandBrake.EncoderPreset; p != "" {
		settings.EncoderPreset = p
		settings.Reasons = append(settings.Reasons,
			"encoder preset "+p+" set in the config (handbrake.encoder_preset)")
	}
	a.recordLog(tag + "Profile: " + settings.Class)
	for _, reason := range settings.Reasons {
		a.recordLog(tag + "  - " + reason)
	}
	if err := a.queue.SetProfile(id, &settings); err != nil {
		// The item was removed while it was being inspected.
		a.recordLog(tag + "Dropped the profile: " + err.Error())
		return
	}
	a.emit("queue:update", map[string]interface{}{})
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

// fallbackAnalysis describes a typical disc of a type, for when the file
// cannot be inspected.
func fallbackAnalysis(discType disk.DiscType) *profile.Analysis {
	a := &profile.Analysis{Width: 1920, Height: 1080, BitDepth: 8, FPS: 23.976,
		Range: profile.SDR, GrainLevel: profile.GrainLight, Luma: 0.3}
	switch discType {
	case disk.DiscTypeUHD4K:
		a.Width, a.Height, a.BitDepth, a.Range = 3840, 2160, 10, profile.HDR10
	case disk.DiscTypeDVD:
		a.Width, a.Height = 720, 480
	}
	return a
}
