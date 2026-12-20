package profile

import (
	"math"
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
