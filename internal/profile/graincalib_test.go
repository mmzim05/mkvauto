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
	if f := planeFactor(0.1, 15); f != 0.1 {
		t.Errorf("fifteen times too much is held at x0.1: %v", f)
	}
	if f := planeFactor(1.2, 1.5); f != 0.1 {
		t.Errorf("an encode noisier than the source wants the least grain: %v", f)
	}
}

func TestScalePlanesScalesEachPlaneOnItsOwn(t *testing.T) {
	got := scalePlanes(testTable(100), 1.5, 0.5, 1)
	for _, want := range []string{"sY 2 0 150 255 150", "sCb 2 0 25 255 25", "sCr 2 0 50 255 50"} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in\n%s", want, got)
		}
	}
}

func TestTheFilmTableCarriesEachScenesPlaneFactors(t *testing.T) {
	scenes := []PassScene{{ID: 1, Start: 0, End: 10}, {ID: 2, Start: 10, End: 20}}
	grains := map[int]SceneGrain{1: {Table: testTable(100), Scale: 1}, 2: {Table: testTable(100), Scale: 1}}
	film, _, err := filmGrain(scenes, grains, map[int]planeFactors{2: {Luma: [3]float64{1.2, 1.2, 1.2}, Cb: 0.5, Cr: 2}})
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

func TestCalibrationWindowsSpreadOverTheScene(t *testing.T) {
	got, seconds := calibrationAt(PassScene{Start: 100, End: 140})
	want := []float64{102, 107, 112, 117, 122, 127, 132, 137}
	if len(got) != len(want) || seconds != 1 {
		t.Fatalf("%v %v", got, seconds)
	}
	for i := range want {
		if math.Abs(got[i]-want[i]) > 1e-9 {
			t.Fatalf("%v, want %v", got, want)
		}
	}
	if got, seconds := calibrationAt(PassScene{Start: 0, End: 2.5}); len(got) != 2 || got[0] < 0 || got[1]+seconds > 2.5 {
		t.Errorf("a 2.5 s scene: %v %v", got, seconds)
	}
	if got, seconds := calibrationAt(PassScene{Start: 7, End: 7.5}); len(got) != 1 || got[0] != 7 || seconds != 0.5 {
		t.Errorf("a short scene is measured whole: %v %v", got, seconds)
	}
}

func TestFlatBlocksAreOnlyThePlainOnesWithTheirBand(t *testing.T) {
	const w, h = 67, 35
	src, enc := make([]uint16, w*h), make([]uint16, w*h)
	for y := range h {
		for x := range w {
			n := uint16((x*7 + y*13) % 5) // grain
			src[y*w+x], enc[y*w+x] = 500+2*n, 500+n
			if x >= 33 { // the right block is a ramp: not flat
				src[y*w+x] += uint16(20 * (x - 33))
			}
		}
	}
	got := flatBlocks(src, enc, w, h, 32)
	if len(got) != 1 || math.Abs(got[0].enc/got[0].src-0.5) > 0.01 || got[0].band != 1 {
		t.Fatalf("%+v, want 1 block of the mid band at 0.5", got)
	}
}

func TestAChromaPlaneWithoutGrainGetsHalfTheLumasStrength(t *testing.T) {
	table := "filmgrn1\nE 0 10000000 1 7 1\n\tp 1 7 0 11 0 1 128 192 256 128 192 256\n" +
		"\tsY 2 0 40 255 60\n\tsCb 2 0 0 255 0\n\tsCr 2 0 12 255 12\n" +
		"\tcY 1 2 3 4\n\tcCb 0 0 0 0 0\n\tcCr 5 6 7 8 9\n"
	got := seedChroma(table)
	for _, want := range []string{"\tsCb 2 0 5 255 5\n", "\tcCb 0 0 0 0 0\n", "\tsCr 2 0 12 255 12\n", "\tcCr 5 6 7 8 9\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in\n%s", want, got)
		}
	}
	if seedChroma(got) != got {
		t.Error("a table with grain in every plane is left as it is")
	}
	f := noChange
	f.Seeded, f.Cb = true, 2
	if !strings.Contains(f.apply(table), "\tsCb 2 0 10 255 10\n") {
		t.Errorf("the factor scales the seed:\n%s", f.apply(table))
	}
}

func TestTheFilmGetsTheTableTheCalibrationMeasured(t *testing.T) {
	table := "filmgrn1\nE 0 9223372036854775807 1 7 1\n\tp 3 7 0 11 0 1 128 192 256 128 192 256\n" +
		"\tsY 2 0 44 255 44\n\tsCb 2 0 0 255 0\n\tsCr 2 0 0 255 0\n"
	scenes := []PassScene{{ID: 1, Start: 0, End: 10}}
	grains := map[int]SceneGrain{1: {Table: table, Scale: 1.75}}
	f := noChange
	f.Seeded, f.Cb, f.Cr = true, 0.33, 0.18
	measured := f.apply(scaleGrainTable(table, 1.75))
	film, _, err := filmGrain(scenes, grains, map[int]planeFactors{1: f})
	if err != nil {
		t.Fatal(err)
	}
	for _, plane := range []string{"sY", "sCb", "sCr"} {
		if a, b := planeLine(measured, plane), planeLine(film, plane); a != b || a == "" {
			t.Errorf("%s: measured %q, film %q", plane, a, b)
		}
	}
}

func planeLine(table, plane string) string {
	for _, line := range strings.Split(table, "\n") {
		if f := strings.Fields(line); len(f) > 0 && f[0] == plane {
			return strings.Join(f, " ")
		}
	}
	return ""
}

func TestTheGrainPercentileReadsTheMagnitudes(t *testing.T) {
	const w, h = 35, 35
	f := make([]uint16, w*h)
	for y := range h {
		for x := range w {
			f[y*w+x] = 500
			if (x+y)%2 == 0 {
				f[y*w+x] = 509 // a checkerboard: every pixel 4 or 5 from its 3x3 mean
			}
		}
	}
	var g grainHist
	g.add(f, w, 1, 1, 32)
	if p := g.percentile(0.99); p < 4 || p > 5.2 {
		t.Fatalf("99th percentile %v, want 4-5", p)
	}
	var none grainHist
	if none.percentile(0.99) != 0 {
		t.Error("nothing counted reads 0")
	}
}
