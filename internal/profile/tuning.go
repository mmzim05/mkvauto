package profile

// Tuning says how the grain table is tuned on spots of the film before
// the encode (MatchGrain): each pass trial-encodes Spots short clips,
// measures their grain against the source and corrects the table's
// strength, until the mean error is within Tolerance or after Passes.
type Tuning struct {
	Spots     int     `json:"spots,omitempty"`
	Passes    int     `json:"passes,omitempty"`
	Tolerance float64 `json:"tolerance,omitempty"` // 0.1 = 10%
}

// Tuning defaults, also the Settings dialog's.
const (
	DefaultTuningSpots     = 5
	DefaultTuningPasses    = 3
	DefaultTuningTolerance = 0.10
)

// withDefaults fills the unset fields.
func (t Tuning) withDefaults() Tuning {
	if t.Spots <= 0 {
		t.Spots = DefaultTuningSpots
	}
	if t.Passes <= 0 {
		t.Passes = DefaultTuningPasses
	}
	if t.Tolerance <= 0 {
		t.Tolerance = DefaultTuningTolerance
	}
	return t
}
