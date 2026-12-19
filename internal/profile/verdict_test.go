package profile

import (
	"math"
	"testing"
)

func saved(t *testing.T, sections ...Section) string {
	t.Helper()
	dir := t.TempDir()
	if err := SaveQuality(dir, &Quality{Sections: sections, Encoded: MediaSize{Bytes: 100}}); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestAVerdictIsSavedWithTheSectionAndCanBeTakenBack(t *testing.T) {
	dir := saved(t, Section{At: 10}, Section{At: 70})
	if err := SetVerdict(dir, 70.2, VerdictSoft); err != nil {
		t.Fatal(err)
	}
	q, _ := LoadQuality(dir)
	if q.Sections[0].Verdict != "" || q.Sections[1].Verdict != VerdictSoft {
		t.Errorf("verdicts %q %q", q.Sections[0].Verdict, q.Sections[1].Verdict)
	}
	if err := SetVerdict(dir, 70, ""); err != nil {
		t.Fatal(err)
	}
	if q, _ = LoadQuality(dir); q.Sections[1].Verdict != "" {
		t.Error("the verdict was not taken back")
	}
	if SetVerdict(dir, 70, "gorgeous") == nil || SetVerdict(dir, 500, VerdictFine) == nil {
		t.Error("an unknown verdict or a place with no section must be refused")
	}
	if SetVerdict(t.TempDir(), 1, VerdictFine) == nil {
		t.Error("a movie with no measurements cannot be judged")
	}
}

func TestVerdictsSurviveMeasuringTheSameEncodeAgainButNotANewEncode(t *testing.T) {
	before := &Quality{Encoded: MediaSize{Bytes: 100}, Sections: []Section{{At: 10, Verdict: VerdictFine}, {At: 90, Verdict: VerdictSoft}}}
	same := &Quality{Encoded: MediaSize{Bytes: 100}, Sections: []Section{{At: 10.1}, {At: 50}}}
	carryVerdicts(same, before)
	if same.Sections[0].Verdict != VerdictFine || same.Sections[1].Verdict != "" {
		t.Errorf("same encode: %+v", same.Sections)
	}
	other := &Quality{Encoded: MediaSize{Bytes: 90}, Sections: []Section{{At: 10}}}
	carryVerdicts(other, before)
	if other.Sections[0].Verdict != "" {
		t.Error("a verdict about another encode was carried over")
	}
}

func judged(verdict string, vmaf, low float64) Judged {
	return Judged{Film: "Film", Section: Section{VMAF: vmaf, VMAFMin: low, SSIM: 0.9, Verdict: verdict}}
}

func TestTheThresholdSeparatingFineFromSoftIsSuggestedBetweenTheTwoGroups(t *testing.T) {
	sections := []Judged{
		judged(VerdictFine, 97, 94), judged(VerdictFine, 96, 93), judged(VerdictFine, 98, 95), judged(VerdictFine, 95.5, 92.5),
		judged(VerdictSoft, 91, 88), judged(VerdictLittleSoft, 93, 90), judged(VerdictSoft, 89, 85),
		judged(VerdictBanding, 99, 99), judged(VerdictOther, 50, 50),
	}
	c := Calibrate(sections)
	if !c.Enough || c.Fine != 4 || c.Soft != 3 || c.Banding != 1 || c.Other != 1 {
		t.Fatalf("counts %+v", c)
	}
	var mean *MeasureFit
	for i := range c.Measures {
		if c.Measures[i].Name == "VMAF mean" {
			mean = &c.Measures[i]
		}
	}
	if mean == nil || mean.Setting != "tuningVMAFMean" {
		t.Fatalf("measures %+v", c.Measures)
	}
	if math.Abs(mean.Threshold-94.25) > 1e-9 || mean.Accuracy != 1 {
		t.Errorf("threshold %v accuracy %v, want 94.25 and 1 (between 93 and 95.5)", mean.Threshold, mean.Accuracy)
	}
	// SSIM is the same for every section: it separates nothing, so it ranks last.
	if last := c.Measures[len(c.Measures)-1]; last.Name != "SSIM" || last.Accuracy > 0.51 {
		t.Errorf("last measure %+v", last)
	}
}

func TestTooFewVerdictsSuggestNothing(t *testing.T) {
	c := Calibrate([]Judged{judged(VerdictFine, 97, 94), judged(VerdictFine, 96, 93), judged(VerdictSoft, 80, 70)})
	if c.Enough || len(c.Measures) != 0 || c.Fine != 2 || c.Soft != 1 {
		t.Errorf("%+v", c)
	}
}

func TestOverlappingVerdictsGetTheBestCompromiseAndSayHowGoodItIs(t *testing.T) {
	c := Calibrate([]Judged{
		judged(VerdictFine, 97, 0), judged(VerdictFine, 96, 0), judged(VerdictFine, 92, 0),
		judged(VerdictSoft, 95, 0), judged(VerdictSoft, 91, 0), judged(VerdictSoft, 90, 0)})
	m := c.Measures[0]
	if m.Name != "VMAF mean" || m.Accuracy < 0.8 || m.Accuracy >= 1 {
		t.Errorf("%+v", m)
	}
	if m.FineMin != 92 || m.SoftMax != 95 {
		t.Errorf("ranges %+v", m)
	}
}
