package profile

import (
	"fmt"
	"math"
)

// Thresholds are the quality a trial encode must reach for its CRF to
// pass, the numbers of docs/encode-tuning-report.md. They are settings
// (handbrake.tuning), and travel with a job to remote workers in
// Hints.Tuning, so every worker tunes to the same target.
type Thresholds struct {
	// VMAFMean and VMAFLow: the mean and the 1% low VMAF of the trial
	// encodes against their lossless clips.
	VMAFMean float64 `json:"vmaf_mean,omitempty"`
	VMAFLow  float64 `json:"vmaf_low,omitempty"`
	// CambiMargin: how much banding (CAMBI) the encode may show beyond the
	// clips' own.
	CambiMargin float64 `json:"cambi_margin,omitempty"`
	// DetailLoss: the share of the clips' fine detail the encode may lose
	// (0.02 = 2%).
	DetailLoss float64 `json:"detail_loss,omitempty"`
	// Softness: the share of the clips' edge strength the encode may lose
	// before it counts as blurry (0.1 = 10%). VMAF's mean can hide it.
	Softness float64 `json:"softness,omitempty"`
}

// The defaults, from the measurements in docs/encode-tuning-report.md.
const (
	DefaultVMAFMean    = 96.0
	DefaultVMAFLow     = 92.0
	DefaultCambiMargin = 0.5
	DefaultDetailLoss  = 0.02
	DefaultSoftness    = 0.10
)

// DefaultThresholds are the thresholds of a setting that was never set.
func DefaultThresholds() Thresholds {
	return Thresholds{VMAFMean: DefaultVMAFMean, VMAFLow: DefaultVMAFLow,
		CambiMargin: DefaultCambiMargin, DetailLoss: DefaultDetailLoss,
		Softness: DefaultSoftness}
}

// WithDefaults fills the unset fields (a VMAF of 0 asks for nothing, so 0
// means unset).
func (t Thresholds) WithDefaults() Thresholds {
	defaults := DefaultThresholds()
	if t.VMAFMean <= 0 {
		t.VMAFMean = defaults.VMAFMean
	}
	if t.VMAFLow <= 0 {
		t.VMAFLow = defaults.VMAFLow
	}
	if t.CambiMargin <= 0 {
		t.CambiMargin = defaults.CambiMargin
	}
	if t.DetailLoss <= 0 {
		t.DetailLoss = defaults.DetailLoss
	}
	if t.Softness <= 0 {
		t.Softness = defaults.Softness
	}
	return t
}

// Validate refuses a threshold the loop cannot work with: VMAF from 0 to
// 100, the banding margin not negative, the detail loss a share of 0 to 1.
func (t Thresholds) Validate() error {
	switch {
	case t.VMAFMean < 0 || t.VMAFMean > 100 || math.IsNaN(t.VMAFMean):
		return fmt.Errorf("VMAF mean %g is not between 0 and 100", t.VMAFMean)
	case t.VMAFLow < 0 || t.VMAFLow > 100 || math.IsNaN(t.VMAFLow):
		return fmt.Errorf("VMAF 1%% low %g is not between 0 and 100", t.VMAFLow)
	case t.CambiMargin < 0 || math.IsNaN(t.CambiMargin):
		return fmt.Errorf("the CAMBI margin %g is negative", t.CambiMargin)
	case t.DetailLoss < 0 || t.DetailLoss > 1 || math.IsNaN(t.DetailLoss):
		return fmt.Errorf("the detail loss limit %g is not between 0 and 1", t.DetailLoss)
	case t.Softness < 0 || t.Softness > 1 || math.IsNaN(t.Softness):
		return fmt.Errorf("the softness limit %g is not between 0 and 1", t.Softness)
	}
	return nil
}

// Measures are what a trial encode scored on the clips.
type Measures struct {
	// Detail is the share of the fine detail lost; VMAF the mean and Low
	// the 1% low VMAF; Cambi the worst banding of the encode, SourceCambi
	// that of the clips.
	Detail, VMAF, Low, Cambi, SourceCambi, Softness float64
	// XPSNR is the weighted mean of the clips' XPSNR in dB (xpsnr.go). It is
	// only reported: no threshold uses it yet (#110).
	XPSNR float64
}

// Floors are the measures that are never traded for size, the guard
// against a blurry or mushy picture: the detail lost, the VMAF 1% low, the
// banding and the softness. The VMAF mean is the soft goal: a step that
// saves enough size is taken while it stays above its threshold.

// Score is how far the measures are from the thresholds as one number, the
// loop's loss: the worst of the four, each as a multiple of what it may
// be, so 1 is exactly at a limit and above 1 fails.
func (t Thresholds) Score(m Measures) float64 {
	t = t.WithDefaults()
	// A limit of nothing would divide by zero: a floor keeps a score finite.
	room := func(limit, floor float64) float64 { return math.Max(limit, floor) }
	return math.Max(
		math.Max(m.Detail/room(t.DetailLoss, 0.001),
			(100-m.VMAF)/room(100-t.VMAFMean, 0.05)),
		math.Max(
			math.Max((100-m.Low)/room(100-t.VMAFLow, 0.05),
				m.Cambi/room(m.SourceCambi+t.CambiMargin, 0.05)),
			m.Softness/room(t.Softness, 0.005)))
}

// describe names the thresholds for the report.
func (t Thresholds) describe() string {
	t = t.WithDefaults()
	return fmt.Sprintf("VMAF mean >= %g, 1%% low >= %g, CAMBI <= the clips' + %g, detail loss <= %.1f%%, softness <= %.0f%%",
		t.VMAFMean, t.VMAFLow, t.CambiMargin, 100*t.DetailLoss, 100*t.Softness)
}

// Binding names the measure that scores worst: what stopped a climb.
func (t Thresholds) Binding(m Measures) string {
	t = t.WithDefaults()
	scores := []struct {
		name  string
		score float64
	}{
		{"detail loss", m.Detail / math.Max(t.DetailLoss, 0.001)},
		{"VMAF mean", (100 - m.VMAF) / math.Max(100-t.VMAFMean, 0.05)},
		{"VMAF 1% low", (100 - m.Low) / math.Max(100-t.VMAFLow, 0.05)},
		{"banding", m.Cambi / math.Max(m.SourceCambi+t.CambiMargin, 0.05)},
		{"softness", m.Softness / math.Max(t.Softness, 0.005)},
	}
	worst := scores[0]
	for _, s := range scores[1:] {
		if s.score > worst.score {
			worst = s
		}
	}
	return worst.name
}
