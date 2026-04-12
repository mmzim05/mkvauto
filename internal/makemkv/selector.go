package makemkv

import (
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// strings is used by sourceFileNumber via strings.TrimSuffix
var _ = strings.TrimSuffix

// SelectTitles implements the intelligent title selection logic:
// - If ANY title >= 60 minutes: Rip ONLY the main feature title (movie mode)
// - If ALL titles < 60 minutes: Rip ALL titles >= 18 minutes (TV episode mode)
//
// sizeToleranceGB: titles within this many GB of the largest are considered
// equally likely main-feature candidates; the one with the lowest source
// playlist number is then preferred (lower numbers = primary/English region
// on Blu-ray discs).
func SelectTitles(titles []Title, movieThreshold, episodeThreshold time.Duration, sizeToleranceGB float64) []Title {
	if len(titles) == 0 {
		return nil
	}

	// Find the maximum duration
	maxDuration := time.Duration(0)
	for _, title := range titles {
		if title.Duration > maxDuration {
			maxDuration = title.Duration
		}
	}

	// Movie mode: at least one title >= movie threshold (default 60 min)
	if maxDuration >= movieThreshold {
		return []Title{findLongestTitle(titles, sizeToleranceGB)}
	}

	// TV mode: all titles < movie threshold
	// Return all titles >= episode threshold (default 18 min)
	var selected []Title
	for _, title := range titles {
		if title.Duration >= episodeThreshold {
			selected = append(selected, title)
		}
	}

	return selected
}

// findLongestTitle returns the main feature title.
// Strategy:
//  1. Find the largest file size among all titles.
//  2. Collect all titles whose size is within sizeToleranceGB of that maximum —
//     these are all plausible "main feature" candidates.
//  3. Pick the candidate with the lowest source playlist number
//     (e.g. "00800.mpls" beats "00801.mpls"). On Blu-ray discs, lower
//     playlist numbers correspond to the primary/English-region version;
//     higher-numbered playlists are regional variants with localised
//     video segments (e.g. Spanish-market opening credits).
func findLongestTitle(titles []Title, sizeToleranceGB float64) Title {
	if len(titles) == 0 {
		return Title{}
	}

	toleranceBytes := int64(sizeToleranceGB * 1024 * 1024 * 1024)

	// 1. Find the maximum size.
	var maxSize int64
	for _, t := range titles {
		if t.Size > maxSize {
			maxSize = t.Size
		}
	}

	// 2. Collect candidates within tolerance of the largest.
	var candidates []Title
	for _, t := range titles {
		if maxSize-t.Size <= toleranceBytes {
			candidates = append(candidates, t)
		}
	}

	// 3. Pick the candidate with the lowest source playlist number.
	best := candidates[0]
	for _, t := range candidates[1:] {
		if sourceFileNumber(t.SourceFileName) < sourceFileNumber(best.SourceFileName) {
			best = t
		}
	}

	return best
}

// sourceFileNumber extracts the numeric portion from a source file name
// like "00800.mpls" → 800. Returns math.MaxInt on parse failure so that
// files without a numeric name sort last.
func sourceFileNumber(name string) int {
	base := strings.TrimSuffix(filepath.Base(name), filepath.Ext(name))
	n, err := strconv.Atoi(base)
	if err != nil {
		return int(^uint(0) >> 1) // MaxInt
	}
	return n
}
