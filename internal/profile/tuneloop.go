package profile

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
)

// The encoder tuning is a feedback loop: encode short sections with a
// parameter (the CRF), measure how much quality the encode lost, and let
// the trials so far steer the next one, until the loss meets the target
// within a CRF step, a step gains nothing, or the attempts run out. The
// goal is the smallest encode that still meets the target. Quality lost
// and the size of an encode are smooth and monotone in the CRF, so a
// secant step on the log of the loss between the nearest passing and
// failing trials lands on the answer in two or three trials; a PID
// controller would add nothing for a response that does not drift (a
// worker that finds one that does should say so in the report).

// Trial is one encode of the sections at a parameter x (the CRF) and what
// it measured: Loss is the quality lost (lower is better, 0 is none).
type Trial struct {
	X    float64
	Loss float64
	Size int64
	// Estimate is the size of the whole film's video this trial predicts.
	Estimate int64
}

// loop is what a search is told: where it starts, the bounds of x, the
// loss that passes (<= Target), how many encodes it may spend and how
// little a step down may gain before it is not worth another.
type loop struct {
	Start, Lowest, Highest float64
	Target                 float64
	Attempts               int
	// MinGain is the share of the loss a lower x must remove to be tried
	// on (while descending: a lower CRF that only keeps the disc's noise).
	MinGain float64
	// Goal is the largest estimated size (bytes of the whole encode) that
	// meets the saving the user asked for against the raw; 0 asks for none.
	// A film that already meets it at its start CRF keeps that CRF: the
	// goal is a floor on the saving, not a cap.
	Goal int64
	// MinSaving is the share of the size a step up must save to be worth
	// taking, per CRF (0.02): the guard that ends a climb that gains
	// nothing.
	MinSaving float64
}

// Stop reasons of a search, shown in the report.
const (
	stopBracketed = "the best CRF is bracketed by a passing and a failing trial"
	stopCeiling   = "the highest CRF allowed passes"
	stopFloor     = "the lowest CRF allowed still fails"
	stopNoGain    = "a lower CRF gains too little"
	stopAttempts  = "the attempts are spent"
	stopKnee      = "a higher CRF saves too little size to be worth it"
	stopGoal      = "the saving goal is met"
)

// search runs the loop. measure encodes and measures at x; the same x is
// never measured twice (the cache), so a step that lands on a tried CRF
// ends the search instead. It returns the trials in the order made, the
// best one (the highest x that passes; with none passing, the lowest loss)
// and why it stopped.
func search(ctx context.Context, plan loop,
	measure func(ctx context.Context, x float64) (Trial, error)) (best Trial, trials []Trial, stop string, err error) {
	tried := map[float64]Trial{}
	x := plan.Start
	for len(trials) < max(plan.Attempts, 1) {
		if err := ctx.Err(); err != nil {
			return Trial{}, trials, "", err
		}
		trial, err := measure(ctx, x)
		if err != nil {
			return Trial{}, trials, "", err
		}
		tried[x] = trial
		trials = append(trials, trial)
		if stop = plan.finished(trials); stop != "" {
			break
		}
		next := plan.next(trials)
		if _, again := tried[next]; again || next == x {
			stop = stopBracketed
			break
		}
		x = next
	}
	if stop == "" {
		stop = stopAttempts
	}
	return plan.pick(trials), trials, stop, nil
}

// passing and failing split the trials by the target.
func (plan loop) passing(trials []Trial) (best *Trial) {
	for i := range trials {
		if trials[i].Loss <= plan.Target && (best == nil || trials[i].X > best.X) {
			best = &trials[i]
		}
	}
	return best
}

func (plan loop) failing(trials []Trial) (nearest *Trial) {
	for i := range trials {
		if trials[i].Loss > plan.Target && (nearest == nil || trials[i].X < nearest.X) {
			nearest = &trials[i]
		}
	}
	return nearest
}

// passesBySize are the passing trials that carry a size, lowest x first.
func (plan loop) passesBySize(trials []Trial) []Trial {
	var passes []Trial
	for _, t := range trials {
		if t.Loss <= plan.Target && t.Size > 0 {
			passes = append(passes, t)
		}
	}
	sort.Slice(passes, func(i, j int) bool { return passes[i].X < passes[j].X })
	return passes
}

// thin reports that a step from lower up to higher saved less than
// MinSaving of the size for each CRF it climbed.
func (plan loop) thin(lower, higher Trial) bool {
	saved := 1 - float64(higher.Size)/float64(lower.Size)
	return saved < plan.MinSaving*(higher.X-lower.X)
}

// kneeAt is the passing trial a climb stopped at: the one whose next
// CRF up saved less than MinSaving of its size. A wider gap that saved
// too little proves nothing about the CRFs between (the knee may be
// inside it): see unsettled. Sizes are the trials' own, only the ratio
// counts.
func (plan loop) kneeAt(trials []Trial) *Trial {
	if plan.MinSaving <= 0 {
		return nil
	}
	passes := plan.passesBySize(trials)
	for i := 1; i < len(passes); i++ {
		if passes[i].X-passes[i-1].X <= 1 && plan.thin(passes[i-1], passes[i]) {
			knee := passes[i-1]
			return &knee
		}
	}
	return nil
}

// hasUnsettled reports that unsettled finds a gap to look into.
func (plan loop) hasUnsettled(trials []Trial) bool {
	_, _, ok := plan.unsettled(trials)
	return ok
}

// unsettled is the widest-reaching pair of passing trials more than one
// CRF apart that saved too little: the knee may lie between them, so the
// loop looks there before it climbs on. ok is false when there is none.
func (plan loop) unsettled(trials []Trial) (lower, higher Trial, ok bool) {
	if plan.MinSaving <= 0 {
		return Trial{}, Trial{}, false
	}
	passes := plan.passesBySize(trials)
	for i := len(passes) - 1; i > 0; i-- {
		if passes[i].X-passes[i-1].X > 1 && plan.thin(passes[i-1], passes[i]) {
			return passes[i-1], passes[i], true
		}
	}
	return Trial{}, Trial{}, false
}

// pick is the answer: the highest x that passes (the knee's, when a climb
// stopped there), else the trial with the least loss.
func (plan loop) pick(trials []Trial) Trial {
	if reached, _ := plan.goalReached(trials); reached != nil {
		return *reached
	}
	if knee := plan.kneeAt(trials); knee != nil {
		return *knee
	}
	if best := plan.passing(trials); best != nil {
		return *best
	}
	least := trials[0]
	for _, t := range trials {
		if t.Loss < least.Loss {
			least = t
		}
	}
	return least
}

// met reports a trial whose estimated size reaches the goal (any trial
// does when there is none).
func (plan loop) met(t Trial) bool { return plan.Goal <= 0 || t.Estimate <= plan.Goal }

// goalReached is the passing trial with the lowest x that meets the goal,
// and nearest, the passing trial just below it that does not (nil if
// none was tried): the goal lies between them.
func (plan loop) goalReached(trials []Trial) (reached, nearest *Trial) {
	for i := range trials {
		t := &trials[i]
		if t.Loss <= plan.Target && plan.met(*t) && (reached == nil || t.X < reached.X) {
			reached = t
		}
	}
	if reached == nil {
		return nil, nil
	}
	for i := range trials {
		t := &trials[i]
		if t.Loss <= plan.Target && t.X < reached.X && (nearest == nil || t.X > nearest.X) {
			nearest = t
		}
	}
	return reached, nearest
}

// finished says why the trials so far are enough, or "".
func (plan loop) finished(trials []Trial) string {
	pass, fail := plan.passing(trials), plan.failing(trials)
	last := trials[len(trials)-1]
	reached, below := plan.goalReached(trials)
	switch {
	case plan.kneeAt(trials) != nil:
		return stopKnee
	case reached != nil && (below == nil || reached.X-below.X <= 1):
		return stopGoal
	case reached != nil:
		return ""
	case plan.hasUnsettled(trials):
		return ""
	case pass != nil && fail != nil && fail.X-pass.X <= 1:
		return stopBracketed
	case pass != nil && pass.X >= plan.Highest:
		return stopCeiling
	case pass == nil && last.X <= plan.Lowest:
		return stopFloor
	case pass == nil && plan.stalled(trials):
		return stopNoGain
	}
	return ""
}

// stalled reports that, with nothing passing yet, the last step down
// removed less than MinGain of the loss before it.
func (plan loop) stalled(trials []Trial) bool {
	if len(trials) < 2 {
		return false
	}
	byX := append([]Trial(nil), trials...)
	sort.Slice(byX, func(i, j int) bool { return byX[i].X > byX[j].X })
	for i, t := range byX {
		if t == trials[len(trials)-1] && i > 0 {
			before := byX[i-1]
			return before.Loss-t.Loss < plan.MinGain*before.Loss
		}
	}
	return false
}

// next is the x to try now: inside the gap where the goal is met (bisect),
// else up from the passing trial by what the goal still needs, between
// passing and failing trials by their log loss, below the failing ones
// while nothing passes.
func (plan loop) next(trials []Trial) float64 {
	pass, failed := plan.passing(trials), plan.failing(trials)
	if reached, below := plan.goalReached(trials); reached != nil && below != nil {
		return math.Floor((reached.X + below.X) / 2)
	}
	if lower, higher, ok := plan.unsettled(trials); ok {
		return math.Floor((lower.X + higher.X) / 2)
	}
	switch {
	case pass != nil && failed != nil:
		t := (logLoss(plan.Target) - logLoss(pass.Loss)) /
			(logLoss(failed.Loss) - logLoss(pass.Loss))
		x := math.Round(pass.X + clamp(t, 0, 1)*(failed.X-pass.X))
		return clamp(x, pass.X+1, failed.X-1)
	case pass != nil:
		return clamp(plan.towardGoal(trials, pass), pass.X+1, plan.Highest)
	}
	return clamp(plan.descend(trials), plan.Lowest, lowestTrial(trials).X-1)
}

// sizePerCRF is how much smaller an encode gets for each CRF up when no
// two trials say (about 8%: the trials of docs/encode-tuning-report.md).
const sizePerCRF = 0.08

// towardGoal is where to try next from the passing trial: up by the CRFs
// the goal still needs at the size slope of the trials (the log of their
// estimates), and without a goal by what the loss leaves (climb). Never
// more than climbMax at once.
func (plan loop) towardGoal(trials []Trial, pass *Trial) float64 {
	const climbMax = 6
	if plan.Goal <= 0 || pass.Estimate <= 0 {
		return plan.climb(trials, pass)
	}
	slope := sizePerCRF
	var passes []Trial
	for _, t := range trials {
		if t.Loss <= plan.Target && t.Estimate > 0 {
			passes = append(passes, t)
		}
	}
	sort.Slice(passes, func(i, j int) bool { return passes[i].X > passes[j].X })
	if len(passes) >= 2 && passes[0].X != passes[1].X {
		measured := (math.Log(float64(passes[1].Estimate)) - math.Log(float64(passes[0].Estimate))) /
			(passes[0].X - passes[1].X)
		if measured > 0.01 {
			slope = measured
		}
	}
	need := math.Log(float64(pass.Estimate)/float64(plan.Goal)) / slope
	return pass.X + clamp(math.Ceil(need), 1, climbMax)
}

// lowestTrial is the trial with the lowest x: the loop's lower end.
func lowestTrial(trials []Trial) Trial {
	lowest := trials[0]
	for _, t := range trials {
		if t.X < lowest.X {
			lowest = t
		}
	}
	return lowest
}

// climb is how far above the passing trial to try while everything
// passes: where the slope of the log loss through the two highest passing
// trials reaches the target, three quarters of the way (a step that
// overshoots costs an encode), at most climbMax at once, and without a
// slope a step by how far the loss is below the target.
func (plan loop) climb(trials []Trial, pass *Trial) float64 {
	const climbMax = 6
	var passes []Trial
	for _, t := range trials {
		if t.Loss <= plan.Target {
			passes = append(passes, t)
		}
	}
	sort.Slice(passes, func(i, j int) bool { return passes[i].X > passes[j].X })
	if len(passes) >= 2 {
		slope := (logLoss(passes[0].Loss) - logLoss(passes[1].Loss)) / (passes[0].X - passes[1].X)
		if slope > 0 {
			reach := (logLoss(plan.Target) - logLoss(pass.Loss)) / slope
			return pass.X + math.Min(math.Max(math.Round(0.75*reach), 1), climbMax)
		}
	}
	if pass.Loss < plan.Target/4 {
		return pass.X + climbMax
	}
	return pass.X + 3
}

// descend is where to try next while nothing passes: down by the slope of
// the log loss of the two lowest failing trials, at least 2 and at most 6.
func (plan loop) descend(trials []Trial) float64 {
	lowest := lowestTrial(trials)
	var others []Trial
	for _, t := range trials {
		if t.X > lowest.X {
			others = append(others, t)
		}
	}
	step := 2.0
	if len(others) > 0 {
		sort.Slice(others, func(i, j int) bool { return others[i].X < others[j].X })
		if slope := (logLoss(others[0].Loss) - logLoss(lowest.Loss)) / (others[0].X - lowest.X); slope > 0 {
			step = math.Min(math.Max(math.Round((logLoss(lowest.Loss)-logLoss(plan.Target))/slope), 2), 6)
		}
	}
	return lowest.X - step
}

func logLoss(loss float64) float64 { return math.Log(math.Max(loss, 1e-4)) }

func clamp(v, lo, hi float64) float64 { return math.Max(lo, math.Min(v, hi)) }

// trialLine is one trial in the report.
func trialLine(t Trial, target float64) string {
	verdict := "fails"
	if t.Loss <= target {
		verdict = "passes"
	}
	size := ""
	if t.Size > 0 {
		size = fmt.Sprintf(", %.1f MB", float64(t.Size)/1e6)
	}
	return fmt.Sprintf("CRF %g loses %.1f%%%s (%s)", t.X, 100*t.Loss, size, verdict)
}

// trialsText lists the trials for the report.
func trialsText(trials []Trial, target float64) string {
	lines := make([]string, len(trials))
	for i, t := range trials {
		lines[i] = trialLine(t, target)
	}
	return strings.Join(lines, "; ")
}
