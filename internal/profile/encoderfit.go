package profile

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Phase 3 of the encoder tuning (#121, #126): from a CRF sweep per group
// of scenes (encodes of the denoised clips, scored against those clips),
// find each metric's knee on its size-versus-score line, combine the knees
// by weight into one CRF, hold it to loose floors, make three presets,
// keep adjacent scenes close and estimate the whole film's size and time.
// This file is the arithmetic only; running the encodes and the metrics
// is the caller's (see Screen for the harness).

// Metric is one score the sweep records.
type Metric struct {
	Name string
	// Weight sets its pull on the combined CRF: ColorVideoVDP and detail
	// highest, VMAF mean, 1% low and banding medium, XPSNR and softness
	// lowest (owner, #121).
	Weight float64
	// LowerBetter marks scores that fall as quality rises (banding, softness,
	// detail loss); the fit works on the score's goodness (its negative).
	LowerBetter bool
	// Floor is a loose safety limit, never traded for size: a score below it
	// (above it for LowerBetter) lifts the CRF down. HasFloor false: none.
	Floor    float64
	HasFloor bool
}

// DefaultMetrics are the planned metrics with their weights. The floors are
// loosened by eye on the 12 subset groups (#123): the earlier 9 / 93 / 85 / 38
// lifted the CRF by up to 10 steps on dark or grainy scenes where the eye saw
// no change (g120, g115, g57) at twice the size. They catch a sweep that went
// badly wrong; they cannot tell smoothing the eye sees on clean faces from
// what it does not, so the quality preset, not these, guards near-lossless.
var DefaultMetrics = []Metric{
	{Name: "cvvdp", Weight: 3, Floor: 8.5, HasFloor: true},
	{Name: "detail_loss", Weight: 3, LowerBetter: true, Floor: 0.08, HasFloor: true},
	{Name: "vmaf_mean", Weight: 2, Floor: 91, HasFloor: true},
	{Name: "vmaf_low", Weight: 2, Floor: 80, HasFloor: true},
	{Name: "cambi", Weight: 2, LowerBetter: true, Floor: 4, HasFloor: true},
	{Name: "xpsnr", Weight: 1, Floor: 36, HasFloor: true},
	{Name: "softness", Weight: 1, LowerBetter: true},
}

// FloorsFrom is DefaultMetrics with the floors of "name=value,..." replaced
// (a metric named that has no floor gets one), for trying floors on saved
// sweeps.
func FloorsFrom(spec string) ([]Metric, error) {
	out := append([]Metric(nil), DefaultMetrics...)
	for _, kv := range strings.Split(spec, ",") {
		name, val, ok := strings.Cut(strings.TrimSpace(kv), "=")
		v, err := strconv.ParseFloat(val, 64)
		if !ok || err != nil {
			return nil, fmt.Errorf("floor %q: want name=value", kv)
		}
		found := false
		for i := range out {
			if out[i].Name == name {
				out[i].Floor, out[i].HasFloor, found = v, true, true
			}
		}
		if !found {
			return nil, fmt.Errorf("floor %q: no metric %q", kv, name)
		}
	}
	return out, nil
}

// SweepPoint is one encode of a group's clips at one CRF.
type SweepPoint struct {
	CRF float64
	// BytesPerSecond is the encoded size per second of footage; Seconds the
	// encoder's wall time per second of footage.
	BytesPerSecond float64
	Seconds        float64
	Scores         map[string]float64
}

// GroupSweep is the sweep of one group.
type GroupSweep struct {
	Group  int
	Points []SweepPoint
}

// DefaultMaxCRF: on the 12 and 25 subset groups of Home Alone 2, CRF 30 was
// already visible on three clean face close-ups and 36 slight on nine more
// (by eye, #123). With the loosened floors the balanced plan's median CRF is
// 27 (max 33): the cap 28 costs 3% of the size, 30 costs 1%. PROVISIONAL: the
// owner decides at the end (#95).
var DefaultMaxCRF = map[string]int{"balanced": 28, "saver": 32}

// PresetSlope are the three presets: the point on each metric's line where
// its slope (goodness gained per byte) is this factor of the slope at the
// knee. Below 1 spends more bytes (quality), above 1 stops sooner (saver). PROVISIONAL: the "slope rule for stricter" is deferred (#123).
var PresetSlope = []struct {
	Name  string
	Slope float64
}{{"quality", 0.5}, {"balanced", 1}, {"saver", 2}}

// metricCurve is a metric's fitted line: goodness g(x) = a + b x + c x^2 with
// x = ln(bytes per second).
type metricCurve struct {
	a, b, c float64
	lo, hi  float64         // x range of the points
	crfAtX  []StrengthPoint // {Setting: x, Share: crf} sorted by x, for inversion
	flip    float64         // +1 higher is better, -1 lower is better
}

func (k metricCurve) g(x float64) float64     { return k.a + k.b*x + k.c*x*x }
func (k metricCurve) slope(x float64) float64 { return k.b + 2*k.c*x }

// fitCurve fits goodness against ln(size) by least squares: a parabola
// from three points up, a line from two.
func fitCurve(points []SweepPoint, m Metric) (metricCurve, error) {
	k := metricCurve{flip: 1}
	if m.LowerBetter {
		k.flip = -1
	}
	var xs, ys []float64
	for _, p := range points {
		v, ok := p.Scores[m.Name]
		if !ok || p.BytesPerSecond <= 0 {
			continue
		}
		xs = append(xs, math.Log(p.BytesPerSecond))
		ys = append(ys, k.flip*v)
		k.crfAtX = append(k.crfAtX, StrengthPoint{Setting: math.Log(p.BytesPerSecond), Share: p.CRF})
	}
	if len(xs) < 2 {
		return k, fmt.Errorf("%s: %d sweep points, at least 2 needed", m.Name, len(xs))
	}
	sort.Slice(k.crfAtX, func(i, j int) bool { return k.crfAtX[i].Setting < k.crfAtX[j].Setting })
	k.lo, k.hi = math.Inf(1), math.Inf(-1)
	for _, x := range xs {
		k.lo, k.hi = math.Min(k.lo, x), math.Max(k.hi, x)
	}
	if k.hi-k.lo < 1e-9 {
		return k, fmt.Errorf("%s: every sweep point has the same size", m.Name)
	}
	// centre x for a well-conditioned normal equation
	mid := (k.lo + k.hi) / 2
	n := float64(len(xs))
	var sx, sx2, sx3, sx4, sy, sxy, sx2y float64
	for i, x := range xs {
		x -= mid
		sx += x
		sx2 += x * x
		sx3 += x * x * x
		sx4 += x * x * x * x
		sy += ys[i]
		sxy += x * ys[i]
		sx2y += x * x * ys[i]
	}
	if len(xs) >= 3 {
		a, b, c, ok := solve3(n, sx, sx2, sx3, sx4, sy, sxy, sx2y)
		if ok {
			// back to uncentred x: a + b(x-mid) + c(x-mid)^2
			k.c = c
			k.b = b - 2*c*mid
			k.a = a - b*mid + c*mid*mid
			return k, nil
		}
	}
	den := n*sx2 - sx*sx
	b := (n*sxy - sx*sy) / den
	a := (sy - b*sx) / n
	k.b, k.a = b, a-b*mid
	return k, nil
}

// solve3 solves the 3x3 normal equation of a parabola fit.
func solve3(n, sx, sx2, sx3, sx4, sy, sxy, sx2y float64) (a, b, c float64, ok bool) {
	m := [3][4]float64{{n, sx, sx2, sy}, {sx, sx2, sx3, sxy}, {sx2, sx3, sx4, sx2y}}
	for i := 0; i < 3; i++ {
		p := i
		for r := i + 1; r < 3; r++ {
			if math.Abs(m[r][i]) > math.Abs(m[p][i]) {
				p = r
			}
		}
		if math.Abs(m[p][i]) < 1e-12 {
			return 0, 0, 0, false
		}
		m[i], m[p] = m[p], m[i]
		for r := 0; r < 3; r++ {
			if r != i {
				f := m[r][i] / m[i][i]
				for cc := i; cc < 4; cc++ {
					m[r][cc] -= f * m[i][cc]
				}
			}
		}
	}
	return m[0][3] / m[0][0], m[1][3] / m[1][1], m[2][3] / m[2][2], true
}

const curveGrid = 200

// perByte is the goodness gained per byte per second at x: the slope per
// ln(size) divided by the size. Goodness against ln(size) is close to a
// straight line on real sweeps (no bend to find), but against size itself
// it is the familiar curve of falling returns, which has a knee.
func (k metricCurve) perByte(x float64) float64 { return k.slope(x) / math.Exp(x) }

// knee is the x on the fitted line farthest above the chord between its
// ends, with size (not ln size) and goodness both scaled to 0..1: the point
// of greatest bend of the falling-returns curve.
func (k metricCurve) knee() float64 {
	g0, g1 := k.g(k.lo), k.g(k.hi)
	span := g1 - g0
	b0, b1 := math.Exp(k.lo), math.Exp(k.hi)
	if math.Abs(span) < 1e-12 || b1-b0 < 1e-12 {
		return k.lo
	}
	best, bestX := math.Inf(-1), k.lo
	for i := 0; i <= curveGrid; i++ {
		x := k.lo + float64(i)/curveGrid*(k.hi-k.lo)
		t := (math.Exp(x) - b0) / (b1 - b0)
		if d := (k.g(x)-g0)/span - t; d > best {
			best, bestX = d, x
		}
	}
	return bestX
}

// atSlope is the x where the goodness gained per byte falls to factor times
// its value at the knee (the nearest grid point; the ends hold when it never
// gets there). A factor of 2 sits where a byte buys twice what it does at
// the knee, so less size than the knee; 0.5 spends more.
func (k metricCurve) atSlope(factor float64) float64 {
	target := factor * k.perByte(k.knee())
	best, bestX := math.Inf(1), k.lo
	for i := 0; i <= curveGrid; i++ {
		x := k.lo + float64(i)/curveGrid*(k.hi-k.lo)
		if d := math.Abs(k.perByte(x) - target); d < best {
			best, bestX = d, x
		}
	}
	return bestX
}

// crf is the CRF at x by straight lines between the sweep's points.
func (k metricCurve) crf(x float64) float64 {
	return interp(k.crfAtX, x, func(p StrengthPoint) (float64, float64) { return p.Setting, p.Share })
}

// xOfCRF is the x at a CRF (a bigger CRF is a smaller encode).
func (k metricCurve) xOfCRF(crf float64) float64 {
	pts := append([]StrengthPoint(nil), k.crfAtX...)
	sort.Slice(pts, func(i, j int) bool { return pts[i].Share < pts[j].Share })
	return interp(pts, crf, func(p StrengthPoint) (float64, float64) { return p.Share, p.Setting })
}

// GroupChoice is the CRF a group gets at one preset.
type GroupChoice struct {
	Group   int
	CRF     int
	PerCRF  map[string]float64 // each metric's own CRF before the combination
	Lifted  int                // CRF steps taken off by the floors
	Reasons []string
}

// ChooseCRF combines each metric's point at the preset's slope factor into
// one CRF by weight, then lowers it a step at a time while a floor is
// broken. It never goes below minCRF or the sweep's lowest CRF: nothing was
// measured there, so the fit cannot say that a lower CRF scores better.
func ChooseCRF(sweep GroupSweep, metrics []Metric, slope float64, minCRF int) (GroupChoice, error) {
	choice := GroupChoice{Group: sweep.Group, PerCRF: map[string]float64{}}
	curves := map[string]metricCurve{}
	var sum, weight float64
	for _, m := range metrics {
		k, err := fitCurve(sweep.Points, m)
		if err != nil {
			choice.Reasons = append(choice.Reasons, "metric left out: "+err.Error())
			continue
		}
		curves[m.Name] = k
		c := k.crf(k.atSlope(slope))
		choice.PerCRF[m.Name] = c
		sum += m.Weight * c
		weight += m.Weight
	}
	if weight == 0 {
		return choice, fmt.Errorf("group %d: no metric could be fitted", sweep.Group)
	}
	crf := int(math.Round(sum / weight))
	// A floor the sweep's best point (lowest CRF) does not meet cannot be met
	// by a lower CRF either: the metric is wrong for this content (CAMBI on
	// black credits, 4 even at CRF 18). It is left out for the group, and
	// the plan says so, instead of sending the CRF to the bottom.
	unreachable := map[string]bool{}
	if len(sweep.Points) > 0 {
		best := sweep.Points[0]
		for _, p := range sweep.Points {
			if p.CRF < best.CRF {
				best = p
			}
		}
		minCRF = max(minCRF, int(math.Ceil(best.CRF)))
		for _, m := range metrics {
			v, ok := best.Scores[m.Name]
			if _, fitted := curves[m.Name]; !ok || !fitted || !m.HasFloor {
				continue
			}
			if (!m.LowerBetter && v < m.Floor) || (m.LowerBetter && v > m.Floor) {
				unreachable[m.Name] = true
				choice.Reasons = append(choice.Reasons, fmt.Sprintf("%s floor %.3g left out: %.3g even at CRF %g", m.Name, m.Floor, v, best.CRF))
			}
		}
	}
	broken := func(crf int) (name, why string) {
		for _, m := range metrics {
			k, ok := curves[m.Name]
			if !ok || !m.HasFloor || unreachable[m.Name] {
				continue
			}
			score := k.flip * k.g(k.xOfCRF(float64(crf)))
			if (!m.LowerBetter && score < m.Floor) || (m.LowerBetter && score > m.Floor) {
				return m.Name, fmt.Sprintf("%s %.3g against its floor %.3g", m.Name, score, m.Floor)
			}
		}
		return "", ""
	}
	// The best point can meet a floor that the fitted line misses at every
	// CRF (Moneyball: VMAF 91.04 measured at CRF 18, 90.8 on the line, #139).
	// Such a floor is left out too, and the CRF is lifted again without it.
	free, before := crf, len(choice.Reasons)
	for {
		name, why := broken(crf)
		if name == "" {
			break
		}
		if crf > minCRF {
			choice.Reasons = append(choice.Reasons, fmt.Sprintf("CRF %d lifted: %s", crf, why))
			crf--
			continue
		}
		unreachable[name] = true
		choice.Reasons = append(choice.Reasons[:before], fmt.Sprintf("floor left out: %s even at CRF %d", why, crf))
		before++
		crf = free
	}
	choice.Lifted = free - crf
	choice.CRF = crf
	return choice, nil
}

// ClampSteps keeps the CRFs of neighbouring scenes within step of each
// other, only ever lowering a CRF (so a clamp never costs quality): one
// pass forward and one backward. step 0 leaves them alone. It returns how
// many scenes it changed.
func ClampSteps(crf []int, step int) int {
	if step <= 0 {
		return 0
	}
	before := append([]int(nil), crf...)
	for i := 1; i < len(crf); i++ {
		crf[i] = min(crf[i], crf[i-1]+step)
	}
	for i := len(crf) - 2; i >= 0; i-- {
		crf[i] = min(crf[i], crf[i+1]+step)
	}
	changed := 0
	for i := range crf {
		if crf[i] != before[i] {
			changed++
		}
	}
	return changed
}

// SceneSetting is what a preset gives one scene.
type SceneSetting struct {
	Scene, Group int
	CRF          int
	Seconds      float64
}

// PresetPlan is one preset for the whole film.
type PresetPlan struct {
	Name         string
	Scenes       []SceneSetting
	EstBytes     float64
	EstTime      time.Duration
	Clamped      int
	Warning      string // set when EstTime is over the ideal
	GroupReasons []string
}

// PlanOptions are the settings of PlanPresets.
type PlanOptions struct {
	Metrics []Metric // nil: DefaultMetrics
	MinCRF  int      // never below the group's lowest swept CRF, which is the default
	// MaxCRF caps the CRF per preset name (nil: DefaultMaxCRF; an empty map
	// caps nothing). No metric tells the smoothing the eye sees on clean
	// faces from what it does not (#123), so the cap is a plain guard.
	MaxCRF map[string]int
	// MaxStep is the most the CRFs of adjacent scenes may differ; 0 leaves
	// them alone. PROVISIONAL: the adjacency test is deferred (#123).
	MaxStep int
	// Ideal is the film time the user would like to stay under (default 6 h):
	// an ideal that earns a warning, not a limit.
	Ideal time.Duration
}

// PlanPresets makes the quality, balanced and saver plans for scenes (in
// film order; each Scene's Group indexes sweeps by GroupSweep.Group).
func PlanPresets(scenes []PassScene, sweeps []GroupSweep, opt PlanOptions) ([]PresetPlan, error) {
	if opt.Metrics == nil {
		opt.Metrics = DefaultMetrics
	}
	if opt.MaxCRF == nil {
		opt.MaxCRF = DefaultMaxCRF
	}
	if opt.Ideal == 0 {
		opt.Ideal = 6 * time.Hour
	}
	byGroup := map[int]GroupSweep{}
	for _, s := range sweeps {
		byGroup[s.Group] = s
	}
	// each preset's choice per group; a preset never takes a higher CRF than
	// the next, more saving one (a cap on balanced must not leave quality above it)
	chosen := make([]map[int]GroupChoice, len(PresetSlope))
	for pi, ps := range PresetSlope {
		chosen[pi] = map[int]GroupChoice{}
		for _, sc := range scenes {
			if _, done := chosen[pi][sc.Group]; done {
				continue
			}
			sw, ok := byGroup[sc.Group]
			if !ok {
				return nil, fmt.Errorf("group %d has no sweep", sc.Group)
			}
			c, err := ChooseCRF(sw, opt.Metrics, ps.Slope, opt.MinCRF)
			if err != nil {
				return nil, err
			}
			if m := opt.MaxCRF[ps.Name]; m > 0 && c.CRF > m {
				c.Reasons = append(c.Reasons, fmt.Sprintf("CRF %d capped at %d", c.CRF, m))
				c.CRF = m
			}
			chosen[pi][sc.Group] = c
		}
	}
	for pi := len(PresetSlope) - 2; pi >= 0; pi-- {
		for g, c := range chosen[pi] {
			if next := chosen[pi+1][g]; c.CRF > next.CRF {
				c.Reasons = append(c.Reasons, fmt.Sprintf("CRF %d lowered to %d, the %s preset's", c.CRF, next.CRF, PresetSlope[pi+1].Name))
				c.CRF = next.CRF
				chosen[pi][g] = c
			}
		}
	}
	var plans []PresetPlan
	for pi, ps := range PresetSlope {
		plan := PresetPlan{Name: ps.Name}
		choices := chosen[pi]
		seen := map[int]bool{}
		for _, sc := range scenes {
			if seen[sc.Group] {
				continue
			}
			seen[sc.Group] = true
			for _, r := range choices[sc.Group].Reasons {
				plan.GroupReasons = append(plan.GroupReasons, fmt.Sprintf("group %d: %s", sc.Group, r))
			}
		}
		crfs := make([]int, len(scenes))
		for i, sc := range scenes {
			crfs[i] = choices[sc.Group].CRF
		}
		plan.Clamped = ClampSteps(crfs, opt.MaxStep)
		var seconds float64
		for i, sc := range scenes {
			dur := sc.End - sc.Start
			plan.Scenes = append(plan.Scenes, SceneSetting{Scene: sc.ID, Group: sc.Group, CRF: crfs[i], Seconds: dur})
			bps, secs := byGroupAt(byGroup[sc.Group], float64(crfs[i]))
			plan.EstBytes += bps * dur
			seconds += secs * dur
		}
		plan.EstTime = time.Duration(seconds * float64(time.Second))
		if plan.EstTime > opt.Ideal {
			plan.Warning = fmt.Sprintf("estimated %s is over the ideal %s", hoursMinutes(plan.EstTime), hoursMinutes(opt.Ideal))
		}
		plans = append(plans, plan)
	}
	return plans, nil
}

// byGroupAt is the bytes and encoder seconds per second of footage at a CRF,
// from the sweep (size on a log scale, time straight).
func byGroupAt(sw GroupSweep, crf float64) (bytesPerSec, secsPerSec float64) {
	var size, tm StrengthMap
	for _, p := range sw.Points {
		size = append(size, StrengthPoint{Setting: p.CRF, Share: math.Log(math.Max(p.BytesPerSecond, 1e-9))})
		tm = append(tm, StrengthPoint{Setting: p.CRF, Share: p.Seconds})
	}
	sort.Slice(size, func(i, j int) bool { return size[i].Setting < size[j].Setting })
	sort.Slice(tm, func(i, j int) bool { return tm[i].Setting < tm[j].Setting })
	return math.Exp(size.Share(crf)), tm.Share(crf)
}
