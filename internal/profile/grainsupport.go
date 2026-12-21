package profile

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"time"
)

const (
	// grainMatchTimeout bounds one grav1synth or trial encode run.
	grainMatchTimeout = 40 * time.Minute
	// grainTableFile is the pattern of the table file applyGrainTable hands
	// grav1synth.
	grainTableFile = ".grain-*.tbl"
)

// tableScales are the strengths the grain tuning's rough pass tries: writing
// a table into an encode needs no new encode, so a whole range costs little.
// The fine pass tries steps around the best (tableSteps).
var (
	tableScales = []float64{0.3, 0.45, 0.6, 0.75, 0.9, 1.05, 1.2, 1.4}
	tableSteps  = []float64{0.8, 0.9, 1, 1.1, 1.25}
)

// applyGrainTable writes table into the AV1 file in as out.
func applyGrainTable(ctx context.Context, grav1synth, in, out,
	table string) (err error) {
	tableFile, err := os.CreateTemp(filepath.Dir(out), grainTableFile)
	if err != nil {
		return fmt.Errorf("grain table: %w", err)
	}
	defer func() { err = errors.Join(err, removeIfExists(tableFile.Name())) }()
	if _, err := tableFile.WriteString(table); err != nil {
		return errors.Join(fmt.Errorf("grain table: %w", err), tableFile.Close())
	}
	if err := tableFile.Close(); err != nil {
		return fmt.Errorf("grain table: %w", err)
	}
	// Generous: grav1synth rewrites the whole file, which is big.
	if _, err := run(ctx, 2*time.Hour, grav1synth, "apply", in, "-o", out,
		"-g", tableFile.Name(), "--replace", "-y"); err != nil {
		return fmt.Errorf("grav1synth apply: %w", err)
	}
	return nil
}

func removeIfExists(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// bandFactors is, for each brightness band, the strength that fits that
// band best among fits, against best: how much stronger or weaker the
// table's grain should be there. nil when every band fits best at best.
func bandFactors(fits map[float64]grainFit, best float64) []float64 {
	if best <= 0 || len(fits) == 0 {
		return nil
	}
	factors := make([]float64, len(compareBands))
	changed := false
	for band := range compareBands {
		bandBest, bandScore := best, math.Inf(1)
		for scale, fit := range fits {
			if band >= len(fit.diff.bands) || fit.diff.bands[band].blocks == 0 {
				continue
			}
			if score := fit.diff.bands[band].loss(); score < bandScore {
				bandBest, bandScore = scale, score
			}
		}
		factors[band] = bandBest / best
		changed = changed || factors[band] != 1
	}
	if !changed {
		return nil
	}
	return factors
}

// hoursMinutes writes d as "2 h 05 min".
func hoursMinutes(d time.Duration) string {
	minutes := int(d.Round(time.Minute) / time.Minute)
	return fmt.Sprintf("%d h %02d min", minutes/60, minutes%60)
}
