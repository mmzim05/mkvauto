package profile

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func hours(h float64) time.Duration { return time.Duration(h * float64(time.Hour)) }

// fake projections: each preset is a bit faster than the one before.
func fakeProjection(byPreset map[int]float64) func(int) (time.Duration, error) {
	return func(p int) (time.Duration, error) { return hours(byPreset[p]), nil }
}

func TestTheSlowestPresetThatFitsTheTargetIsTaken(t *testing.T) {
	got, err := choosePreset(4, 10, hours(4), hours(6),
		fakeProjection(map[int]float64{4: 7, 5: 5.1, 6: 3.9, 7: 3, 8: 2}))
	if err != nil || got.Preset != 6 || got.Fits != "target" {
		t.Fatalf("got %+v, %v; want preset 6 fitting the target", got, err)
	}
	if len(got.Tried) != 3 {
		t.Errorf("tried %d presets, want 3 (it stops at the first that fits)", len(got.Tried))
	}
}

func TestAFilmThatFitsAtTheStartKeepsItsPreset(t *testing.T) {
	got, _ := choosePreset(4, 10, hours(4), hours(6), fakeProjection(map[int]float64{4: 2}))
	if got.Preset != 4 || got.Fits != "target" || len(got.Tried) != 1 {
		t.Errorf("got %+v", got)
	}
}

func TestWhenNothingFitsTheTargetTheSlowestWithinTheCapIsTaken(t *testing.T) {
	got, _ := choosePreset(4, 8, hours(4), hours(6),
		fakeProjection(map[int]float64{4: 8, 5: 5.5, 6: 4.5, 7: 4.2, 8: 4.1}))
	if got.Preset != 5 || got.Fits != "cap" {
		t.Errorf("got %+v, want preset 5 within the cap", got)
	}
}

func TestWhenEvenTheFastestIsOverTheCapItSaysSoAndGoesOn(t *testing.T) {
	got, _ := choosePreset(4, 6, hours(4), hours(6),
		fakeProjection(map[int]float64{4: 14, 5: 10, 6: 8}))
	if got.Preset != 6 || got.Fits != "" {
		t.Fatalf("got %+v, want the fastest preset, fitting nothing", got)
	}
	if reason := budgetReason(got, 4, hours(4), hours(6)); !strings.Contains(reason, "EXCEEDED") ||
		!strings.Contains(reason, "preset 6") {
		t.Errorf("reason: %s", reason)
	}
}

func TestAFailedMeasurementStopsTheSearch(t *testing.T) {
	_, err := choosePreset(4, 8, hours(4), hours(6),
		func(int) (time.Duration, error) { return 0, errors.New("encoder died") })
	if err == nil {
		t.Error("a failed trial encode must be an error")
	}
}

func TestTheProjectionLeavesOutTheEncodersStartup(t *testing.T) {
	// A 96 frame clip took 9 s, 1 s of it startup: 12 fps. A film of 144000
	// frames (100 min) takes 12000 s, times the overhead.
	got := project(144000, 96, 9*time.Second, time.Second)
	want := time.Duration(12000 * budgetOverhead * float64(time.Second))
	if d := got - want; d < -time.Second || d > time.Second {
		t.Errorf("projected %v, want %v", got, want)
	}
	if project(1000, 96, time.Second, 2*time.Second) != 0 {
		t.Error("a clip that took less than the startup cannot project a time")
	}
}

func TestTheBudgetDefaultsAndTheTargetNeverExceedsTheCap(t *testing.T) {
	target, limit := Tuning{}.budget()
	if target != hours(4) || limit != hours(6) {
		t.Errorf("defaults %v %v", target, limit)
	}
	target, limit = Tuning{TargetHours: 8, CapHours: 5}.budget()
	if limit < target {
		t.Errorf("cap %v below target %v", limit, target)
	}
}
