package profile

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The running side of phase 3 (#126): encode a group's clips at a series of
// CRFs, score them, and screen encoder settings one at a time. The encoder
// and the scorer are passed in, so the heavy runs (ColorVideoVDP, a whole
// sweep) can happen on another machine and tests use fakes.

// EncodeParams are one encode's settings.
type EncodeParams struct {
	CRF    float64
	Preset int
	// Extra are further SVT-AV1 parameters by their option name without the
	// dashes ("tune", "enable-tf"), as in -svtav1-params.
	Extra map[string]string
}

// EncoderSetup is the SVT-AV1 preset and settings an encode uses.
type EncoderSetup struct {
	Preset int               `json:"preset"`
	Extra  map[string]string `json:"extra,omitempty"`
}

// DefaultEncoderExtra are the SVT-AV1 settings (besides the preset and CRF)
// of the sweeps and the final encode. From the screening and the matched-
// quality comparison on the 12-group Home Alone 2 subset (#123): tune 0
// (VQ), temporal filtering 2 and quantisation matrices at qm-min 4 need
// about 8% fewer bytes than the defaults for the same scores, 10 of 12
// groups better, no visible difference at equal size, same encode time.
var DefaultEncoderExtra = map[string]string{"tune": "0", "enable-tf": "2", "enable-qm": "1", "qm-min": "4"}

// EncodeResult is what one encode cost.
type EncodeResult struct {
	Bytes   int64
	Wall    time.Duration
	Seconds float64 // the clip's footage length
}

// EncodeFunc encodes clip to out.
type EncodeFunc func(ctx context.Context, clip string, p EncodeParams, out string) (EncodeResult, error)

// ScoreFunc scores dist against ref: metric name to value, the names of
// Metric (cvvdp, vmaf_mean, vmaf_low, cambi, xpsnr, detail_loss, softness).
type ScoreFunc func(ctx context.Context, ref, dist string) (map[string]float64, error)

// SVTEncode encodes with ffmpeg's libsvtav1 (the SVT-AV1 inside ffmpeg
// takes the same parameter names as SvtAv1EncApp), 10 bit, and times it.
func SVTEncode(ctx context.Context, clip string, p EncodeParams, out string) (EncodeResult, error) {
	keys := make([]string, 0, len(p.Extra))
	for k := range p.Extra {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var params []string
	for _, k := range keys {
		params = append(params, k+"="+p.Extra[k])
	}
	args := []string{"-nostdin", "-v", "error", "-y", "-i", clip, "-map", "0:v:0", "-an", "-sn", "-dn",
		"-pix_fmt", "yuv420p10le", "-c:v", "libsvtav1", "-crf", g(p.CRF), "-preset", fmt.Sprint(p.Preset)}
	if len(params) > 0 {
		args = append(args, "-svtav1-params", strings.Join(params, ":"))
	}
	args = append(args, out)
	start := time.Now()
	if b, err := run(ctx, encodeTimeout, "ffmpeg", args...); err != nil {
		return EncodeResult{}, fmt.Errorf("encode %s: %w: %s", clip, err, b)
	}
	wall := time.Since(start)
	st, err := os.Stat(out)
	if err != nil {
		return EncodeResult{}, err
	}
	a, err := probe(ctx, clip)
	if err != nil {
		return EncodeResult{}, err
	}
	return EncodeResult{Bytes: st.Size(), Wall: wall, Seconds: a.Duration}, nil
}

const encodeTimeout = 2 * time.Hour

// SweepRunner runs a group's sweep.
type SweepRunner struct {
	Encode  EncodeFunc // nil: SVTEncode
	Score   ScoreFunc
	WorkDir string
}

// run encodes every clip at p and averages: bytes and wall time per second
// of footage, scores weighted by footage.
func (r SweepRunner) one(ctx context.Context, clips []string, p EncodeParams) (SweepPoint, error) {
	enc := r.Encode
	if enc == nil {
		enc = SVTEncode
	}
	if err := os.MkdirAll(r.WorkDir, 0o755); err != nil {
		return SweepPoint{}, err
	}
	pt := SweepPoint{CRF: p.CRF, Scores: map[string]float64{}}
	var secs float64
	for i, clip := range clips {
		out := filepath.Join(r.WorkDir, fmt.Sprintf("enc-%d.mkv", i))
		res, err := enc(ctx, clip, p, out)
		if err != nil {
			return pt, err
		}
		scores, err := r.Score(ctx, clip, out)
		os.Remove(out)
		if err != nil {
			return pt, fmt.Errorf("score %s: %w", clip, err)
		}
		secs += res.Seconds
		pt.BytesPerSecond += float64(res.Bytes)
		pt.Seconds += res.Wall.Seconds()
		for k, v := range scores {
			pt.Scores[k] += v * res.Seconds
		}
	}
	if secs <= 0 {
		return pt, fmt.Errorf("the clips have no footage")
	}
	pt.BytesPerSecond /= secs
	pt.Seconds /= secs
	for k := range pt.Scores {
		pt.Scores[k] /= secs
	}
	return pt, nil
}

// Sweep encodes the group's clips (the clips of its scenes, denoised) at
// each CRF with base's other settings; the scores are against those clips.
// Coarse first: the caller passes the CRFs (for example 18 to 42 in steps
// of 4), then single steps around the knee, and merges the points.
func (r SweepRunner) Sweep(ctx context.Context, group int, clips []string, base EncodeParams, crfs []float64) (GroupSweep, error) {
	sw := GroupSweep{Group: group}
	for _, crf := range crfs {
		p := base
		p.CRF = crf
		pt, err := r.one(ctx, clips, p)
		if err != nil {
			return sw, err
		}
		sw.Points = append(sw.Points, pt)
	}
	return sw, nil
}

// ScreenParam is a setting to try, one value at a time, against the default.
type ScreenParam struct {
	Name   string
	Values []string
	// With are settings set along with each value, for a parameter that does
	// nothing alone (variance-octile needs enable-variance-boost=1).
	With map[string]string
}

// ScreenResult is one tried value against the default encode.
type ScreenResult struct {
	Name, Value string
	SizeRatio   float64 // its size over the default's
	TimeRatio   float64
	// Err is why the value could not be tried (the encoder refused it); the
	// other fields are then 0 and the next value goes on.
	Err string `json:",omitempty"`
	// Gain is the effect in ln-size units: the size saved plus the quality
	// change expressed as the size the default's own curve would trade for it
	// (positive: the value is more efficient than the default). Weighted
	// over the metrics that have a fit.
	Gain float64
}

// Screen encodes the clips with each value of each parameter at base's
// CRF, one change at a time, and ranks them by Gain. sweep is the default's
// CRF sweep of the same clips: its curves convert a score change into the
// size it is worth.
func (r SweepRunner) Screen(ctx context.Context, clips []string, base EncodeParams, params []ScreenParam,
	sweep GroupSweep, metrics []Metric) ([]ScreenResult, error) {
	ref, err := r.one(ctx, clips, base)
	if err != nil {
		return nil, err
	}
	x0 := math.Log(ref.BytesPerSecond)
	var results []ScreenResult
	for _, sp := range params {
		for _, v := range sp.Values {
			p := base
			p.Extra = map[string]string{}
			for k, val := range base.Extra {
				p.Extra[k] = val
			}
			for k, val := range sp.With {
				p.Extra[k] = val
			}
			if sp.Name == "preset" { // the encoder preset is not an -svtav1-params option
				if n, err := strconv.Atoi(v); err == nil {
					p.Preset = n
				}
			} else {
				p.Extra[sp.Name] = v
			}
			pt, err := r.one(ctx, clips, p)
			if err != nil {
				if ctx.Err() != nil {
					return results, fmt.Errorf("%s=%s: %w", sp.Name, v, err)
				}
				msg := err.Error()
				if len(msg) > 300 {
					msg = msg[len(msg)-300:]
				}
				results = append(results, ScreenResult{Name: sp.Name, Value: v, Err: msg})
				continue
			}
			res := ScreenResult{Name: sp.Name, Value: v, SizeRatio: pt.BytesPerSecond / ref.BytesPerSecond,
				TimeRatio: pt.Seconds / math.Max(ref.Seconds, 1e-9)}
			var sum, weight float64
			for _, m := range metrics {
				k, err := fitCurve(sweep.Points, m)
				if err != nil {
					continue
				}
				slope := k.slope(x0)
				if slope <= 1e-9 {
					continue
				}
				dg := k.flip * (pt.Scores[m.Name] - ref.Scores[m.Name])
				sum += m.Weight * (-(math.Log(pt.BytesPerSecond) - x0) + dg/slope)
				weight += m.Weight
			}
			if weight > 0 {
				res.Gain = sum / weight
			}
			results = append(results, res)
		}
	}
	sort.Slice(results, func(i, j int) bool { return results[i].Gain > results[j].Gain })
	return results, nil
}

// VMAFScore scores with libvmaf through ffmpeg (needs one built with it;
// the setup check says so): VMAF mean and 1% low, and CAMBI of the encode.
// The other metrics (ColorVideoVDP, detail, XPSNR, softness) have their own
// scorers; Merge combines scorers.
func VMAFScore(ctx context.Context, ref, dist string) (map[string]float64, error) {
	fm, err := libvmafFrames(ctx, ref, dist)
	if err != nil {
		return nil, err
	}
	mean, low := meanAndLow(fm.vmaf)
	return map[string]float64{"vmaf_mean": mean, "vmaf_low": low, "cambi": fm.cambi}, nil
}

// MergeScores makes one ScoreFunc of several; a name two give is taken from
// the later one.
func MergeScores(fns ...ScoreFunc) ScoreFunc {
	return func(ctx context.Context, ref, dist string) (map[string]float64, error) {
		all := map[string]float64{}
		for _, fn := range fns {
			m, err := fn(ctx, ref, dist)
			if err != nil {
				return nil, err
			}
			for k, v := range m {
				all[k] = v
			}
		}
		return all, nil
	}
}

type skipCVVDPKey struct{}

// skipCVVDP marks a score call that leaves ColorVideoVDP out.
func skipCVVDP(ctx context.Context) context.Context {
	return context.WithValue(ctx, skipCVVDPKey{}, true)
}

func cvvdpSkipped(ctx context.Context) bool { return ctx.Value(skipCVVDPKey{}) != nil }

// sweepWithFewCVVDP is Sweep with ColorVideoVDP at the first, middle and last
// CRF only. It costs many times all the other metrics together, and its curve
// is a parabola, which three points give: replayed on Home Alone 2's 171
// groups, the balanced and saver plans came out the same in every group and
// the quality plan within one CRF step (#131).
func (r SweepRunner) sweepWithFewCVVDP(ctx context.Context, group int, clips []string, base EncodeParams, crfs []float64) (GroupSweep, error) {
	sw := GroupSweep{Group: group}
	for i, crf := range crfs {
		c := ctx
		if i != 0 && i != (len(crfs)-1)/2 && i != len(crfs)-1 {
			c = skipCVVDP(ctx)
		}
		one, err := r.Sweep(c, group, clips, base, []float64{crf})
		if err != nil {
			return sw, err
		}
		sw.Points = append(sw.Points, one.Points...)
	}
	return sw, nil
}

// AdaptiveSweep is Sweep in two rounds: the coarse CRFs first, then single
// steps around the CRF each preset picked from them (the knee and the points
// either side of it), so no preset sits on the sweep's last point just for
// lack of data. Points already measured are not encoded again. ColorVideoVDP
// is scored at three of the coarse CRFs only (sweepWithFewCVVDP).
func (r SweepRunner) AdaptiveSweep(ctx context.Context, group int, clips []string, base EncodeParams,
	coarse []float64, metrics []Metric, minCRF, maxCRF float64) (GroupSweep, error) {
	sw, err := r.sweepWithFewCVVDP(ctx, group, clips, base, coarse)
	if err != nil {
		return sw, err
	}
	have := map[float64]bool{}
	for _, p := range sw.Points {
		have[p.CRF] = true
	}
	var extra []float64
	for _, ps := range PresetSlope {
		c, err := ChooseCRF(sw, metrics, ps.Slope, int(minCRF))
		if err != nil {
			continue // no metric fits: the plan says so later
		}
		for d := -1.0; d <= 1; d++ {
			x := float64(c.CRF) + d
			if x >= minCRF && x <= maxCRF && !have[x] {
				have[x] = true
				extra = append(extra, x)
			}
		}
	}
	more, err := r.Sweep(skipCVVDP(ctx), group, clips, base, extra)
	if err != nil {
		return sw, err
	}
	sw.Points = append(sw.Points, more.Points...)
	sort.Slice(sw.Points, func(i, j int) bool { return sw.Points[i].CRF < sw.Points[j].CRF })
	return sw, nil
}
