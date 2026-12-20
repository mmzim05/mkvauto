package profile

import (
	"math"
	"strings"
	"testing"
)

func film(grain, luma float64, animated bool, base, final float64) Outcome {
	return Outcome{Features: Features{GrainFine: grain, GrainCoarse: grain * 1.2, Luma: luma, Dark: 0.2,
		Height: 1080, FPS: 23.976, Animated: animated}, BaseCRF: base, CRF: final}
}

func TestTheStartMovesByWhatTheMostSimilarFilmsMoved(t *testing.T) {
	table := &WarmTable{Films: map[string]Outcome{
		"Grainy A":   film(5.5, 0.3, false, 23, 21),
		"Grainy B":   film(5.0, 0.35, false, 23, 21),
		"Grainy C":   film(5.8, 0.3, false, 23, 22),
		"Clean live": film(0.8, 0.4, false, 27, 33),
		"Cartoon":    film(0.2, 0.5, true, 27, 35),
	}}
	got := table.Predict(film(5.3, 0.3, false, 0, 0).Features, "")
	if len(got.Films) != 3 || got.Move > -0.5 || got.Move < -2 {
		t.Fatalf("grainy film: %+v; want the three grainy films and a move of about -1.5", got)
	}
	for _, name := range got.Films {
		if !strings.HasPrefix(name, "Grainy") {
			t.Errorf("neighbour %s is not like a grainy film", name)
		}
	}
	if !strings.Contains(got.Why, "warm start") {
		t.Errorf("why: %s", got.Why)
	}
}

func TestAnimationIsNeverPredictedFromLiveActionAndTheOtherWayAround(t *testing.T) {
	table := &WarmTable{Films: map[string]Outcome{
		"a": film(1, .4, false, 25, 31), "b": film(1.2, .4, false, 25, 31), "c": film(1.1, .4, false, 25, 31),
		"toon": film(1, .4, true, 25, 40)}}
	cartoon := table.Predict(Features{GrainFine: 1, Luma: .4, Height: 1080, FPS: 24, Animated: true}, "")
	if len(cartoon.Films) != 0 || cartoon.Move != 0 || !strings.Contains(cartoon.Why, "cold start: 1 earlier films") {
		t.Errorf("one cartoon cannot predict a cartoon: %+v", cartoon)
	}
}

func TestWithTooFewFilmsTheSearchStartsWhereItAlwaysDidAndSaysSo(t *testing.T) {
	table := &WarmTable{Films: map[string]Outcome{"a": film(1, .4, false, 25, 31), "b": film(1, .4, false, 25, 31)}}
	got := table.Predict(film(1, .4, false, 0, 0).Features, "")
	if got.Move != 0 || len(got.Films) != 0 || !strings.Contains(got.Why, "cold start") {
		t.Errorf("%+v", got)
	}
	if _, err := Warm(); err != nil {
		t.Fatalf("the embedded table does not parse: %v", err)
	}
	if w := (&WarmTable{}).Predict(Features{}, ""); w.Move != 0 {
		t.Errorf("an empty table moved the start: %+v", w)
	}
}

func TestAPredictionNeverMovesTheStartFarther(t *testing.T) {
	table := &WarmTable{Films: map[string]Outcome{
		"a": film(1, .4, false, 25, 45), "b": film(1, .4, false, 25, 45), "c": film(1, .4, false, 25, 45)}}
	if got := table.Predict(film(1, .4, false, 0, 0).Features, ""); got.Move != warmMaxMove {
		t.Errorf("move %v, want the cap %v", got.Move, warmMaxMove)
	}
}

func TestLeaveOneOutShowsTheWarmStartNearerTheFinalCRFThanTheRules(t *testing.T) {
	table := &WarmTable{Films: map[string]Outcome{
		"g1": film(5.5, .3, false, 23, 21), "g2": film(5.2, .3, false, 23, 21), "g3": film(5.8, .3, false, 23, 21),
		"c1": film(.8, .4, false, 27, 33), "c2": film(.9, .4, false, 27, 33), "c3": film(.7, .4, false, 27, 34)}}
	var warm, cold float64
	for _, p := range table.LeaveOneOut() {
		if !p.Warm {
			t.Errorf("%s was not predicted", p.Film)
		}
		warm += p.WarmError
		cold += p.ColdError
	}
	if warm >= cold || math.Abs(cold-25) > 1e-9 {
		t.Errorf("warm error %v, cold error %v; want warm well below 25", warm, cold)
	}
}
