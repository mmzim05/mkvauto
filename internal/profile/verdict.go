package profile

import (
	"fmt"
	"math"
	"slices"
	"sort"
)

// The owner looks at the worst sections of an encode (raw left, encode
// right) and says what they see. The verdicts are saved with the sections
// (.mkvauto-quality.json) and let the numbers be calibrated against the eye:
// which measure separates the sections judged fine from the soft ones, and
// at what value.
const (
	VerdictFine       = "fine"
	VerdictLittleSoft = "little-soft"
	VerdictSoft       = "soft"
	VerdictBanding    = "banding"
	VerdictOther      = "other"
)

// Verdicts are the choices, in the order the page shows them.
var Verdicts = []string{VerdictFine, VerdictLittleSoft, VerdictSoft, VerdictBanding, VerdictOther}

// sectionMatch is how close (seconds) a new section must be to an old one to
// be the same place.
const sectionMatch = 0.5

// SetVerdict records what the owner saw in the section at at; an empty
// verdict takes it back.
func SetVerdict(dir string, at float64, verdict string) error {
	if verdict != "" && !slices.Contains(Verdicts, verdict) {
		return fmt.Errorf("unknown verdict %q", verdict)
	}
	quality, err := LoadQuality(dir)
	if err != nil {
		return err
	}
	if quality == nil {
		return fmt.Errorf("nothing is measured for this movie yet")
	}
	for i := range quality.Sections {
		if math.Abs(quality.Sections[i].At-at) < sectionMatch {
			quality.Sections[i].Verdict = verdict
			return SaveQuality(dir, quality)
		}
	}
	return fmt.Errorf("no section at %.1f s", at)
}

// carryVerdicts keeps the verdicts of an earlier check on the sections that
// are measured again at the same places of the same encode (a new encode
// looks different, so the owner's words about the old one do not carry).
func carryVerdicts(now, before *Quality) {
	if before == nil || before.Encoded.Bytes != now.Encoded.Bytes {
		return
	}
	for i := range now.Sections {
		for _, old := range before.Sections {
			if old.Verdict != "" && math.Abs(old.At-now.Sections[i].At) < sectionMatch {
				now.Sections[i].Verdict = old.Verdict
			}
		}
	}
}

// Judged is a section the owner gave a verdict, with its film.
type Judged struct {
	Film string `json:"film"`
	Section
}

// A measure of the calibration: how well it separates the sections judged
// fine from the soft ones (a little soft or soft).
type MeasureFit struct {
	Name string `json:"name"`
	// Setting is the tuning setting the threshold would become ("" when the
	// loop has none for this measure).
	Setting string `json:"setting,omitempty"`
	// Threshold: a section at or above it is fine, below it soft.
	Threshold float64 `json:"threshold"`
	// Accuracy is the share of the judged sections the threshold sorts the
	// way the owner did, fine and soft counted equally (0.5 = no better than
	// chance). FineMin and SoftMax are the lowest fine and highest soft value.
	Accuracy float64 `json:"accuracy"`
	FineMin  float64 `json:"fine_min"`
	SoftMax  float64 `json:"soft_max"`
}

// Calibration is what the verdicts say about the numbers.
type Calibration struct {
	Films   int `json:"films"`
	Fine    int `json:"fine"`
	Soft    int `json:"soft"`
	Banding int `json:"banding"`
	Other   int `json:"other"`
	// Enough is true when there are CalibrationMin fine and soft sections.
	Enough   bool         `json:"enough"`
	Measures []MeasureFit `json:"measures"`
}

// CalibrationMin is how many sections of each kind (fine, soft) the owner
// must have judged before thresholds are suggested.
const CalibrationMin = 3

// calibrationMeasures read a section as a number where higher is better.
var calibrationMeasures = []struct {
	name, setting string
	value         func(Section) (float64, bool)
}{
	{"VMAF mean", "tuningVMAFMean", func(s Section) (float64, bool) { return s.VMAF, true }},
	{"VMAF worst frame", "tuningVMAFLow", func(s Section) (float64, bool) { return s.VMAFMin, true }},
	{"detail (SSIM with grain smoothed)", "", func(s Section) (float64, bool) { return s.Detail, s.HasDetail }},
	{"XPSNR", "", func(s Section) (float64, bool) { return s.XPSNR, s.XPSNR > 0 }},
	{"SSIM", "", func(s Section) (float64, bool) { return s.SSIM, true }},
}

// Calibrate compares the owner's verdicts with the measures of the sections:
// for each measure the threshold that sorts the fine from the soft sections
// best (a midpoint between two neighbouring values, so the threshold has
// room on both sides).
func Calibrate(sections []Judged) Calibration {
	var c Calibration
	films := map[string]bool{}
	var fine, soft []Section
	for _, j := range sections {
		films[j.Film] = true
		switch j.Verdict {
		case VerdictFine:
			c.Fine++
			fine = append(fine, j.Section)
		case VerdictLittleSoft, VerdictSoft:
			c.Soft++
			soft = append(soft, j.Section)
		case VerdictBanding:
			c.Banding++
		case VerdictOther:
			c.Other++
		}
	}
	c.Films = len(films)
	c.Enough = len(fine) >= CalibrationMin && len(soft) >= CalibrationMin
	if !c.Enough {
		return c
	}
	for _, m := range calibrationMeasures {
		var f, s []float64
		for _, sec := range fine {
			if v, ok := m.value(sec); ok {
				f = append(f, v)
			}
		}
		for _, sec := range soft {
			if v, ok := m.value(sec); ok {
				s = append(s, v)
			}
		}
		if len(f) < CalibrationMin || len(s) < CalibrationMin {
			continue
		}
		c.Measures = append(c.Measures, bestThreshold(m.name, m.setting, f, s))
	}
	sort.SliceStable(c.Measures, func(i, j int) bool { return c.Measures[i].Accuracy > c.Measures[j].Accuracy })
	return c
}

// bestThreshold finds the value that sorts fine (at or above) from soft
// (below) with the most sections right, fine and soft weighing equally.
func bestThreshold(name, setting string, fine, soft []float64) MeasureFit {
	fit := MeasureFit{Name: name, Setting: setting, FineMin: slices.Min(fine), SoftMax: slices.Max(soft)}
	values := append(slices.Clone(fine), soft...)
	sort.Float64s(values)
	best := -1.0
	for i := 0; i+1 <= len(values); i++ {
		// A threshold below the lowest value and between each pair.
		var t float64
		if i == 0 {
			t = values[0] - 1e-9
		} else {
			t = (values[i-1] + values[i]) / 2
		}
		var fineRight, softRight int
		for _, v := range fine {
			if v >= t {
				fineRight++
			}
		}
		for _, v := range soft {
			if v < t {
				softRight++
			}
		}
		accuracy := (float64(fineRight)/float64(len(fine)) + float64(softRight)/float64(len(soft))) / 2
		if accuracy > best+1e-12 {
			best, fit.Threshold, fit.Accuracy = accuracy, t, accuracy
		}
	}
	return fit
}
