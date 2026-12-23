package profile

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// Film grain tables are the text format aomenc and grav1synth use:
//
//	filmgrn1
//	E <start> <end> <apply> <random seed> <update>
//		p ... (grain model)
//		sY <n> <x y>... (luma strength by brightness)
//		...
//
// Times are in 1/10,000,000 s. grav1synth diff writes one entry per stretch
// of frames; mkvauto keeps one representative entry for the whole film.
const (
	grainTableHeader = "filmgrn1"
	// grainTableEnd is the largest end time: the entry covers the film.
	grainTableEnd = "9223372036854775807"
)

// grainEntry is one entry of a grain table: its "E" line fields and the
// parameter lines under it.
type grainEntry struct {
	seed     string
	params   []string
	strength float64 // mean of the luma scaling values
}

// parseGrainTable reads the entries of a grain table.
func parseGrainTable(text string) ([]grainEntry, error) {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != grainTableHeader {
		return nil, errors.New("not a film grain table")
	}
	var entries []grainEntry
	for _, line := range lines[1:] {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if fields[0] == "E" {
			if len(fields) != 6 {
				return nil, fmt.Errorf("bad grain table entry %q", line)
			}
			entries = append(entries, grainEntry{seed: fields[4]})
			continue
		}
		if len(entries) == 0 {
			return nil, fmt.Errorf("grain table line %q before any entry", line)
		}
		entry := &entries[len(entries)-1]
		entry.params = append(entry.params, strings.TrimSpace(line))
		if fields[0] == "sY" {
			strength, err := scalingMean(fields[1:])
			if err != nil {
				return nil, err
			}
			entry.strength = strength
		}
	}
	if len(entries) == 0 {
		return nil, errors.New("grain table has no entries")
	}
	return entries, nil
}

// scalingMean is the mean strength of a scaling line: a point count, then
// that many brightness/strength pairs.
func scalingMean(fields []string) (float64, error) {
	if len(fields) == 0 {
		return 0, errors.New("empty grain scaling line")
	}
	count, err := strconv.Atoi(fields[0])
	if err != nil || len(fields) != 1+2*count {
		return 0, fmt.Errorf("bad grain scaling line %q", strings.Join(fields, " "))
	}
	if count == 0 {
		return 0, nil
	}
	sum := 0.0
	for point := 0; point < count; point++ {
		value, err := strconv.ParseFloat(fields[2+2*point], 64)
		if err != nil {
			return 0, fmt.Errorf("bad grain scaling value: %w", err)
		}
		sum += value
	}
	return sum / float64(count), nil
}

// errNoGrain: the clip has no grain to describe (credits, flat animation, a
// clean digital source). Not a failure: the scene gets no grain.
var errNoGrain = errors.New("the grain tables measured no grain")

// filmGrainTable makes one table for a whole film from the entries measured
// on its sample clips: the entry of median luma strength, covering every
// frame. Scenes differ less than the entries of a short clip suggest, and
// one entry keeps the table small enough to travel with the queue item.
func filmGrainTable(entries []grainEntry) (string, error) {
	var withGrain []grainEntry
	for _, entry := range entries {
		if entry.strength > 0 {
			withGrain = append(withGrain, entry)
		}
	}
	if len(withGrain) == 0 {
		return "", errNoGrain
	}
	sort.SliceStable(withGrain, func(i, j int) bool {
		return withGrain[i].strength < withGrain[j].strength
	})
	chosen := withGrain[len(withGrain)/2]
	var table strings.Builder
	table.WriteString(grainTableHeader + "\n")
	fmt.Fprintf(&table, "E 0 %s 1 %s 1\n", grainTableEnd, chosen.seed)
	for _, param := range chosen.params {
		table.WriteString("\t" + param + "\n")
	}
	return table.String(), nil
}

// scaleGrainTable multiplies the grain strength of every entry (the
// strength values of the sY, sCb and sCr scaling lines) by scale, within
// the format's 0 to 255.
func scaleGrainTable(table string, scale float64) string {
	if scale == 1 {
		return table
	}
	lines := strings.Split(table, "\n")
	for index, line := range lines {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "sY" && fields[0] != "sCb" &&
			fields[0] != "sCr" {
			continue
		}
		// name, point count, then brightness/strength pairs.
		for at := 3; at < len(fields); at += 2 {
			value, err := strconv.ParseFloat(fields[at], 64)
			if err != nil {
				continue
			}
			fields[at] = strconv.Itoa(int(min(255, max(0, math.Round(value*scale)))))
		}
		lines[index] = "\t" + strings.Join(fields, " ")
	}
	return strings.Join(lines, "\n")
}

// shapeGrainTable multiplies the luma strength (sY) of a table by
// brightness: factors holds one factor per compareBands band, applied at
// the band's middle and blended linearly between them. The table's
// brightness is 8-bit, the bands' full-range 10-bit.
func shapeGrainTable(table string, factors []float64) string {
	centers := make([]float64, len(compareBands))
	for index, band := range compareBands {
		centers[index] = (band[0] + band[1]) / 8 // middle, in 8 bits
	}
	factorAt := func(luma float64) float64 {
		if luma <= centers[0] {
			return factors[0]
		}
		for index := 1; index < len(centers); index++ {
			if luma <= centers[index] {
				share := (luma - centers[index-1]) / (centers[index] - centers[index-1])
				return factors[index-1] + share*(factors[index]-factors[index-1])
			}
		}
		return factors[len(factors)-1]
	}
	lines := strings.Split(table, "\n")
	for index, line := range lines {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "sY" {
			continue
		}
		// name, point count, then brightness/strength pairs.
		for at := 3; at < len(fields); at += 2 {
			luma, errLuma := strconv.ParseFloat(fields[at-1], 64)
			value, err := strconv.ParseFloat(fields[at], 64)
			if errLuma != nil || err != nil {
				continue
			}
			fields[at] = strconv.Itoa(int(min(255, max(0,
				math.Round(value*factorAt(luma))))))
		}
		lines[index] = "\t" + strings.Join(fields, " ")
	}
	return strings.Join(lines, "\n")
}

// grainStrengthAt is the mean luma strength (sY) a film table gives the
// frame at seconds: 0 where its entry does not apply or no entry covers it.
// Entry times are in units of 100 ns.
func grainStrengthAt(table string, seconds float64) (float64, error) {
	at := int64(math.Round(seconds * 1e7))
	in := false
	for _, line := range strings.Split(table, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch {
		case fields[0] == "E":
			if len(fields) != 6 {
				return 0, fmt.Errorf("bad grain table entry %q", line)
			}
			start, err1 := strconv.ParseInt(fields[1], 10, 64)
			end, err2 := strconv.ParseInt(fields[2], 10, 64)
			if err1 != nil || err2 != nil {
				return 0, fmt.Errorf("bad grain table entry %q", line)
			}
			in = start <= at && at < end && fields[3] == "1"
		case in && fields[0] == "sY":
			return scalingMean(fields[1:])
		}
	}
	return 0, nil
}
