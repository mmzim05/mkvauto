package profile

import (
	"context"
	"fmt"
	"math"
	"os"
	"strings"
	"testing"
	"time"
)

// synthetic sweep: size falls 10% per CRF step; the score falls ever faster
// as the CRF rises (concave against ln size), so each metric has a knee.
func syntheticSweep(group int, scale float64) GroupSweep {
	sw := GroupSweep{Group: group}
	for crf := 18.0; crf <= 40; crf += 2 {
		d := (crf - 18) * scale
		sw.Points = append(sw.Points, SweepPoint{CRF: crf,
			BytesPerSecond: 1e6 * math.Exp(-0.1*(crf-18)), Seconds: 3 - 0.05*(crf-18),
			Scores: map[string]float64{
				"cvvdp": 10 - 0.004*d*d, "vmaf_mean": 99 - 0.03*d*d, "vmaf_low": 97 - 0.05*d*d,
				"cambi": 0.5 + 0.004*d*d, "xpsnr": 48 - 0.04*d*d, "detail_loss": 0.01 + 0.0004*d*d,
				"softness": 0.02 + 0.0002*d*d}})
	}
	return sw
}

func TestPresetsOrderQualityBalancedSaver(t *testing.T) {
	sw := syntheticSweep(1, 1)
	var crf []int
	for _, ps := range PresetSlope {
		c, err := ChooseCRF(sw, DefaultMetrics, ps.Slope, 10)
		if err != nil {
			t.Fatal(err)
		}
		crf = append(crf, c.CRF)
	}
	if !(crf[0] < crf[1] && crf[1] < crf[2]) {
		t.Fatalf("quality %d, balanced %d, saver %d: want rising CRFs", crf[0], crf[1], crf[2])
	}
	if crf[1] < 19 || crf[1] > 39 {
		t.Errorf("balanced CRF %d is at the end of the sweep, not on a knee", crf[1])
	}
}

func TestAFloorLiftsTheCRFDown(t *testing.T) {
	sw := syntheticSweep(1, 1)
	free, _ := ChooseCRF(sw, DefaultMetrics, 2, 10)
	strict := append([]Metric(nil), DefaultMetrics...)
	strict[2].Floor = 96 // vmaf_mean must stay above 96
	got, _ := ChooseCRF(sw, strict, 2, 10)
	if got.CRF >= free.CRF || got.Lifted == 0 {
		t.Fatalf("free %d, with floor %d (lifted %d)", free.CRF, got.CRF, got.Lifted)
	}
}

func TestAMetricWithTooFewPointsIsLeftOutAndSaidSo(t *testing.T) {
	sw := syntheticSweep(1, 1)
	for i := range sw.Points {
		delete(sw.Points[i].Scores, "xpsnr")
	}
	c, err := ChooseCRF(sw, DefaultMetrics, 1, 10)
	if err != nil || len(c.Reasons) == 0 {
		t.Fatalf("%+v %v", c, err)
	}
	if _, err := ChooseCRF(GroupSweep{Group: 2}, DefaultMetrics, 1, 10); err == nil {
		t.Error("no points at all must be an error")
	}
}

func TestClampStepsOnlyLowersAndKeepsNeighboursClose(t *testing.T) {
	crf := []int{20, 34, 22, 22, 40}
	n := ClampSteps(crf, 4)
	for i := 1; i < len(crf); i++ {
		if d := crf[i] - crf[i-1]; d > 4 || d < -4 {
			t.Fatalf("step %d between %d and %d: %v", d, i-1, i, crf)
		}
	}
	if crf[0] > 20 || crf[1] > 34 || n == 0 {
		t.Fatalf("a CRF went up or nothing changed: %v (%d)", crf, n)
	}
	if ClampSteps([]int{1, 50}, 0) != 0 {
		t.Error("step 0 leaves them alone")
	}
}

func TestPlanPresetsEstimatesSizeAndTimeAndWarnsOverTheIdeal(t *testing.T) {
	scenes := []PassScene{{ID: 1, Group: 1, Start: 0, End: 100}, {ID: 2, Group: 2, Start: 100, End: 300}, {ID: 3, Group: 1, Start: 300, End: 400}}
	sweeps := []GroupSweep{syntheticSweep(1, 1), syntheticSweep(2, 1.6)}
	plans, err := PlanPresets(scenes, sweeps, PlanOptions{Ideal: 5 * time.Minute})
	if err != nil || len(plans) != 3 {
		t.Fatalf("%v %v", plans, err)
	}
	q, s := plans[0], plans[2]
	if q.Name != "quality" || s.Name != "saver" || !(q.EstBytes > s.EstBytes) {
		t.Fatalf("quality %v bytes, saver %v bytes", q.EstBytes, s.EstBytes)
	}
	if q.EstTime <= 0 || q.Warning == "" {
		t.Fatalf("quality time %v warning %q (ideal 5 min)", q.EstTime, q.Warning)
	}
	// the harder group (1.6x) must not get a higher CRF than the easy one at the same preset
	if plans[1].Scenes[1].CRF > plans[1].Scenes[0].CRF {
		t.Errorf("harder group got CRF %d above the easy group's %d", plans[1].Scenes[1].CRF, plans[1].Scenes[0].CRF)
	}
	if _, err := PlanPresets(scenes, sweeps[:1], PlanOptions{}); err == nil {
		t.Error("a group without a sweep must be an error")
	}
	if plans, _ := PlanPresets(scenes, sweeps, PlanOptions{}); plans[0].Warning != "" {
		t.Errorf("under the 6 h ideal there is no warning: %q", plans[0].Warning)
	}
}

// fakeEncoder: 1 s of footage; size falls with CRF, a parameter value changes it.
func fakeRunner(t *testing.T) SweepRunner {
	return SweepRunner{
		WorkDir: t.TempDir(),
		Encode: func(_ context.Context, clip string, p EncodeParams, out string) (EncodeResult, error) {
			size := 1e6 * math.Exp(-0.1*(p.CRF-18))
			if p.Extra["tune"] == "1" {
				size *= 0.9 // 10% smaller
			}
			if p.Extra["tune"] == "2" {
				size *= 1.2
			}
			return EncodeResult{Bytes: int64(size), Wall: 2 * time.Second, Seconds: 1}, os.WriteFile(out, []byte("x"), 0o644)
		},
		Score: func(_ context.Context, ref, dist string) (map[string]float64, error) {
			return map[string]float64{"vmaf_mean": 90}, nil
		},
	}
}

func TestSweepAveragesPerSecondOfFootage(t *testing.T) {
	sw, err := fakeRunner(t).Sweep(context.Background(), 7, []string{"a", "b"}, EncodeParams{Preset: 6}, []float64{20, 30})
	if err != nil || sw.Group != 7 || len(sw.Points) != 2 {
		t.Fatalf("%+v %v", sw, err)
	}
	if got, want := sw.Points[0].BytesPerSecond, 1e6*math.Exp(-0.2); math.Abs(got-want) > 2 {
		t.Errorf("bytes per second %v, want %v", got, want)
	}
	if sw.Points[0].Seconds != 2 || sw.Points[0].Scores["vmaf_mean"] != 90 {
		t.Errorf("%+v", sw.Points[0])
	}
}

func TestScreenRanksTheValueThatSavesBytesAtEqualScoreFirst(t *testing.T) {
	r := fakeRunner(t)
	sweep := syntheticSweep(1, 1)
	got, err := r.Screen(context.Background(), []string{"a"}, EncodeParams{CRF: 28, Preset: 6},
		[]ScreenParam{{Name: "tune", Values: []string{"1", "2"}}}, sweep, []Metric{{Name: "vmaf_mean", Weight: 1}})
	if err != nil || len(got) != 2 {
		t.Fatalf("%v %v", got, err)
	}
	if got[0].Value != "1" || got[0].Gain <= 0 || got[1].Gain >= 0 || math.Abs(got[0].SizeRatio-0.9) > 0.01 {
		t.Fatalf("%+v", got)
	}
}

// MKVAUTO_TEST_CLIP: a short clip to sweep for real (ffmpeg with libsvtav1 and libvmaf on the PATH).
func TestSweepOnARealClip(t *testing.T) {
	clip := os.Getenv("MKVAUTO_TEST_CLIP")
	if clip == "" {
		t.Skip("MKVAUTO_TEST_CLIP not set")
	}
	r := SweepRunner{Score: VMAFScore, WorkDir: t.TempDir()}
	sw, err := r.Sweep(context.Background(), 1, []string{clip}, EncodeParams{Preset: 8}, []float64{24, 32, 40})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range sw.Points {
		t.Logf("crf %.0f: %.0f B/s, %.2f s/s, %v", p.CRF, p.BytesPerSecond, p.Seconds, p.Scores)
	}
}

func TestAdaptiveSweepAddsPointsAroundEachPresetsCRFAndNoRepeats(t *testing.T) {
	r := fakeRunner(t)
	var seen []float64
	enc := r.Encode
	r.Encode = func(ctx context.Context, clip string, p EncodeParams, out string) (EncodeResult, error) {
		seen = append(seen, p.CRF)
		return enc(ctx, clip, p, out)
	}
	// scores that bend so each preset has a knee inside the range
	r.Score = func(_ context.Context, ref, dist string) (map[string]float64, error) {
		st, _ := os.Stat(dist)
		_ = st
		return map[string]float64{"vmaf_mean": 90}, nil
	}
	// use the synthetic curve through a custom encoder instead: score by size
	r.Encode = func(ctx context.Context, clip string, p EncodeParams, out string) (EncodeResult, error) {
		seen = append(seen, p.CRF)
		return EncodeResult{Bytes: int64(1e6 * math.Exp(-0.1*(p.CRF-18))), Wall: time.Second, Seconds: 1},
			os.WriteFile(out, []byte(g(p.CRF)), 0o644)
	}
	r.Score = func(_ context.Context, ref, dist string) (map[string]float64, error) {
		b, _ := os.ReadFile(dist)
		var crf float64
		fmt.Sscan(string(b), &crf)
		d := crf - 18
		return map[string]float64{"vmaf_mean": 99 - 0.03*d*d}, nil
	}
	m := []Metric{{Name: "vmaf_mean", Weight: 1}}
	sw, err := r.AdaptiveSweep(context.Background(), 1, []string{"a"}, EncodeParams{Preset: 6},
		[]float64{18, 22, 26, 30, 34, 38, 42, 46}, m, 18, 46)
	if err != nil {
		t.Fatal(err)
	}
	if len(sw.Points) <= 8 {
		t.Fatalf("no refinement points: %d", len(sw.Points))
	}
	count := map[float64]int{}
	for _, c := range seen {
		count[c]++
		if count[c] > 1 {
			t.Errorf("CRF %v encoded twice", c)
		}
	}
	for i := 1; i < len(sw.Points); i++ {
		if sw.Points[i].CRF <= sw.Points[i-1].CRF {
			t.Fatal("points must be sorted by CRF")
		}
	}
}

func TestAStraightLineAgainstLnSizeStillGivesThreeDifferentPresetsInsideTheSweep(t *testing.T) {
	// goodness = 20 + 3 ln(size): no bend in ln size (real sweeps look like this),
	// a knee in size itself.
	var sw GroupSweep
	sw.Group = 1
	for crf := 18.0; crf <= 46; crf += 4 {
		b := 2e6 * math.Exp(-0.13*(crf-18))
		sw.Points = append(sw.Points, SweepPoint{CRF: crf, BytesPerSecond: b,
			Scores: map[string]float64{"vmaf_mean": 20 + 3*math.Log(b/1e3)}})
	}
	m := []Metric{{Name: "vmaf_mean", Weight: 1}}
	var got []int
	for _, ps := range PresetSlope {
		c, err := ChooseCRF(sw, m, ps.Slope, 10)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, c.CRF)
	}
	if !(got[0] < got[1] && got[1] < got[2]) || got[0] <= 18 || got[2] >= 46 {
		t.Fatalf("quality, balanced, saver CRFs %v: want increasing and inside 18..46", got)
	}
}

func TestAFloorTheBestPointMissesIsLeftOut(t *testing.T) {
	// CAMBI 4.0+ at every CRF (black credits): its floor must not drag the CRF to the bottom.
	var pts []SweepPoint
	for crf := 18.0; crf <= 42; crf += 4 {
		pts = append(pts, SweepPoint{CRF: crf, BytesPerSecond: 1e6 * math.Exp(-0.1*(crf-18)),
			Scores: map[string]float64{"cambi": 4.05 + 0.01*(crf-18), "vmaf_mean": 99 - 0.3*(crf-18)}})
	}
	metrics := []Metric{{Name: "cambi", Weight: 2, LowerBetter: true, Floor: 4, HasFloor: true}, {Name: "vmaf_mean", Weight: 2}}
	c, err := ChooseCRF(GroupSweep{Group: 1, Points: pts}, metrics, 1, 18)
	if err != nil {
		t.Fatal(err)
	}
	if c.CRF <= 20 || c.Lifted != 0 {
		t.Errorf("CRF %d lifted %d: %v", c.CRF, c.Lifted, c.Reasons)
	}
	found := false
	for _, r := range c.Reasons {
		found = found || strings.Contains(r, "cambi floor 4 left out")
	}
	if !found {
		t.Errorf("no reason: %v", c.Reasons)
	}
}

func TestAFloorOnlyTheMeasuredBestPointMeetsIsLeftOut(t *testing.T) {
	// Moneyball group 4003 (#139): VMAF 91.04 measured at CRF 18, 90.8 on the
	// fitted line, which stays flat below CRF 18: the CRF went down to 10.
	var pts []SweepPoint
	for _, p := range [][3]float64{{18, 12433, 91.04}, {19, 11230, 90.70}, {22, 8381, 89.62}, {26, 4800, 87.92},
		{30, 2570, 86.31}, {34, 1329, 84.59}, {38, 850, 83.06}, {42, 618, 81.67}, {46, 457, 79.91}} {
		pts = append(pts, SweepPoint{CRF: p[0], BytesPerSecond: p[1] * 125, Scores: map[string]float64{"vmaf_mean": p[2]}})
	}
	metrics := []Metric{{Name: "vmaf_mean", Weight: 2, Floor: 91, HasFloor: true}}
	c, err := ChooseCRF(GroupSweep{Group: 1, Points: pts}, metrics, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if c.CRF <= 20 || c.Lifted != 0 {
		t.Errorf("CRF %d lifted %d: %v", c.CRF, c.Lifted, c.Reasons)
	}
}

func TestTheCRFNeverGoesBelowTheSweep(t *testing.T) {
	sw := syntheticSweep(1, 1)
	lowest := sw.Points[0].CRF
	for _, p := range sw.Points {
		lowest = math.Min(lowest, p.CRF)
	}
	for floor := 80.0; floor < 100; floor += 0.1 {
		strict := append([]Metric(nil), DefaultMetrics...)
		strict[2].Floor = floor
		c, err := ChooseCRF(sw, strict, 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		if float64(c.CRF) < lowest {
			t.Fatalf("floor %.1f: CRF %d, the sweep starts at %g", floor, c.CRF, lowest)
		}
	}
}

func TestFloorsFromReplacesTheFloorsOfTheNamedMetrics(t *testing.T) {
	m, err := FloorsFrom("cvvdp=8.5, vmaf_mean=88")
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range m {
		if x.Name == "cvvdp" && x.Floor != 8.5 || x.Name == "vmaf_mean" && x.Floor != 88 || x.Name == "xpsnr" && x.Floor != DefaultMetrics[5].Floor {
			t.Errorf("%+v", x)
		}
	}
	if DefaultMetrics[2].Name == "vmaf_mean" && DefaultMetrics[2].Floor == 88 {
		t.Error("the defaults must not change")
	}
	if _, err := FloorsFrom("nope=1"); err == nil {
		t.Error("an unknown metric must fail")
	}
}

func TestThePresetCapsLimitTheChosenCRF(t *testing.T) {
	scenes := []PassScene{{ID: 1, Group: 1, Start: 0, End: 100}}
	sweeps := []GroupSweep{syntheticSweep(1, 1)}
	free, err := PlanPresets(scenes, sweeps, PlanOptions{MaxCRF: map[string]int{}})
	if err != nil {
		t.Fatal(err)
	}
	capped, err := PlanPresets(scenes, sweeps, PlanOptions{MaxCRF: map[string]int{"balanced": 20}})
	if err != nil {
		t.Fatal(err)
	}
	for i, pl := range capped {
		if pl.Name == "balanced" && pl.Scenes[0].CRF != 20 && free[i].Scenes[0].CRF > 20 {
			t.Errorf("balanced CRF %d, want the cap 20 (uncapped %d)", pl.Scenes[0].CRF, free[i].Scenes[0].CRF)
		}
		if pl.Name == "saver" && pl.Scenes[0].CRF != free[i].Scenes[0].CRF {
			t.Error("saver changed by a cap on balanced")
		}
		if pl.Name == "quality" && pl.Scenes[0].CRF != min(free[i].Scenes[0].CRF, 20) {
			t.Errorf("quality CRF %d, want at most the balanced cap 20 (uncapped %d)", pl.Scenes[0].CRF, free[i].Scenes[0].CRF)
		}
	}
}

func TestNoPresetTakesAHigherCRFThanTheNextOne(t *testing.T) {
	scenes := []PassScene{{ID: 1, Group: 1, Start: 0, End: 100}, {ID: 2, Group: 2, Start: 100, End: 200}}
	sweeps := []GroupSweep{syntheticSweep(1, 1), syntheticSweep(2, 1.6)}
	plans, err := PlanPresets(scenes, sweeps, PlanOptions{MaxCRF: map[string]int{"balanced": 12}})
	if err != nil {
		t.Fatal(err)
	}
	for i := range plans[0].Scenes {
		q, b, s := plans[0].Scenes[i].CRF, plans[1].Scenes[i].CRF, plans[2].Scenes[i].CRF
		if q > b || b > s || b > 12 {
			t.Errorf("scene %d: quality %d, balanced %d (cap 12), saver %d", i+1, q, b, s)
		}
	}
}

func TestAdaptiveSweepScoresCVVDPAtThreeCoarseCRFs(t *testing.T) {
	r := fakeRunner(t)
	r.Encode = func(_ context.Context, clip string, p EncodeParams, out string) (EncodeResult, error) {
		return EncodeResult{Bytes: int64(1e6 * math.Exp(-0.1*(p.CRF-18))), Wall: time.Second, Seconds: 1},
			os.WriteFile(out, []byte(g(p.CRF)), 0o644)
	}
	r.Score = func(ctx context.Context, ref, dist string) (map[string]float64, error) {
		b, _ := os.ReadFile(dist)
		var crf float64
		fmt.Sscan(string(b), &crf)
		d := crf - 18
		s := map[string]float64{"vmaf_mean": 99 - 0.03*d*d}
		if !cvvdpSkipped(ctx) {
			s["cvvdp"] = 10 - 0.002*d*d
		}
		return s, nil
	}
	sw, err := r.AdaptiveSweep(context.Background(), 1, []string{"a"}, EncodeParams{Preset: 6},
		[]float64{18, 22, 26, 30, 34, 38, 42, 46}, DefaultMetrics, 18, 46)
	if err != nil {
		t.Fatal(err)
	}
	var at []float64
	for _, p := range sw.Points {
		if _, ok := p.Scores["cvvdp"]; ok {
			at = append(at, p.CRF)
		}
	}
	if fmt.Sprint(at) != "[18 30 46]" || len(sw.Points) <= 8 {
		t.Fatalf("cvvdp at %v of %d points", at, len(sw.Points))
	}
}
