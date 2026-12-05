package profile

// Tuning says how the grain table is tuned on spots of the film before
// the encode (MatchGrain): each pass trial-encodes Spots short clips,
// measures their grain against the source and corrects the table's
// strength, for Passes passes (fewer when a pass gains under
// tuningPlateau). Tolerance is no longer used: every pass sweeps
// strengths and keeps the best fit.
type Tuning struct {
	Spots     int     `json:"spots,omitempty"`
	Passes    int     `json:"passes,omitempty"`
	Tolerance float64 `json:"tolerance,omitempty"` // 0.1 = 10%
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
	return t
}
