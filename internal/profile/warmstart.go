package profile

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
)

// The CRF search starts at the CRF the rules choose from the picture size,
// brightness and grain, and then needs several trials to find where the
// floors stop it. Every film the encoder has been tuned on tells where that
// was: how far the final CRF lay from the rules' start. A new film starts at
// its own rules' CRF moved by the mean of that distance over the films most
// like it (nearest by features), and the search needs fewer trials to bracket
// the answer. The prediction is only a start: the floors, the ledger and the
// loop's bounds still decide, and with fewer than warmMin similar films the
// search starts where it always did, and says so.
const (
	warmNeighbours = 3
	warmMin        = 3
	// warmMaxMove bounds how far a prediction may move the start.
	warmMaxMove = 6.0
)

// Features describe a film for finding its like.
type Features struct {
	GrainFine   float64 `json:"grain_fine"`
	GrainCoarse float64 `json:"grain_coarse"`
	Luma        float64 `json:"luma"`
	Dark        float64 `json:"dark"`
	// Height is the picture's height in pixels.
	Height   float64 `json:"height"`
	FPS      float64 `json:"fps"`
	Animated bool    `json:"animated"`
}

// FeaturesOf reads the features of an analysed film.
func FeaturesOf(a *Analysis) Features {
	return Features{GrainFine: a.Grain.Fine, GrainCoarse: a.Grain.Coarse, Luma: a.Luma,
		Dark: a.Dark, Height: float64(a.Height), FPS: a.FPS, Animated: a.Animated}
}

// distance is how unlike two films are: each feature counts in units of how
// much it matters (a film's grain, in units of its range in the films seen,
// a doubling of the height, and animation against live action most).
func (f Features) distance(o Features) float64 {
	square := func(x float64) float64 { return x * x }
	d := square((f.GrainFine-o.GrainFine)/3) + square((f.GrainCoarse-o.GrainCoarse)/4) +
		square((f.Luma-o.Luma)/0.25) + square((f.Dark-o.Dark)/0.5) +
		square(math.Log2(math.Max(f.Height, 1)/math.Max(o.Height, 1))) +
		square((f.FPS-o.FPS)/20)
	if f.Animated != o.Animated {
		d += 9
	}
	return math.Sqrt(d)
}

// Outcome is what a tuning of a film came to, kept for those after it.
type Outcome struct {
	Features Features `json:"features"`
	// BaseCRF is where the rules started the search, CRF where it ended.
	BaseCRF float64 `json:"base_crf"`
	CRF     float64 `json:"crf"`
	Trials  int     `json:"trials,omitempty"`
}

// WarmTable is the outcomes of the films tuned so far (warmstart.json,
// written by `clips tune --update` with the baseline).
type WarmTable struct {
	Version int                `json:"version"`
	Films   map[string]Outcome `json:"films"`
}

// WarmStartFile is where the table lives in the checkout.
const WarmStartFile = "internal/profile/warmstart.json"

//go:embed warmstart.json
var warmData []byte

// WarmTable is the embedded table.
func Warm() (*WarmTable, error) {
	var t WarmTable
	if err := json.Unmarshal(warmData, &t); err != nil {
		return nil, fmt.Errorf("read the warm start table: %w", err)
	}
	return &t, nil
}

// SaveWarmTable writes the table at path.
func SaveWarmTable(path string, films map[string]Outcome) error {
	data, err := json.MarshalIndent(WarmTable{Version: 1, Films: films}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

// WarmStart is a predicted start: how far from the rules' CRF the search
// should begin, and the films it comes from.
type WarmStart struct {
	Move  float64
	Films []string
	// Why says in a line what was done, also when nothing was.
	Why string
}

// Predict says where the search for film f should start relative to the
// rules' CRF base: the distance-weighted mean of the nearest films' moves
// (final CRF minus their own base), with a note when there are too few like
// it. A film's own entry (skip) is left out, for testing a prediction on
// the films it was made from.
func (t *WarmTable) Predict(f Features, skip string) WarmStart {
	type near struct {
		name     string
		distance float64
		move     float64
	}
	var films []near
	for name, o := range t.Films {
		if name == skip || o.Features.Animated != f.Animated {
			continue
		}
		films = append(films, near{name, f.distance(o.Features), o.CRF - o.BaseCRF})
	}
	if len(films) < warmMin {
		return WarmStart{Why: fmt.Sprintf("cold start: %d earlier films of its kind, %d needed to predict the CRF",
			len(films), warmMin)}
	}
	sort.Slice(films, func(i, j int) bool { return films[i].distance < films[j].distance })
	films = films[:min(warmNeighbours, len(films))]
	var move, weights float64
	names := make([]string, len(films))
	for i, n := range films {
		w := 1 / (n.distance + 0.25)
		move += w * n.move
		weights += w
		names[i] = n.name
	}
	move = math.Max(-warmMaxMove, math.Min(warmMaxMove, math.Round(move/weights*2)/2))
	return WarmStart{Move: move, Films: names, Why: fmt.Sprintf(
		"warm start: the %d most similar films (%s) ended %+g CRF from where the rules start",
		len(names), strings.Join(names, ", "), move)}
}

// Prediction is one film's leave-one-out result: the CRF predicted from
// the other films against the one the tuning found.
type Prediction struct {
	Film             string
	Predicted, Final float64
	ColdError        float64 // |rules' CRF - final|
	WarmError        float64 // |predicted - final|
	Warm             bool
}

// LeaveOneOut predicts every film from the others, to see whether the
// warm start gets nearer the final CRF than the rules' start does.
func (t *WarmTable) LeaveOneOut() []Prediction {
	var out []Prediction
	for name, o := range t.Films {
		w := t.Predict(o.Features, name)
		p := Prediction{Film: name, Final: o.CRF, Predicted: o.BaseCRF + w.Move,
			ColdError: math.Abs(o.BaseCRF - o.CRF), Warm: len(w.Films) > 0}
		p.WarmError = math.Abs(p.Predicted - o.CRF)
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Film < out[j].Film })
	return out
}

// warmStart is where the CRF search for an analysed film begins and the
// reason line saying how that was chosen. MKVAUTO_COLD_START=1 keeps the
// rules' CRF, to compare the number of trials.
func warmStart(a *Analysis, base float64) (float64, string) {
	if os.Getenv("MKVAUTO_COLD_START") == "1" {
		return base, "cold start (MKVAUTO_COLD_START)"
	}
	table, err := Warm()
	if err != nil {
		return base, "cold start: " + err.Error()
	}
	w := table.Predict(FeaturesOf(a), "")
	start := math.Min(math.Max(base+w.Move, base-detailMaxDrop), math.Min(base+detailMaxRise, detailCeiling))
	return start, w.Why
}
