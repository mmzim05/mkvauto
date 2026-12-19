package app

import (
	"fmt"
	"math"
	"time"

	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/profile"
)

// GetQuality returns what the last check of a movie's encode against its
// raw measured (profile.Quality), or nil for a movie checked before the
// data was saved: the page then shows the text report only.
func (a *App) GetQuality(id string) (*profile.Quality, error) {
	if _, err := a.lib().Get(id); err != nil {
		return nil, err
	}
	return profile.LoadQuality(a.lib().Dir(id))
}

// MeasureQuality checks a movie's encode against its raw again on the
// sections the selector worked on, as a movie task (one at a time, at idle
// priority, cancelable like the others). The page hears of the new data
// with rips:update.
func (a *App) MeasureQuality(id string) error {
	movie, err := a.lib().Get(id)
	if err != nil {
		return err
	}
	if movie.Path == "" || movie.EncodedPath == "" {
		return fmt.Errorf("%s needs its raw rip and its encode to be compared", id)
	}
	a.tasks.Add(id, taskReport)
	return nil
}

// SetSectionVerdict saves what the owner saw in the section of a movie's
// encode that starts at at: fine, little-soft, soft, banding or other ("" takes
// it back). The verdicts calibrate the quality thresholds (GetCalibration).
func (a *App) SetSectionVerdict(id string, at float64, verdict string) error {
	if _, err := a.lib().Get(id); err != nil {
		return err
	}
	return profile.SetVerdict(a.lib().Dir(id), at, verdict)
}

// GetCalibration compares the owner's verdicts on every movie's sections
// with the measures and suggests thresholds that separate them.
func (a *App) GetCalibration() (profile.Calibration, error) {
	movies, err := a.lib().Movies()
	if err != nil {
		return profile.Calibration{}, err
	}
	var judged []profile.Judged
	for _, movie := range movies {
		quality, err := profile.LoadQuality(a.lib().Dir(movie.ID))
		if err != nil || quality == nil {
			continue
		}
		for _, section := range quality.Sections {
			if section.Verdict != "" {
				judged = append(judged, profile.Judged{Film: movie.ID, Section: section})
			}
		}
	}
	return profile.Calibrate(judged), nil
}

// calibratedSettings are the settings a calibration may change: the VMAF
// thresholds of the encoder tuning.
var calibratedSettings = map[string]string{
	"tuningVMAFMean": "vmaf_mean", "tuningVMAFLow": "vmaf_low"}

// AcceptCalibration takes the owner's yes to a suggested threshold: it
// becomes the setting (to the next 0.5) and a candidate for the knowledge
// ledger, which holds it until it is reviewed into a finding.
func (a *App) AcceptCalibration(setting string, value float64) error {
	key, ok := calibratedSettings[setting]
	if !ok {
		return fmt.Errorf("%s is not calibrated by verdicts", setting)
	}
	if value <= 0 || value > 100 || math.IsNaN(value) {
		return fmt.Errorf("a VMAF threshold of %g is not between 0 and 100", value)
	}
	value = math.Round(value*2) / 2
	if err := config.WriteTuningThreshold(a.configPath, key, value); err != nil {
		return err
	}
	a.UpdateConfig(func(c *config.Config) {
		if setting == "tuningVMAFMean" {
			c.HandBrake.Tuning.VMAFMean = value
		} else {
			c.HandBrake.Tuning.VMAFLow = value
		}
	})
	return profile.RecordCandidate(profile.Finding{
		ID:        fmt.Sprintf("calibration-%s-%s", key, time.Now().Format("20060102-150405")),
		Parameter: "threshold:" + key, From: value, To: value, Verdict: "good",
		Evidence: fmt.Sprintf("the owner's verdicts on sections separate fine from soft at %s %g", key, value),
		Date:     time.Now().Format("2006-01-02")})
}
