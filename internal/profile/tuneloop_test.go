package profile

import (
	"context"
	"math"
	"strings"
	"testing"
)

// response is a smooth loss rising with the CRF, as the trials show: 2% at
// CRF 28.2.
func response(x float64) float64 { return 0.002 * math.Exp(0.28*(x-20)) }

func runLoop(t *testing.T, plan loop, loss func(float64) float64) (Trial, []Trial, string) {
	return runLoopSized(t, plan, loss, func(x float64) int64 { return int64(1e9 * math.Exp(-0.08*x)) })
}

// runLoopSized is runLoop with the encode size at each CRF. It fails the
// test when the loop encodes a CRF twice, or one at or above a CRF that
// failed: a setting known to be no better than a failed one.
func runLoopSized(t *testing.T, plan loop, loss func(float64) float64,
	size func(float64) int64) (Trial, []Trial, string) {
	t.Helper()
	seen := map[float64]bool{}
	lowestFail := math.Inf(1)
	best, trials, stop, err := search(context.Background(), plan, func(_ context.Context, x float64) (Trial, error) {
		if seen[x] {
			t.Fatalf("CRF %g was encoded twice", x)
		}
		if x >= lowestFail {
			t.Fatalf("CRF %g was tried although CRF %g had failed", x, lowestFail)
		}
		seen[x] = true
		if loss(x) > plan.Target {
			lowestFail = x
		}
		return Trial{X: x, Loss: loss(x), Size: size(x), Estimate: size(x)}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return best, trials, stop
}

func testPlan(start float64) loop {
	return loop{Start: start, Lowest: start - 8, Highest: start + 12, Target: 0.02,
		Attempts: 6, MinGain: 0.08}
}

// sizeAt is the encode size at a CRF: 8% smaller for each CRF up.
func sizeAt(x float64) int64 { return int64(1e9 * math.Exp(-0.08*x)) }

// goalAt is a goal that CRF x just meets.
func goalAt(x float64) int64 { return sizeAt(x) + 1 }

func TestTheLoopRaisesTheCRFJustFarEnoughToMeetTheSavingGoal(t *testing.T) {
	p := testPlan(23)
	p.Goal = goalAt(27)
	best, trials, stop := runLoop(t, p, response)
	if best.X != 27 || stop != stopGoal {
		t.Fatalf("best CRF %g, stop %q; want 27, the lowest CRF that meets the goal: %+v",
			best.X, stop, trials)
	}
	if len(trials) > 4 {
		t.Fatalf("%d trials; want 4 or fewer for a smooth response: %+v", len(trials), trials)
	}
}

func TestAFilmThatAlreadySavesEnoughKeepsItsCRF(t *testing.T) {
	p := testPlan(23)
	p.Goal = goalAt(20) // met at 23 already
	best, trials, stop := runLoop(t, p, response)
	if best.X != 23 || len(trials) != 1 || stop != stopGoal {
		t.Fatalf("best %g after %d trials, stop %q; want the start CRF kept", best.X, len(trials), stop)
	}
}

func TestTheLoopLowersTheCRFOfAFilmThatLosesTooMuchThenMeetsTheGoal(t *testing.T) {
	p := testPlan(34)
	p.Goal = goalAt(28)
	best, trials, _ := runLoop(t, p, response)
	if best.X != 28 {
		t.Fatalf("best CRF %g; want 28 from above: %+v", best.X, trials)
	}
	if len(trials) > 5 {
		t.Fatalf("%d trials: %+v", len(trials), trials)
	}
}

func TestAFloorStopsTheClimbBeforeTheGoal(t *testing.T) {
	// The goal needs CRF 30, the loss passes only up to CRF 28.
	p := testPlan(23)
	p.Goal = goalAt(30)
	best, trials, stop := runLoop(t, p, response)
	if best.X != 28 || stop != stopBracketed {
		t.Fatalf("best %g, stop %q; want the highest passing CRF 28 and the floors named: %+v",
			best.X, stop, trials)
	}
	if p.met(best) {
		t.Fatal("the goal cannot be met here")
	}
}

func TestTheLoopStopsAtTheHighestCRFAllowedWhenEverythingPassesButTheGoalIsOutOfReach(t *testing.T) {
	p := testPlan(23)
	p.Goal = 1
	best, trials, stop := runLoop(t, p, func(float64) float64 { return 0.001 })
	if best.X != 35 || stop != stopCeiling {
		t.Fatalf("best %g, stop %q; want the ceiling 35: %+v", best.X, stop, trials)
	}
	if len(trials) > 4 {
		t.Fatalf("%d trials to reach the ceiling: %+v", len(trials), trials)
	}
}

func TestTheLoopGivesUpWhereALowerCRFGainsNothing(t *testing.T) {
	// The loss is the disc's noise: no CRF gets under the target.
	best, trials, stop := runLoop(t, testPlan(23), func(x float64) float64 { return 0.05 - 0.0001*(23-x) })
	if stop != stopNoGain || best.X != 21 && best.X != 23 {
		t.Fatalf("best %g, stop %q: %+v", best.X, stop, trials)
	}
	if len(trials) > 3 {
		t.Fatalf("kept trying: %+v", trials)
	}
}

func TestTheLoopNeverSpendsMoreThanItsAttempts(t *testing.T) {
	p := testPlan(23)
	p.Attempts = 2
	p.Goal = goalAt(30)
	best, trials, stop := runLoop(t, p, response)
	if len(trials) != 2 || stop != stopAttempts {
		t.Fatalf("%d trials, stop %q; want 2 and the attempts spent", len(trials), stop)
	}
	if best.Loss > 0.02 {
		t.Fatalf("best %+v fails the target although a trial passed", best)
	}
}

func TestEveryTrialIsInTheReportWithItsLossAndSize(t *testing.T) {
	p := testPlan(23)
	p.Goal = goalAt(32) // out of reach: the loop meets a failing CRF
	_, trials, _ := runLoop(t, p, response)
	text := trialsText(trials, 0.02)
	for _, want := range []string{"CRF 23 loses 0.5%", "(passes)", "(fails)", "MB"} {
		if !strings.Contains(text, want) {
			t.Errorf("trials %q lack %q", text, want)
		}
	}
}

func TestTheClimbStopsAtTheKneeWhereAHigherCRFSavesTooLittle(t *testing.T) {
	p := testPlan(23)
	p.MinSaving = 0.02
	p.Goal = 1 // out of reach: only the guard can stop the climb
	// Size falls 8% a CRF up to 26, then hardly at all.
	size := func(x float64) int64 {
		if x <= 26 {
			return sizeAt(x)
		}
		return int64(1e9 * math.Exp(-0.08*26-0.002*(x-26)))
	}
	best, trials, stop := runLoopSized(t, p, func(float64) float64 { return 0.001 }, size)
	// The climb jumps several CRFs at once, so the knee is found by
	// narrowing the wide gaps, not exactly: it must stop for the knee, and
	// not at the ceiling it could have run to.
	if best.X < 26 || best.X >= 35 || stop != stopKnee {
		t.Fatalf("best %g, stop %q; want a stop at the knee: %+v", best.X, stop, trials)
	}
}

func TestAFailedTrialSendsTheNextOneTowardThePassingSideNeverPastIt(t *testing.T) {
	// A response with a cliff: CRF 26 and up lose far too much.
	cliff := func(x float64) float64 {
		if x >= 26 {
			return 0.3
		}
		return 0.004
	}
	p := testPlan(23)
	p.Goal = goalAt(30)
	best, trials, _ := runLoop(t, p, cliff)
	if best.X != 25 {
		t.Fatalf("best %g; want 25, the last before the cliff: %+v", best.X, trials)
	}
	if len(trials) > 5 {
		t.Fatalf("%d trials: %+v", len(trials), trials)
	}
}
