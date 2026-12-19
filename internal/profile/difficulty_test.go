package profile

import (
	"math"
	"testing"
)

func curve(complexities ...float64) []candidate {
	out := make([]candidate, len(complexities))
	for i, c := range complexities {
		out[i] = candidate{At: 100 * float64(i+1), Complexity: c}
	}
	return out
}

func TestClipsSpanTheDifficultyAndTheirWeightsAddUp(t *testing.T) {
	var c []float64
	for i := 1; i <= 24; i++ {
		c = append(c, float64(i))
	}
	spots := chooseByDifficulty(curve(c...), 2600, 4)
	if len(spots) != 4 {
		t.Fatalf("got %d clips, want 4: %+v", len(spots), spots)
	}
	kinds := map[string]int{}
	var total float64
	for _, s := range spots {
		kinds[s.Kind]++
		total += s.Weight
	}
	if kinds[difficultyHard] != 2 || kinds[difficultyTypical] != 1 || kinds[difficultyEasy] != 1 {
		t.Errorf("kinds %v, want 2 hard, 1 typical, 1 easy", kinds)
	}
	if math.Abs(total-1) > 1e-9 {
		t.Errorf("weights add to %v, want 1", total)
	}
	for i := 1; i < len(spots); i++ {
		if spots[i].At < spots[i-1].At {
			t.Errorf("not in film order: %+v", spots)
		}
	}
}

func TestHardClipsAreTheHardestPlacesAndEasyOnesTheEasiest(t *testing.T) {
	c := curve(1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12)
	spots := chooseByDifficulty(c, 1300, 3)
	for _, s := range spots {
		complexity := s.At / 100
		switch s.Kind {
		case difficultyHard:
			if complexity < 9 {
				t.Errorf("hard clip at complexity %v", complexity)
			}
		case difficultyEasy:
			if complexity > 4 {
				t.Errorf("easy clip at complexity %v", complexity)
			}
		}
	}
}

func TestPlacesWithNoComplexityAreIgnoredAndTinyFilmsStillGetClips(t *testing.T) {
	if got := chooseByDifficulty(curve(0, 0), 300, 4); got != nil {
		t.Errorf("blank frames gave clips: %+v", got)
	}
	got := chooseByDifficulty(curve(5, 0, 9), 400, 4)
	if len(got) == 0 {
		t.Fatal("no clips from two usable places")
	}
	var total float64
	for _, s := range got {
		total += s.Weight
	}
	if math.Abs(total-1) > 1e-9 {
		t.Errorf("weights add to %v", total)
	}
}

func TestClipsAreKeptApart(t *testing.T) {
	// Eight places all within a twentieth of the film of one another can
	// give only one clip per gap.
	var c []candidate
	for i := 0; i < 8; i++ {
		c = append(c, candidate{At: 1000 + float64(i), Complexity: float64(i + 1)})
	}
	spots := chooseByDifficulty(c, 2000, 4)
	for i := range spots {
		for j := i + 1; j < len(spots); j++ {
			if math.Abs(spots[i].At-spots[j].At) < 2000.0/20 {
				t.Errorf("clips %v and %v closer than a twentieth", spots[i].At, spots[j].At)
			}
		}
	}
}

// A film that is mostly easy with a few hard scenes: the unweighted mean of
// the clips overstates its size, the weighted one does not.
func TestTheSizeIsPredictedFromTheWeightedClips(t *testing.T) {
	// 10 s clips; hard 4 MB, typical 2 MB, easy 1 MB; the film is 1/6 hard,
	// 1/3 typical, 1/2 easy and lasts 6000 s.
	sizes := []int64{4e6, 2e6, 1e6}
	weights := []float64{1.0 / 6, 1.0 / 3, 1.0 / 2}
	got := weightedSize(sizes, weights, 10, 6000)
	want := int64((4e6/6 + 2e6/3 + 1e6/2) / 10 * 6000)
	if math.Abs(float64(got-want)) > 1 {
		t.Errorf("weighted size %d, want %d", got, want)
	}
	plain := weightedSize(sizes, []float64{1, 1, 1}, 10, 6000)
	if plain <= got {
		t.Errorf("unweighted %d should exceed weighted %d for a mostly easy film", plain, got)
	}
	if weightedSize(nil, nil, 10, 6000) != 0 || weightedSize(sizes, weights, 0, 6000) != 0 {
		t.Error("no clips or no length must give no estimate")
	}
}

func TestOnlyHardClipsAreJudgedOnTheFloors(t *testing.T) {
	trial := &detailTrial{clips: []string{"a", "b", "c"}, spots: []weightedSpot{
		{Kind: difficultyEasy, Weight: .5}, {Kind: difficultyTypical, Weight: .3}, {Kind: difficultyHard, Weight: .2}}}
	if trial.isHard(0) || trial.isHard(1) || !trial.isHard(2) {
		t.Error("only the hard clip is judged on the floors")
	}
	if trial.weight(2) != .2 {
		t.Errorf("weight %v", trial.weight(2))
	}
	bare := &detailTrial{clips: []string{"a", "b"}}
	if !bare.isHard(0) || bare.weight(1) != .5 {
		t.Error("a trial with no difficulties judges every clip, equally")
	}
}
