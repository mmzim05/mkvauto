package profile

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func good() FilmResult {
	return FilmResult{Class: "HD, animation", CRF: 27, SizePercent: 40, VMAF: 96.5, VMAFLow: 93,
		DetailAvg: 0.95, DetailWorst: 0.90, GrainKept: 1.0, Trials: 4}
}

func TestTheBaselineSurvivesASaveAndALoadWithItsReason(t *testing.T) {
	path := filepath.Join(t.TempDir(), "testdata", "baseline.json")
	if err := SaveBaseline(path, map[string]FilmResult{"Heat": good()}, "first baseline"); err != nil {
		t.Fatal(err)
	}
	b, err := LoadBaseline(path)
	if err != nil || b == nil || b.Reason != "first baseline" || !reflect.DeepEqual(b.Films["Heat"], good()) {
		t.Fatalf("baseline = %+v, %v", b, err)
	}
	if none, err := LoadBaseline(filepath.Join(t.TempDir(), "none.json")); none != nil || err != nil {
		t.Fatalf("a missing baseline gave %v, %v", none, err)
	}
}

func TestTheCheckPassesAnEqualOrBetterResult(t *testing.T) {
	old := &Baseline{Films: map[string]FilmResult{"Heat": good()}}
	better := good()
	better.SizePercent, better.VMAF = 35, 97
	if got := CheckBaseline(old, map[string]FilmResult{"Heat": better}, DefaultTolerances, Thresholds{}); len(got) != 0 {
		t.Fatalf("problems for a better result: %v", got)
	}
}

func TestTheCheckFailsARegressionInEachMeasureAndAMissingFilm(t *testing.T) {
	old := &Baseline{Films: map[string]FilmResult{"Heat": good(), "Alien": good()}}
	worse := func(change func(*FilmResult)) map[string]FilmResult {
		r := good()
		change(&r)
		return map[string]FilmResult{"Heat": r, "Alien": good()}
	}
	cases := map[string]struct {
		now  map[string]FilmResult
		want string
	}{
		"vmaf":   {worse(func(r *FilmResult) { r.VMAF = 94 }), "VMAF 94.0 fell"},
		"floor":  {worse(func(r *FilmResult) { r.VMAFLow = 90 }), "broke the floor"},
		"detail": {worse(func(r *FilmResult) { r.DetailWorst = 0.82 }), "worst detail"},
		"grain":  {worse(func(r *FilmResult) { r.GrainKept = 0.75 }), "grain kept 75%"},
		"size":   {worse(func(r *FilmResult) { r.SizePercent = 45 }), "grew from 40.0%"},
		"gone":   {map[string]FilmResult{"Heat": good()}, "Alien: not measured"},
	}
	for name, c := range cases {
		got := strings.Join(CheckBaseline(old, c.now, DefaultTolerances, Thresholds{}), "; ")
		if !strings.Contains(got, c.want) {
			t.Errorf("%s: %q lacks %q", name, got, c.want)
		}
	}
}
