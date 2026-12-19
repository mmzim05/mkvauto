package profile

import (
	"fmt"
	"sort"
)

// The encoder tuning samples the film across its difficulty, not only its
// busiest places: a frame at each of detailCandidates places is scored by
// the source's own detail energy, the places are split into thirds (easy,
// typical, hard), and trial clips are cut in each third. A clip stands for
// its third's share of the film (its Weight), so the size of the whole
// encode and the VMAF mean are read from the weighted whole, while the
// floors against blur (1% low, detail lost, softness) are judged only on
// the hard clips, where an encoder gives way first.
const (
	difficultyEasy    = "easy"
	difficultyTypical = "typical"
	difficultyHard    = "hard"
)

// candidate is one place of the film and how complex it is.
type candidate struct {
	At         float64
	Complexity float64
}

// weightedSpot is a clip to cut: where, how hard its third is and the share
// of the film (0 to 1, all clips adding to 1) it stands for.
type weightedSpot struct {
	At     float64
	Kind   string
	Weight float64
}

// chooseByDifficulty picks count clips (at least 3 when the film has that
// many usable places): about half in the hard third, the rest typical, then
// easy. Inside a third the clips sit at its evenly spaced quantiles (hard
// ones at its top), at least duration/20 apart. A third's clips share its
// weight, which is the third's share of the samples. The result is in film
// order.
func chooseByDifficulty(samples []candidate, duration float64, count int) []weightedSpot {
	var usable []candidate
	for _, s := range samples {
		if s.Complexity > 0 {
			usable = append(usable, s)
		}
	}
	if len(usable) == 0 || count <= 0 {
		return nil
	}
	sort.SliceStable(usable, func(i, j int) bool { return usable[i].Complexity < usable[j].Complexity })
	n := len(usable)
	thirds := [3][]candidate{usable[:n/3], usable[n/3 : n-n/3], usable[n-n/3:]}
	names := [3]string{difficultyEasy, difficultyTypical, difficultyHard}
	if n < 3 { // too few places for thirds: all hard, equal weight
		thirds = [3][]candidate{nil, nil, usable}
	}
	counts := splitCount(count, [3]int{len(thirds[0]), len(thirds[1]), len(thirds[2])})
	var kept []weightedSpot
	for third := range thirds {
		var chosen []weightedSpot
		pool := thirds[third]
		for k := 0; k < counts[third]; k++ {
			// The k-th of counts quantiles, hard ones counted from the top.
			position := (float64(k) + 0.5) / float64(counts[third])
			if third == 2 {
				position = 1 - position
			}
			if places := apartFirst(pool, position,
				append(spotsAt(kept), spotsAt(chosen)...), duration/20); len(places) > 0 {
				chosen = append(chosen, weightedSpot{At: places[0].At, Kind: names[third]})
			}
		}
		for i := range chosen {
			chosen[i].Weight = float64(len(pool)) / float64(n) / float64(len(chosen))
		}
		kept = append(kept, chosen...)
	}
	// A third that found no place gives its weight to the others.
	var total float64
	for _, s := range kept {
		total += s.Weight
	}
	for i := range kept {
		kept[i].Weight /= total
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i].At < kept[j].At })
	return kept
}

// splitCount shares count clips among the thirds by the plan hard half,
// typical next, easy last, never more than a third has places.
func splitCount(count int, places [3]int) [3]int {
	var out [3]int
	order := [3]int{2, 1, 0}
	want := [3]int{2: max(count/2, 1), 1: 0, 0: 0}
	rest := count - want[2]
	want[1] = (rest + 1) / 2
	want[0] = rest - want[1]
	left := count
	for _, third := range order {
		out[third] = min(want[third], places[third], left)
		left -= out[third]
	}
	// What a short third could not take goes to the others in order.
	for _, third := range order {
		for left > 0 && out[third] < places[third] {
			out[third]++
			left--
		}
	}
	return out
}

func spotsAt(spots []weightedSpot) []float64 {
	at := make([]float64, len(spots))
	for i, s := range spots {
		at[i] = s.At
	}
	return at
}

// apartFirst lists the pool's places by closeness of their rank to
// position (0 to 1) and drops those within gap seconds of a taken one.
func apartFirst(pool []candidate, position float64, taken []float64, gap float64) []candidate {
	if len(pool) == 0 {
		return nil
	}
	ideal := position * float64(len(pool)-1)
	order := make([]int, len(pool))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		return abs(float64(order[a])-ideal) < abs(float64(order[b])-ideal)
	})
	var out []candidate
	for _, index := range order {
		s := pool[index]
		apart := true
		for _, t := range taken {
			if abs(s.At-t) < gap {
				apart = false
			}
		}
		if apart {
			out = append(out, s)
		}
	}
	return out
}

// weightedSize is the bytes of the whole encode's video from the clips'
// sizes (each clip seconds long): the clips' bytes a second, weighted by
// the share of the film each stands for, times the film's length.
func weightedSize(sizes []int64, weights []float64, seconds, duration float64) int64 {
	if seconds <= 0 || duration <= 0 || len(sizes) != len(weights) {
		return 0
	}
	var rate, total float64
	for i, size := range sizes {
		rate += weights[i] * float64(size) / seconds
		total += weights[i]
	}
	if total <= 0 {
		return 0
	}
	return int64(rate / total * duration)
}

// difficultySummary says in a few words how the clips cover the film.
func difficultySummary(spots []Spot) string {
	var easy, typical, hard int
	for _, s := range spots {
		switch s.Kind {
		case difficultyEasy:
			easy++
		case difficultyTypical:
			typical++
		case difficultyHard:
			hard++
		}
	}
	return fmt.Sprintf("%d hard, %d typical and %d easy places", hard, typical, easy)
}
