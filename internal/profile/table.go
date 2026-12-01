package profile

import (
	"errors"
	"fmt"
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
		return "", errors.New("the grain tables measured no grain")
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
