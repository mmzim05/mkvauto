package profile

// Tuning says how the grain table is tuned on spots of the film before
// the encode (MatchGrain; MatchDetail searches the CRF on Spots/2 of the
// busiest places first): each pass trial-encodes Spots short clips,
// measures their grain against the source and corrects the table's
// strength, for Passes passes (fewer when a pass gains under
// tuningPlateau). Tolerance is no longer used: every pass sweeps
// strengths and keeps the best fit.
type Tuning struct {
	Spots     int     `json:"spots,omitempty"`
	Passes    int     `json:"passes,omitempty"`
	Tolerance float64 `json:"tolerance,omitempty"` // 0.1 = 10%
	// Attempts is how many trial encodes the CRF search may spend (the
	// encoder tuning loop, tuneloop.go); Thresholds the quality it aims for.
	Attempts   int        `json:"attempts,omitempty"`
	Thresholds Thresholds `json:"thresholds,omitempty"`
	// MinSaving is how much smaller than its raw the encode should be
	// (0.35 = 35%): the loop raises the CRF until its estimate reaches it
	// or a floor stops it; a film that saves more already keeps its CRF.
	MinSaving float64 `json:"min_saving,omitempty"`
	// CapHours is the longest a film may take to encode (default 6) and
	// TargetHours what it should take at most (default 4): the tuning takes
	// the slowest preset that fits (budget.go).
	CapHours    float64 `json:"cap_hours,omitempty"`
	TargetHours float64 `json:"target_hours,omitempty"`
}

// Tuning defaults, also the Settings dialog's. Measured on Flyboys (46
// spots at every strength, 400 simulated tunings per setting, scored on
// 16 fixed spots spread over the film): the film-wide grain error is 31%
// with 3 spots, 30% with 5, 29.3% with 8 and 28.9% with 12, against 27.6%
// for the best single strength; 8 spots and 3 passes take about 74 s.
// Keeping 75% of the spots between passes is as accurate as keeping 50%
// or 25% and encodes the fewest new clips (tuningKeep).
const (
	DefaultTuningSpots     = 8
	DefaultTuningPasses    = 3
	DefaultTuningTolerance = 0.10
	DefaultTuningAttempts  = 6
	DefaultMinSaving       = 0.35
	tuningKeep             = 0.75 // share of the spots kept between passes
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
	if t.Attempts <= 0 {
		t.Attempts = DefaultTuningAttempts
	}
	if t.MinSaving <= 0 {
		t.MinSaving = DefaultMinSaving
	}
	t.Thresholds = t.Thresholds.WithDefaults()
	return t
}
