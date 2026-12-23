package profile

import (
	"math"
	"strings"
	"testing"
)

func TestPlaneFactorGivesThePlaneAllOfTheSourcesGrain(t *testing.T) {
	// HA2's fog sky: the chunk keeps 2% without the table, 77% with it.
	f := planeFactor(0.02, 0.77)
	if got := math.Sqrt(0.02*0.02 + f*f*(0.77*0.77-0.02*0.02)); math.Abs(got-1) > 0.01 {
		t.Fatalf("factor %.3f gives %.3f of the grain, want 1", f, got)
	}
	if f := planeFactor(0.3, 0.3); f != 1 {
		t.Errorf("a plane the table adds nothing to keeps its strength: %v", f)
	}
	if f := planeFactor(0.1, 5.43); f != 0.25 {
		t.Errorf("five times too much is held at x0.25: %v", f)
	}
	if f := planeFactor(1.2, 1.5); f != 0.25 {
		t.Errorf("an encode noisier than the source wants the least grain: %v", f)
	}
}

func TestScalePlanesScalesEachPlaneOnItsOwn(t *testing.T) {
	got := scalePlanes(testTable(100), planeFactors{1.5, 0.5, 1})
	for _, want := range []string{"sY 2 0 150 255 150", "sCb 2 0 25 255 25", "sCr 2 0 50 255 50"} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in\n%s", want, got)
		}
	}
}

func TestTheFilmTableCarriesEachScenesPlaneFactors(t *testing.T) {
	scenes := []PassScene{{ID: 1, Start: 0, End: 10}, {ID: 2, Start: 10, End: 20}}
	grains := map[int]SceneGrain{1: {Table: testTable(100), Scale: 1}, 2: {Table: testTable(100), Scale: 1}}
	film, _, err := filmGrain(scenes, grains, map[int]planeFactors{2: {1.2, 0.5, 2}})
	if err != nil {
		t.Fatal(err)
	}
	if a, err := grainStrengthAt(film, 5); err != nil || a != 100 {
		t.Errorf("scene 1 unchanged: %v %v", a, err)
	}
	if b, err := grainStrengthAt(film, 15); err != nil || b != 120 {
		t.Errorf("scene 2 luma x1.2: %v %v", b, err)
	}
	if !strings.Contains(film, "sCb 2 0 25 255 25") || !strings.Contains(film, "sCr 2 0 100 255 100") {
		t.Errorf("scene 2 chroma x0.5 and x2:\n%s", film)
	}
}
