package profile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTheReasonListsEveryTrialTheThresholdsAndWhyItStopped(t *testing.T) {
	trial := &detailTrial{clips: []string{"a", "b", "c", "d"},
		thresholds: DefaultThresholds(),
		scores: map[float64]Measures{
			23: {Detail: 0.004, VMAF: 98, Low: 95, Cambi: 0.4, SourceCambi: 0.5, Softness: 0.02},
			29: {Detail: 0.031, VMAF: 94, Low: 90, Cambi: 0.9, SourceCambi: 0.5},
		}}
	trials := []Trial{{X: 23, Loss: 0.4, Size: 4e6, Estimate: 40e9}, {X: 29, Loss: 1.6, Size: 2e6, Estimate: 21e9}}
	got := trial.reason(23, trials[0], trials, stopBracketed, 100e9, 0.7)
	for _, want := range []string{"4 places of the film, easy to hard", "VMAF mean >= 96", "softness <= 10%", "CRF 23: detail loss 0.4%, softness 2.0%",
		"(passes)", "CRF 29: detail loss 3.1%", "(fails detail loss)", "saving 60%, below the 70% goal, because of detail loss", "60% smaller than the raw", "chose CRF 23"} {
		if !strings.Contains(got, want) {
			t.Errorf("reason lacks %q:\n%s", want, got)
		}
	}
	none := trial.reason(23, trials[1], trials[1:], stopFloor, 100e9, 0.35)
	if !strings.Contains(none, "nothing met the thresholds") {
		t.Errorf("reason of a search that found nothing: %s", none)
	}
}

func TestTheScoreIsTheWorstOfTheFourMeasuresAsAMultipleOfItsLimit(t *testing.T) {
	th := DefaultThresholds()
	good := Measures{Detail: 0.01, VMAF: 98, Low: 95, Cambi: 0.3, SourceCambi: 0.5, Softness: 0.03}
	if s := th.Score(good); s > 1 {
		t.Fatalf("a good encode scores %v; want it within the limits (<= 1)", s)
	}
	for name, bad := range map[string]Measures{
		"detail": {Detail: 0.04, VMAF: 98, Low: 95, Cambi: 0.3, SourceCambi: 0.5},
		"vmaf":   {Detail: 0.01, VMAF: 90, Low: 95, Cambi: 0.3, SourceCambi: 0.5},
		"low":    {Detail: 0.01, VMAF: 98, Low: 80, Cambi: 0.3, SourceCambi: 0.5},
		"cambi":  {Detail: 0.01, VMAF: 98, Low: 95, Cambi: 2.0, SourceCambi: 0.5},
		"soft":   {Detail: 0.01, VMAF: 98, Low: 95, Cambi: 0.3, SourceCambi: 0.5, Softness: 0.2},
	} {
		if s := th.Score(bad); s <= 1 {
			t.Errorf("%s over its limit scores %v; want above 1", name, s)
		}
	}
	// A stricter VMAF floor fails the same encode.
	strict := Thresholds{VMAFMean: 99}
	if strict.Score(good) <= 1 {
		t.Error("a VMAF floor of 99 passed a VMAF 98 encode")
	}
}

func TestThresholdsAreFilledInAndValidated(t *testing.T) {
	if got := (Thresholds{}).WithDefaults(); got != DefaultThresholds() {
		t.Fatalf("defaults = %+v", got)
	}
	if got := (Thresholds{VMAFMean: 90}).WithDefaults(); got.VMAFMean != 90 || got.VMAFLow != DefaultVMAFLow {
		t.Fatalf("a set field was overwritten: %+v", got)
	}
	for name, bad := range map[string]Thresholds{
		"vmaf over 100": {VMAFMean: 101}, "negative low": {VMAFLow: -1},
		"negative margin": {CambiMargin: -0.1}, "detail over 1": {DetailLoss: 1.5},
		"softness over 1": {Softness: 2},
	} {
		if bad.Validate() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if err := DefaultThresholds().Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestTheTuningDefaultsCarryTheAttemptsAndThresholds(t *testing.T) {
	got := Tuning{}.withDefaults()
	if got.MinSaving != DefaultMinSaving || got.Thresholds.Softness != DefaultSoftness ||
		got.Attempts != DefaultTuningAttempts || got.Thresholds != DefaultThresholds() ||
		got.Spots != DefaultTuningSpots {
		t.Fatalf("defaults = %+v", got)
	}
}

func TestLibvmafFramesGiveTheMeanTheLowAndTheWorstBanding(t *testing.T) {
	log := filepath.Join(t.TempDir(), "v.json")
	var frames []string
	for i := 0; i < 200; i++ {
		score := "97"
		if i == 0 || i == 1 {
			score = "60" // the 1% low
		}
		cambi := "0.2"
		if i == 50 {
			cambi = "1.4"
		}
		frames = append(frames, `{"metrics":{"vmaf":`+score+`,"cambi":`+cambi+`}}`)
	}
	os.WriteFile(log, []byte(`{"frames":[`+strings.Join(frames, ",")+`]}`), 0o644)
	m, err := readFrameMetrics(log)
	if err != nil || len(m.vmaf) != 200 || m.cambi != 1.4 {
		t.Fatalf("metrics = %d frames, cambi %v, %v", len(m.vmaf), m.cambi, err)
	}
	mean, low := meanAndLow(m.vmaf)
	if mean < 96.5 || mean > 96.8 || low != 60 {
		t.Fatalf("mean %v low %v; want about 96.6 and 60", mean, low)
	}
}

func TestEdgesFallWhenAPictureIsSmeared(t *testing.T) {
	const width, height = 64, 64
	sharp := make([]uint16, width*height)
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			if (x/8+y/8)%2 == 0 {
				sharp[y*width+x] = 800 // a checkerboard of 8 pixel squares
			} else {
				sharp[y*width+x] = 200
			}
		}
	}
	soft := make([]uint16, len(sharp))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			sum, n := 0, 0
			for dx := -6; dx <= 6; dx++ { // a horizontal smear
				if x+dx >= 0 && x+dx < width {
					sum += int(sharp[y*width+x+dx])
					n++
				}
			}
			soft[y*width+x] = uint16(sum / n)
		}
	}
	sharpEdges, softEdges := frameEdges(sharp, width, height), frameEdges(soft, width, height)
	if softEdges >= sharpEdges {
		t.Fatalf("edges %v of the smear against %v of the sharp picture", softEdges, sharpEdges)
	}
	if got := softness(sharpEdges, softEdges); got <= 0.1 || got >= 1 {
		t.Errorf("softness of the smear = %v; want a clear share", got)
	}
	if got := softness(sharpEdges, sharpEdges*1.2); got != 0 {
		t.Errorf("an encode sharper than the source is soft by %v", got)
	}
	if got := softness(0, 5); got != 0 {
		t.Errorf("softness against a source with no edges = %v", got)
	}
}
