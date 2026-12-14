// Package rescue recovers a disc that does not read cleanly: it images the
// disc with ddrescue, finds the damaged stretches of the film stream, rips
// the clean segments with MakeMKV and joins them, and reports what is lost.
package rescue

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Range is a stretch of bytes, Start included and End not.
type Range struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
}

// Size is the number of bytes in the range.
func (r Range) Size() int64 { return r.End - r.Start }

// MapStats is what a ddrescue map file says about an image.
type MapStats struct {
	// Total is the size of the image so far known to the map.
	Total int64 `json:"total"`
	// Finished is what was read; Bad is what failed after retries;
	// Pending is what is still to be tried or retried.
	Finished int64 `json:"finished"`
	Bad      int64 `json:"bad"`
	Pending  int64 `json:"pending"`
	// Unread lists the stretches not read, neighbours joined.
	Unread []Range `json:"unread"`
}

// Rescued is the share of the image that was read, in percent.
func (s MapStats) Rescued() float64 {
	if s.Total == 0 {
		return 0
	}
	return 100 * float64(s.Finished) / float64(s.Total)
}

// ParseMap reads a ddrescue map file. The first line that is not a comment
// is the current position, not a block.
func ParseMap(reader io.Reader) (MapStats, error) {
	var stats MapStats
	scanner := bufio.NewScanner(reader)
	sawCurrent := false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !sawCurrent {
			sawCurrent = true
			continue
		}
		if err := stats.add(line); err != nil {
			return MapStats{}, err
		}
	}
	if err := scanner.Err(); err != nil {
		return MapStats{}, fmt.Errorf("read map: %w", err)
	}
	return stats, nil
}

// add counts one "pos size status" line.
func (s *MapStats) add(line string) error {
	fields := strings.Fields(line)
	if len(fields) != 3 {
		return fmt.Errorf("map line %q: want position, size and status", line)
	}
	start, err := strconv.ParseInt(fields[0], 0, 64)
	if err != nil {
		return fmt.Errorf("map line %q: %w", line, err)
	}
	size, err := strconv.ParseInt(fields[1], 0, 64)
	if err != nil {
		return fmt.Errorf("map line %q: %w", line, err)
	}
	s.Total += size
	switch fields[2] {
	case "+":
		s.Finished += size
		return nil
	case "-":
		s.Bad += size
	default:
		s.Pending += size
	}
	s.Unread = joinRange(s.Unread, Range{Start: start, End: start + size})
	return nil
}
