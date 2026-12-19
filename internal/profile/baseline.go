package profile

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// BaselineFile is where the results per film of the last accepted tuning are
// kept (numbers only, never the clips): internal/profile/testdata.
const BaselineFile = "internal/profile/testdata/baseline.json"

// FilmResult is what the selector chose for a film's test clips and how the
// encode scored against them (clips tune).
type FilmResult struct {
	Class   string  `json:"class"`
	CRF     float64 `json:"crf"`
	Options string  `json:"options"`
	// Table: the film's grain table was used.
	Table bool `json:"grain_table"`
	// SizePercent is the encode's size as a share of the clips'.
	SizePercent float64 `json:"size_percent"`
	// Saving is the estimated saving against the whole raw when known.
	Saving      float64 `json:"saving_percent,omitempty"`
	VMAF        float64 `json:"vmaf"`
	VMAFLow     float64 `json:"vmaf_low"`
	DetailAvg   float64 `json:"detail_avg"`
	DetailWorst float64 `json:"detail_worst"`
	// GrainKept is the encode's fine grain as a share of the raw's (1 = same).
	GrainKept float64 `json:"grain_kept"`
	Trials    int     `json:"trials"`
	// Verdicts count what the owner said about the film's sections
	// (verdict.go): fine, little-soft, soft, banding, other.
	Verdicts map[string]int `json:"verdicts,omitempty"`
	// Outcome is what the warm start learns from this film (warmstart.go).
	Outcome *Outcome `json:"outcome,omitempty"`
}

// Baseline is the saved results.
type Baseline struct {
	Version int                   `json:"version"`
	Updated string                `json:"updated"`
	Reason  string                `json:"reason"`
	Films   map[string]FilmResult `json:"films"`
}

// Tolerances are how far a film may move from its baseline before the check
// fails: quality may not fall more than these, size may not grow more than
// SizeGrowth (0.05 = 5%) without a recorded reason.
type Tolerances struct {
	VMAF, Detail, Grain, SizeGrowth float64
}

// DefaultTolerances: a point of VMAF, 0.03 of detail, a tenth of the grain,
// 5% of size.
var DefaultTolerances = Tolerances{VMAF: 1, Detail: 0.03, Grain: 0.10, SizeGrowth: 0.05}

// LoadBaseline reads the baseline at path; none is (nil, nil).
func LoadBaseline(path string) (*Baseline, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var b Baseline
	if err := json.Unmarshal(data, &b); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return &b, nil
}

// SaveBaseline writes the baseline, with why it changed.
func SaveBaseline(path string, films map[string]FilmResult, reason string) error {
	b := Baseline{Version: 1, Updated: time.Now().Format("2006-01-02"),
		Reason: reason, Films: films}
	data, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

// CheckBaseline compares new results with the baseline and returns what
// regressed: a film missing from the new results, quality below the
// tolerance, a floor of the thresholds broken, or a size that grew too much.
func CheckBaseline(old *Baseline, now map[string]FilmResult, tol Tolerances,
	th Thresholds) []string {
	th = th.WithDefaults()
	var problems []string
	films := make([]string, 0, len(old.Films))
	for film := range old.Films {
		films = append(films, film)
	}
	sort.Strings(films)
	for _, film := range films {
		before := old.Films[film]
		after, ok := now[film]
		switch {
		case !ok:
			problems = append(problems, film+": not measured")
			continue
		case after.VMAFLow < th.VMAFLow && before.VMAFLow >= th.VMAFLow:
			problems = append(problems, fmt.Sprintf("%s: VMAF 1%% low %.1f broke the floor %.0f (was %.1f)",
				film, after.VMAFLow, th.VMAFLow, before.VMAFLow))
		}
		if before.VMAF-after.VMAF > tol.VMAF {
			problems = append(problems, fmt.Sprintf("%s: VMAF %.1f fell from %.1f", film, after.VMAF, before.VMAF))
		}
		if before.DetailWorst-after.DetailWorst > tol.Detail {
			problems = append(problems, fmt.Sprintf("%s: worst detail %.3f fell from %.3f", film, after.DetailWorst, before.DetailWorst))
		}
		if before.GrainKept-after.GrainKept > tol.Grain {
			problems = append(problems, fmt.Sprintf("%s: grain kept %.0f%% fell from %.0f%%", film, 100*after.GrainKept, 100*before.GrainKept))
		}
		if before.SizePercent > 0 && after.SizePercent > before.SizePercent*(1+tol.SizeGrowth) {
			problems = append(problems, fmt.Sprintf("%s: size %.1f%% of the raw grew from %.1f%%", film, after.SizePercent, before.SizePercent))
		}
	}
	return problems
}

// ResultOf summarises a tuned film from its settings and its quality data:
// the section scores as averages and worsts. SizePercent is left for the
// caller, who knows the files.
func ResultOf(s *Settings, q *Quality) FilmResult {
	r := FilmResult{Class: s.Class, CRF: s.Quality, Options: s.Options,
		Table: s.GrainTable != "", DetailWorst: 1, VMAFLow: 100}
	var vmaf, detail, grain float64
	var nDetail, nGrain int
	for _, sec := range q.Sections {
		if sec.Verdict != "" {
			if r.Verdicts == nil {
				r.Verdicts = map[string]int{}
			}
			r.Verdicts[sec.Verdict]++
		}
		vmaf += sec.VMAF
		r.VMAFLow = min(r.VMAFLow, sec.VMAFMin)
		if sec.HasDetail {
			detail += sec.Detail
			nDetail++
			r.DetailWorst = min(r.DetailWorst, sec.Detail)
		}
		if sec.HasGrain && sec.RawFine > 0 {
			grain += sec.EncodedFine / sec.RawFine
			nGrain++
		}
	}
	if n := len(q.Sections); n > 0 {
		r.VMAF = vmaf / float64(n)
	}
	if nDetail > 0 {
		r.DetailAvg = detail / float64(nDetail)
	}
	if nGrain > 0 {
		r.GrainKept = grain / float64(nGrain)
	}
	for _, reason := range s.Reasons {
		if strings.HasPrefix(reason, "encoder tuning of the CRF") {
			r.Trials = strings.Count(reason, "% smaller than the raw (") // one per trial
		}
	}
	return r
}
