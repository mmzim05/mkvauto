package profile

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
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

// bandFactors is, for each brightness band, the strength at which that
// band has all of its grain back, against best; nil when every band agrees
// with best. A factor stays within x0.5 to x2.
func bandFactors(fits map[float64]grainFit, best float64) []float64 {
	if best <= 0 || len(fits) == 0 {
		return nil
	}
	factors := make([]float64, len(compareBands))
	changed := false
	for band := range compareBands {
		factors[band] = 1
		if s := scaleForAllGrain(fits, band); s > 0 {
			factors[band] = math.Round(min(2, max(0.5, s/best))*100) / 100
		}
		changed = changed || factors[band] != 1
	}
	if !changed {
		return nil
	}
	return factors
}

// scaleForAllGrain is the strength at which a clip (band -1) or one of its
// brightness bands has all of the source's grain back (ratio 1),
// interpolated between the two fits around it, or extrapolated from the
// two nearest when every fit is short or over (at most x2 of the strongest
// tried, at least half the weakest). 0 when fewer than two fits measure it.
func scaleForAllGrain(fits map[float64]grainFit, band int) float64 {
	type point struct{ scale, ratio float64 }
	var pts []point
	for scale, f := range fits {
		d := f.diff
		if band >= 0 {
			if band >= len(d.bands) {
				continue
			}
			d = d.bands[band]
		}
		if d.blocks == 0 || d.source == 0 {
			continue
		}
		pts = append(pts, point{scale, d.ratio()})
	}
	if len(pts) < 2 {
		return 0
	}
	sort.Slice(pts, func(i, j int) bool { return pts[i].scale < pts[j].scale })
	line := func(a, b point) float64 {
		if b.ratio == a.ratio {
			return b.scale
		}
		return a.scale + (1-a.ratio)*(b.scale-a.scale)/(b.ratio-a.ratio)
	}
	for i := 1; i < len(pts); i++ {
		if (pts[i-1].ratio-1)*(pts[i].ratio-1) <= 0 {
			return line(pts[i-1], pts[i])
		}
	}
	lo, hi := pts[0].scale/2, 2*pts[len(pts)-1].scale
	if pts[len(pts)-1].ratio < 1 {
		return min(hi, max(lo, line(pts[len(pts)-2], pts[len(pts)-1])))
	}
	return min(hi, max(lo, line(pts[0], pts[1])))
}

// bandsOff is how far a fit's brightness bands are from all of their grain,
// weighted like the loss (bandWeights).
func bandsOff(d grainDiff) float64 {
	sum := 0.0
	for i, b := range d.bands {
		if b.blocks > 0 && b.source > 0 && i < len(bandWeights) {
			sum += bandWeights[i] * math.Abs(b.ratio()-1)
		}
	}
	return sum
}

// hoursMinutes writes d as "2 h 05 min".
func hoursMinutes(d time.Duration) string {
	minutes := int(d.Round(time.Minute) / time.Minute)
	return fmt.Sprintf("%d h %02d min", minutes/60, minutes%60)
}
