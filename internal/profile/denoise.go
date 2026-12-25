package profile

import (
	"bufio"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Phase 2 of the encoder tuning (#121, #125): per group of scenes, the
// strongest denoise that keeps the detail. Strength is the share of the
// noise removed (0 nothing, 100 all), measured against the flow-aligned
// reference of the clip (denoise_measure.py); each denoiser's own setting
// is mapped onto that scale by measurement (StrengthMap).

//go:embed denoise_measure.py
var denoiseMeasureScript []byte

// NoiseDetail is what the measure reports for one clip: the noise and the
// consistent detail per pixel (units of the 8-bit fine band, so only
// ratios between clips of one film mean anything), and the share of
// pixels the flow mask kept.
type NoiseDetail struct {
	Noise, Detail, Coverage float64
	// Ghost is how far the frames were pulled toward their unaligned
	// neighbours: trails and doubled edges from temporal denoising
	// (0: none; see ghost() in denoise_measure.py). 0 for the reference.
	Ghost float64
}

// NoiseMeter measures a reference clip and variants of it against that
// clip's optical flow.
type NoiseMeter interface {
	Measure(ctx context.Context, ref string, tests []string) (refM NoiseDetail, out []NoiseDetail, err error)
}

// MeterSession measures variants of one reference clip, whose flow was
// computed once. Ref is the reference's own measure.
type MeterSession struct {
	Ref   NoiseDetail
	Test  func(ctx context.Context, path string) (NoiseDetail, error)
	Close func()
}

// SessionMeter is a NoiseMeter that can keep a reference's flow between
// variants (the flow was most of a variant's measuring time, #123).
type SessionMeter interface {
	Open(ctx context.Context, ref string) (MeterSession, error)
}

// openMeter opens a session on the meter: its own when it has one, else one
// that measures the reference again with every call.
func openMeter(ctx context.Context, m NoiseMeter, ref string) (MeterSession, error) {
	if sm, ok := m.(SessionMeter); ok {
		return sm.Open(ctx, ref)
	}
	r, _, err := m.Measure(ctx, ref, nil)
	if err != nil {
		return MeterSession{}, err
	}
	return MeterSession{Ref: r, Close: func() {}, Test: func(ctx context.Context, path string) (NoiseDetail, error) {
		_, out, err := m.Measure(ctx, ref, []string{path})
		if err != nil || len(out) != 1 {
			return NoiseDetail{}, fmt.Errorf("measure %s: %v", path, err)
		}
		return out[0], nil
	}}, nil
}

// Criterion says whether a denoised clip lost no detail worth keeping.
// ref and test are their measures.
type Criterion func(ref, test NoiseDetail) bool

// DetailKept accepts a clip that keeps at least min of the reference's
// consistent detail. PROVISIONAL (#123): the planned criterion is
// ColorVideoVDP at 1080p and 3 screen heights, which waits for its
// agreement check with this measure; the number below is a first guess
// from the by-eye stills (fftdnoiz 4 and nlmeans 2 looked clean at .78 to
// .95), not a measured limit.
func DetailKept(min float64) Criterion {
	return func(ref, test NoiseDetail) bool {
		return ref.Detail <= 0 || test.Detail/ref.Detail >= min
	}
}

// DefaultMaxGhost is the most ghosting a denoised clip may show (on the
// noise-free view, see ghost() in denoise_measure.py). Home Alone 2 (#125):
// atadenoise that smeared a faint watermark and moving text into trails
// measured .09 to .14; spatial and motion-compensated denoisers .00 to .03.
const DefaultMaxGhost = 0.05

// NoGhost accepts a clip whose ghosting is at most max.
func NoGhost(max float64) Criterion {
	return func(_, test NoiseDetail) bool { return test.Ghost <= max }
}

// Both accepts what every criterion accepts.
func Both(cs ...Criterion) Criterion {
	return func(ref, test NoiseDetail) bool {
		for _, c := range cs {
			if !c(ref, test) {
				return false
			}
		}
		return true
	}
}

// DefaultDetailKept is the provisional limit of DetailKept.
const DefaultDetailKept = 0.95

// StrengthPoint is one measurement: the setting and the share of noise it
// removed (0..1).
type StrengthPoint struct{ Setting, Share float64 }

// StrengthMap maps a denoiser's setting to the share of noise removed, by
// straight lines between measured points sorted by setting.
type StrengthMap []StrengthPoint

// Share is the share removed at setting.
func (m StrengthMap) Share(setting float64) float64 {
	return interp(m, setting, func(p StrengthPoint) (float64, float64) { return p.Setting, p.Share })
}

// SettingFor is the setting that removes share of the noise.
func (m StrengthMap) SettingFor(share float64) float64 {
	pts := append(StrengthMap(nil), m...)
	sort.Slice(pts, func(i, j int) bool { return pts[i].Share < pts[j].Share })
	return interp(pts, share, func(p StrengthPoint) (float64, float64) { return p.Share, p.Setting })
}

func interp(m StrengthMap, x float64, xy func(StrengthPoint) (float64, float64)) float64 {
	if len(m) == 0 {
		return 0
	}
	for i, p := range m {
		px, py := xy(p)
		if x <= px {
			if i == 0 {
				return py
			}
			qx, qy := xy(m[i-1])
			if px == qx {
				return py
			}
			return qy + (py-qy)*(x-qx)/(px-qx)
		}
	}
	_, py := xy(m[len(m)-1])
	return py
}

// Denoiser is a candidate filter: Filter makes its ffmpeg filter from a
// setting, Map says how strong each setting is.
type Denoiser struct {
	Name   string
	Filter func(setting float64) string
	Map    StrengthMap
	// Min and Max bound the settings the filter accepts and is worth trying.
	Min, Max float64
}

// FilterAt is the ffmpeg filter for strength (a share, 0..1) of the noise.
func (d Denoiser) FilterAt(share float64) string { return d.Filter(d.clamp(d.Map.SettingFor(share))) }

func (d Denoiser) clamp(setting float64) float64 { return max(d.Min, min(setting, d.Max)) }

func g(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// DefaultDenoisers are the candidates measured in #123 with their
// strength maps: the mean share removed over four 2 s cuts of Home Alone 2
// and Taken. PROVISIONAL: three points on two films; the search measures
// every variant it makes, so the map only chooses where to look.
var DefaultDenoisers = []Denoiser{
	// Above 5 the temporal part smears colours on fast motion (a teal shirt in a
	// Moneyball crowd went dark green at 16), and the checks do not see it: they
	// read brightness only, where the motion estimate is trusted (#141).
	{Name: "hqdn3d", Max: 5,
		Filter: func(s float64) string { return fmt.Sprintf("hqdn3d=%s:%s:%s:%s", g(s), g(0.75*s), g(1.5*s), g(1.5*s)) },
		Map:    StrengthMap{{0, 0}, {1.5, 0.04}, {2, 0.10}, {3, 0.23}, {4, 0.36}, {5, 0.48}, {6, 0.57}, {8, 0.66}, {10, 0.73}, {12, 0.79}, {16, 0.85}}},
	{Name: "nlmeans", Min: 1, Max: 8,
		// patch 5 and research 7 (the default 7 and 15): about 4.5 times faster
		// and nlmeans costs 99% of a group's search time otherwise (#123).
		Filter: func(s float64) string { return "nlmeans=s=" + g(s) + ":p=5:r=7" },
		Map:    StrengthMap{{1, 0.02}, {1.5, 0.14}, {2, 0.44}, {2.5, 0.67}, {3, 0.76}, {3.5, 0.83}, {4, 0.88}, {5, 0.92}, {6, 0.94}, {8, 0.95}}},
}

// FFTDenoiser (fftdnoiz) is cut from the search: on the Home Alone 2 benchmark
// (#125) it never gave the smallest encode of a group. Kept so a stored choice
// naming it still resolves (AllDenoisers).
var FFTDenoiser = Denoiser{Name: "fftdnoiz", Max: 16,
	Filter: func(s float64) string { return "fftdnoiz=sigma=" + g(s) },
	Map:    StrengthMap{{0, 0}, {1, 0.37}, {1.5, 0.45}, {2, 0.50}, {3, 0.58}, {4, 0.66}, {5, 0.72}, {6, 0.75}, {8, 0.77}, {10, 0.80}, {12, 0.83}, {16, 0.86}}}

// VulkanDenoiser is nlmeans on the GPU (ffmpeg's nlmeans_vulkan, default patch
// and research sizes: on the GPU the full-size search costs about what the
// reduced CPU one does, 3.7 s against 4.9 s for 36 frames). The planes go
// through 16-bit 4:4:4, whatever the source's depth.
var VulkanDenoiser = Denoiser{Name: "nlmeans_vulkan", Min: 1, Max: 8,
	Filter: func(s float64) string {
		return hwVulkan + "format=yuv444p16le,hwupload,nlmeans_vulkan=s=" + g(s) + ",hwdownload,format=yuv444p16le"
	},
	Map: StrengthMap{{1, 0.02}, {1.5, 0.14}, {2, 0.44}, {2.5, 0.67}, {3, 0.76}, {3.5, 0.83}, {4, 0.88}, {5, 0.92}, {6, 0.94}, {8, 0.95}}}

// AllDenoisers is every denoiser a stored choice may name (the final encode
// looks the choice up here), GPU or not.
func AllDenoisers() []Denoiser {
	return append(append([]Denoiser(nil), DefaultDenoisers...), VulkanDenoiser, FFTDenoiser)
}

// DenoiserNamed finds a denoiser of AllDenoisers by name.
func DenoiserNamed(name string) (Denoiser, bool) {
	for _, d := range AllDenoisers() {
		if d.Name == name {
			return d, true
		}
	}
	return Denoiser{}, false
}

// hwVulkan starts a filter that needs ffmpeg's Vulkan device.
const hwVulkan = "vulkan:"

// hwFilter splits a denoiser's filter into the ffmpeg input options its
// device needs and the filter graph itself.
func hwFilter(filter string) (opts []string, vf string) {
	if rest, ok := strings.CutPrefix(filter, hwVulkan); ok {
		return []string{"-init_hw_device", "vulkan=vk", "-filter_hw_device", "vk"}, rest
	}
	return nil, filter
}

var (
	gpuOnce sync.Once
	gpuOK   bool
	gpuWhy  string
)

// GPUDenoise says whether this machine's ffmpeg can run nlmeans_vulkan (a
// one-frame test run, once); why is what failed when it cannot.
func GPUDenoise(ctx context.Context) (ok bool, why string) {
	gpuOnce.Do(func() {
		opts, vf := hwFilter(VulkanDenoiser.Filter(2))
		args := append([]string{"-nostdin", "-v", "verbose"}, opts...)
		args = append(args, "-f", "lavfi", "-i", "testsrc2=size=320x180:rate=1:duration=1", "-vf", vf, "-frames:v", "1", "-f", "null", "-")
		// the device ffmpeg selects is logged on stderr
		cctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		b, err := command(cctx, "ffmpeg", args...).CombinedOutput()
		gpuOK, gpuWhy = gpuUsable(string(b), err)
	})
	return gpuOK, gpuWhy
}

// gpuUsable reads the test run's verbose output. A software Vulkan device
// (Mesa's llvmpipe, which ffmpeg selects on a machine without a GPU) runs
// nlmeans_vulkan at about 0.35 frames a second against 9 for the CPU
// nlmeans on 8 cores, so it counts as no GPU.
func gpuUsable(out string, err error) (bool, string) {
	if err != nil {
		lines := strings.Split(strings.TrimSpace(out), "\n")
		return false, fmt.Sprintf("%v: %s", err, lines[len(lines)-1])
	}
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "selected:") && strings.Contains(l, "(software)") {
			_, dev, _ := strings.Cut(l, "selected: ")
			return false, "only a software Vulkan device: " + strings.TrimSpace(dev)
		}
	}
	return true, ""
}

// ActiveDenoisers are the candidates the search tries on this machine: with
// a usable GPU the Vulkan nlmeans replaces the CPU one (the search, the
// denoised clips and the final encode then all use that one implementation).
func ActiveDenoisers(ctx context.Context) []Denoiser {
	if ok, _ := GPUDenoise(ctx); ok {
		return []Denoiser{DefaultDenoisers[0], VulkanDenoiser}
	}
	return DefaultDenoisers
}

// DenoiseChoice is the result for one group.
type DenoiseChoice struct {
	Denoiser string  `json:"denoiser"` // "" when the group is left alone
	Setting  float64 `json:"setting"`
	Strength float64 `json:"strength"` // share of noise removed, 0..100
	Detail   float64 `json:"detail"`   // detail kept, 0..1
	// SizeRatio is the quick fixed-CRF encode of the denoised excerpt over the
	// same encode of the undenoised one (0: not measured).
	SizeRatio float64 `json:"size_ratio,omitempty"`
	Reason    string  `json:"reason"`
	// Series are the variants measured, per denoiser, for the report.
	Series []DenoiseSeries `json:"series,omitempty"`
}

// DenoiseOptions are the parts of the search a caller can change.
type DenoiseOptions struct {
	Meter     NoiseMeter
	Criterion Criterion // nil: DetailKept(DefaultDetailKept)
	Denoisers []Denoiser
	WorkDir   string                                                  // scratch for variants; removed after
	Denoise   func(ctx context.Context, in, out, filter string) error // nil: ffmpeg to FFV1
	StepShare float64                                                 // rough pass step, default 0.20
	FineSteps int                                                     // bisections of the fine pass, default 3
	// ExcerptFrames is how many frames from the middle of a clip every
	// variant is made and measured on (default 36; negative: the whole
	// clip). A scene is on average 15 s, and the search makes 15 or more
	// variants per group, so the whole clip cost ~20 min a group (#123).
	ExcerptFrames int
	MinGain       float64 // least share removed worth a denoise, default 0.10
	// Size encodes a clip quickly at a fixed CRF and returns the file size
	// (nil: the pick is the strongest denoise). With it, the winner among the
	// candidates that keep the detail is the one with the smallest encode:
	// the goal is size at kept detail, not the amount of noise removed.
	Size func(ctx context.Context, clip string) (int64, error)
}

// quickSize is DenoiseOptions.Size by SVT-AV1 at CRF 30, preset 10, 10-bit.
func quickSize(ctx context.Context, clip string) (int64, error) {
	out := clip + ".size.ivf"
	defer os.Remove(out)
	if b, err := run(ctx, clipTimeout, "ffmpeg", "-nostdin", "-v", "error", "-y", "-i", clip, "-map", "0:v:0", "-an",
		"-pix_fmt", "yuv420p10le", "-c:v", "libsvtav1", "-crf", "30", "-preset", "10", out); err != nil {
		return 0, fmt.Errorf("size test: %w: %s", err, strings.TrimSpace(string(b)))
	}
	st, err := os.Stat(out)
	if err != nil {
		return 0, err
	}
	return st.Size(), nil
}

func (o *DenoiseOptions) defaults() {
	if o.Criterion == nil {
		o.Criterion = Both(DetailKept(DefaultDetailKept), NoGhost(DefaultMaxGhost))
	}
	if o.Denoisers == nil {
		o.Denoisers = DefaultDenoisers
	}
	if o.Denoise == nil {
		o.Denoise = denoiseClip
	}
	if o.StepShare == 0 {
		o.StepShare = 0.20
	}
	if o.FineSteps == 0 {
		o.FineSteps = 3
	}
	if o.ExcerptFrames == 0 {
		o.ExcerptFrames = 36
	}
	if o.MinGain == 0 {
		o.MinGain = 0.10
	}
}

// variant makes the clip denoised by filter and measures it.
func (o *DenoiseOptions) variant(ctx context.Context, ms MeterSession, clip, filter string, n int) (NoiseDetail, error) {
	out := filepath.Join(o.WorkDir, fmt.Sprintf("variant-%d.mkv", n))
	defer os.Remove(out)
	if err := o.Denoise(ctx, clip, out, filter); err != nil {
		return NoiseDetail{}, fmt.Errorf("denoise with %s: %w", filter, err)
	}
	m, err := ms.Test(ctx, out)
	if err != nil {
		return NoiseDetail{}, fmt.Errorf("measure %s: %w", filter, err)
	}
	return m, nil
}

// excerpt cuts ExcerptFrames frames from the middle of clip into the work
// folder (a copy of the intra-coded clip, no re-encode) and returns its path;
// a clip no longer than that, or a negative ExcerptFrames, is used as it is.
func (o *DenoiseOptions) excerpt(ctx context.Context, clip, name string) (path string, cleanup func(), err error) {
	none := func() {}
	if o.ExcerptFrames < 0 {
		return clip, none, nil
	}
	a, err := probe(ctx, clip)
	if err != nil || a.FPS <= 0 {
		return clip, none, err
	}
	length := float64(o.ExcerptFrames) / a.FPS
	if a.Duration <= length*1.25 {
		return clip, none, nil
	}
	out := filepath.Join(o.WorkDir, name)
	start := (a.Duration - length) / 2
	b, err := run(ctx, clipTimeout, "ffmpeg", "-nostdin", "-v", "error", "-y", "-ss", g(start), "-i", clip,
		"-map", "0:v:0", "-an", "-sn", "-dn", "-frames:v", strconv.Itoa(o.ExcerptFrames), "-c", "copy", out)
	if err != nil {
		return "", none, fmt.Errorf("excerpt of %s: %w: %s", clip, err, b)
	}
	return out, func() { os.Remove(out) }, nil
}

// share is the share of the reference's noise a variant removed.
func share(ref, v NoiseDetail) float64 {
	if ref.Noise <= 0 {
		return 0
	}
	return 1 - v.Noise/ref.Noise
}

// TuneDenoise finds, for one clip (a group's leader), each candidate's
// strongest setting that passes the criterion, and picks the candidate
// that removes the most noise. Rough pass: shares from StepShare upward
// in steps of StepShare, stopping at the first failure. Fine pass: a
// bisection between the last pass and the first failure. A clip whose best
// candidate removes less than MinGain is left alone (the reason says so).
func TuneDenoise(ctx context.Context, clip string, opt DenoiseOptions) (DenoiseChoice, error) {
	opt.defaults()
	if opt.Meter == nil {
		return DenoiseChoice{}, fmt.Errorf("denoise tuning needs a meter")
	}
	if opt.WorkDir == "" {
		return DenoiseChoice{}, fmt.Errorf("denoise tuning needs a work folder")
	}
	if err := os.MkdirAll(opt.WorkDir, 0o755); err != nil {
		return DenoiseChoice{}, err
	}
	clip, done, err := opt.excerpt(ctx, clip, "excerpt.mkv")
	if err != nil {
		return DenoiseChoice{}, err
	}
	defer done()
	ms, err := openMeter(ctx, opt.Meter, clip)
	if err != nil {
		return DenoiseChoice{}, err
	}
	defer ms.Close()
	refM := ms.Ref
	best := DenoiseChoice{Reason: fmt.Sprintf("no denoiser removed %.0f%% of the noise without losing detail", opt.MinGain*100)}
	n := 0
	var all []DenoiseSeries
	var rawSize int64
	if opt.Size != nil {
		if rawSize, err = opt.Size(ctx, clip); err != nil || rawSize <= 0 {
			opt.Size = nil // no size test on this machine: fall back to the strongest denoise
		}
	}
	bestSize := 0.0
	for _, d := range opt.Denoisers {
		series := DenoiseSeries{Denoiser: d.Name}
		var lastPoint *DenoisePoint
		note := func(m NoiseDetail) DenoisePoint {
			pt := DenoisePoint{Removed: share(refM, m), Kept: m.Detail / maxF(refM.Detail, 1e-9)}
			series.Points = append(series.Points, pt)
			return pt
		}
		lastOK, lastShare, lastDetail := 0.0, 0.0, 1.0
		failSetting := 0.0
		for target := opt.StepShare; target <= 1.0001; target += opt.StepShare {
			setting := d.clamp(d.Map.SettingFor(target))
			if setting <= lastOK {
				break
			}
			n++
			m, err := opt.variant(ctx, ms, clip, d.Filter(setting), n)
			if err != nil {
				return best, err
			}
			pt := note(m)
			if !opt.Criterion(refM, m) {
				failSetting = setting
				break
			}
			lastPoint = &pt
			lastOK, lastShare, lastDetail = setting, share(refM, m), m.Detail/maxF(refM.Detail, 1e-9)
		}
		for i := 0; i < opt.FineSteps && failSetting > 0; i++ {
			mid := d.clamp((lastOK + failSetting) / 2)
			if mid >= failSetting || mid <= lastOK {
				break
			}
			n++
			m, err := opt.variant(ctx, ms, clip, d.Filter(mid), n)
			if err != nil {
				return best, err
			}
			pt := note(m)
			if opt.Criterion(refM, m) {
				lastPoint = &pt
				lastOK, lastShare, lastDetail = mid, share(refM, m), m.Detail/maxF(refM.Detail, 1e-9)
			} else {
				failSetting = mid
			}
		}
		series.Chosen = lastPoint
		all = append(all, series)
		if lastShare < opt.MinGain {
			continue
		}
		cand := DenoiseChoice{Denoiser: d.Name, Setting: lastOK, Strength: lastShare * 100, Detail: lastDetail}
		if opt.Size == nil {
			if lastShare*100 > best.Strength {
				cand.Reason = fmt.Sprintf("%s %s removes %.0f%% of the noise and keeps %.0f%% of the detail",
					d.Name, g(lastOK), lastShare*100, lastDetail*100)
				best = cand
			}
			continue
		}
		out := filepath.Join(opt.WorkDir, "size-variant.mkv")
		sz, err := func() (int64, error) {
			defer os.Remove(out)
			if err := opt.Denoise(ctx, clip, out, d.Filter(lastOK)); err != nil {
				return 0, err
			}
			return opt.Size(ctx, out)
		}()
		if err != nil || sz <= 0 {
			continue
		}
		ratio := float64(sz) / float64(rawSize)
		// a smaller encode wins; within 1% the stronger denoise does
		if best.Denoiser == "" || ratio < bestSize*0.99 || (ratio <= bestSize*1.01 && cand.Strength > best.Strength) {
			cand.SizeRatio = ratio
			cand.Reason = fmt.Sprintf("%s %s: encode %.0f%% of the undenoised size, removes %.0f%% of the noise, keeps %.0f%% of the detail",
				d.Name, g(lastOK), ratio*100, lastShare*100, lastDetail*100)
			best, bestSize = cand, ratio
		}
	}
	best.Series = all
	return best, nil
}

func maxF(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

// CheckMembers applies the choice to every other clip of the group and
// returns the clips that fail the criterion; they leave the group and are
// tuned alone.
func CheckMembers(ctx context.Context, choice DenoiseChoice, clips []string, opt DenoiseOptions) (failed []string, err error) {
	opt.defaults()
	ms, err := MeasureMembers(ctx, choice, clips, opt)
	for i, m := range ms {
		if !m.ok {
			failed = append(failed, clips[i])
		}
	}
	return failed, err
}

// MemberMeasure is one member clip denoised by the group's choice: what was
// measured and whether it passed the criterion.
type MemberMeasure struct {
	NoiseDetail
	// Kept is the detail kept against the member's own reference (0 when
	// the reference has none).
	Kept float64
	ok   bool
}

// Passed says whether the member met the criterion.
func (m MemberMeasure) Passed() bool { return m.ok }

// MeasureMembers measures every clip denoised by the choice (the clips
// before the first error are returned with it).
func MeasureMembers(ctx context.Context, choice DenoiseChoice, clips []string, opt DenoiseOptions) ([]MemberMeasure, error) {
	opt.defaults()
	if choice.Denoiser == "" {
		return nil, nil
	}
	var d *Denoiser
	for i := range opt.Denoisers {
		if opt.Denoisers[i].Name == choice.Denoiser {
			d = &opt.Denoisers[i]
		}
	}
	if d == nil {
		return nil, fmt.Errorf("unknown denoiser %q", choice.Denoiser)
	}
	if err := os.MkdirAll(opt.WorkDir, 0o755); err != nil {
		return nil, err
	}
	var out []MemberMeasure
	for i, whole := range clips {
		clip, done, err := opt.excerpt(ctx, whole, "excerpt.mkv")
		if err != nil {
			return out, err
		}
		ms, err := openMeter(ctx, opt.Meter, clip)
		if err == nil {
			var m NoiseDetail
			if m, err = opt.variant(ctx, ms, clip, d.Filter(choice.Setting), 1000+i); err == nil {
				kept := 0.0
				if ms.Ref.Detail > 0 {
					kept = m.Detail / ms.Ref.Detail
				}
				out = append(out, MemberMeasure{NoiseDetail: m, Kept: kept, ok: opt.Criterion(ms.Ref, m)})
			}
			ms.Close()
		}
		done()
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

// denoiseClip writes the clip denoised by filter as FFV1.
func denoiseClip(ctx context.Context, in, out, filter string) error {
	opts, vf := hwFilter(filter)
	args := append([]string{"-nostdin", "-v", "error", "-y"}, opts...)
	args = append(args, "-i", in, "-map", "0:v:0", "-an", "-sn", "-dn", "-vf", vf, "-c:v", "ffv1", "-level", "3", out)
	b, err := run(ctx, clipTimeout, "ffmpeg", args...)
	if err != nil {
		return fmt.Errorf("%w: %s", err, b)
	}
	return nil
}

// PythonMeter runs denoise_measure.py with Python (opencv and numpy
// needed; ffmpeg and ffprobe on the PATH).
type PythonMeter struct {
	// Python is the interpreter ("" is python3 from the PATH).
	Python string
	// Dir holds the unpacked script ("" is a temporary folder per call).
	Dir string
}

// Check says why the meter cannot run, or nil.
func (m PythonMeter) Check(ctx context.Context) error {
	if b, err := run(ctx, time.Minute, m.python(), "-c", "import cv2, numpy"); err != nil {
		return fmt.Errorf("%s cannot import opencv and numpy (pip install opencv-python-headless numpy): %w: %s",
			m.python(), err, strings.TrimSpace(string(b)))
	}
	return nil
}

func (m PythonMeter) python() string {
	if m.Python == "" {
		return PythonCommand()
	}
	return m.Python
}

// PythonCommand is the interpreter the tuning scripts run with:
// MKVAUTO_PYTHON when set (a virtual environment's python, say), else
// python3 from the PATH.
func PythonCommand() string {
	if p := os.Getenv("MKVAUTO_PYTHON"); p != "" {
		return p
	}
	return "python3"
}

// PythonLacks lists the modules python cannot import (nil: all there). An
// error means python itself could not run.
func PythonLacks(ctx context.Context, python string, modules ...string) ([]string, error) {
	var lacking []string
	for _, m := range modules {
		if _, err := run(ctx, 30*time.Second, python, "-I", "-c", "import "+m); err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				return nil, err
			}
			lacking = append(lacking, m)
		}
	}
	return lacking, nil
}

// Measure implements NoiseMeter.
func (m PythonMeter) Measure(ctx context.Context, ref string, tests []string) (NoiseDetail, []NoiseDetail, error) {
	dir := m.Dir
	if dir == "" {
		tmp, err := os.MkdirTemp("", "mkvauto-measure-")
		if err != nil {
			return NoiseDetail{}, nil, err
		}
		defer os.RemoveAll(tmp)
		dir = tmp
	}
	script := filepath.Join(dir, "denoise_measure.py")
	if err := os.WriteFile(script, denoiseMeasureScript, 0o644); err != nil {
		return NoiseDetail{}, nil, err
	}
	args := append([]string{"-I", script, ref}, tests...)
	cmd := command(ctx, m.python(), args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return NoiseDetail{}, nil, fmt.Errorf("measure %s: %w: %s", ref, err, strings.TrimSpace(stderr.String()))
	}
	return parseMeasure(string(out), len(tests))
}

// Open implements SessionMeter: one python process computes the reference's
// flow, then measures each path written to its input.
func (m PythonMeter) Open(ctx context.Context, ref string) (MeterSession, error) {
	dir, err := os.MkdirTemp("", "mkvauto-measure-")
	if err != nil {
		return MeterSession{}, err
	}
	script := filepath.Join(dir, "denoise_measure.py")
	if err := os.WriteFile(script, denoiseMeasureScript, 0o644); err != nil {
		os.RemoveAll(dir)
		return MeterSession{}, err
	}
	cmd := command(ctx, m.python(), "-I", script, "--serve", ref)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		os.RemoveAll(dir)
		return MeterSession{}, err
	}
	outPipe, err := cmd.StdoutPipe()
	if err != nil {
		os.RemoveAll(dir)
		return MeterSession{}, err
	}
	if err := cmd.Start(); err != nil {
		os.RemoveAll(dir)
		return MeterSession{}, err
	}
	rd := bufio.NewReader(outPipe)
	closeAll := func() {
		in.Close()
		cmd.Wait()
		os.RemoveAll(dir)
	}
	line := func() (NoiseDetail, error) {
		l, err := rd.ReadString('\n')
		if err != nil {
			return NoiseDetail{}, fmt.Errorf("measure %s: %w: %s", ref, err, strings.TrimSpace(stderr.String()))
		}
		r, _, err := parseMeasure(l, 0)
		return r, err
	}
	refM, err := line()
	if err != nil {
		closeAll()
		return MeterSession{}, err
	}
	return MeterSession{Ref: refM, Close: closeAll, Test: func(ctx context.Context, path string) (NoiseDetail, error) {
		if _, err := fmt.Fprintln(in, path); err != nil {
			return NoiseDetail{}, fmt.Errorf("measure %s: %w: %s", path, err, strings.TrimSpace(stderr.String()))
		}
		return line()
	}}, nil
}

func parseMeasure(out string, tests int) (NoiseDetail, []NoiseDetail, error) {
	var rows []NoiseDetail
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 4 && len(f) != 5 {
			return NoiseDetail{}, nil, fmt.Errorf("measure output %q", line)
		}
		var r NoiseDetail
		var err error
		if r.Noise, err = strconv.ParseFloat(f[1], 64); err == nil {
			if r.Detail, err = strconv.ParseFloat(f[2], 64); err == nil {
				r.Coverage, err = strconv.ParseFloat(f[3], 64)
			}
		}
		if err == nil && len(f) == 5 {
			r.Ghost, err = strconv.ParseFloat(f[4], 64)
		}
		if err != nil {
			return NoiseDetail{}, nil, fmt.Errorf("measure output %q: %w", line, err)
		}
		rows = append(rows, r)
	}
	if len(rows) != tests+1 {
		return NoiseDetail{}, nil, fmt.Errorf("measure gave %d lines for %d files", len(rows), tests+1)
	}
	return rows[0], rows[1:], nil
}

// PipeChunk runs the final film's denoise for one scene straight into an
// encoder, with no file between: ffmpeg decodes src from start to end
// (seconds), filters it (filter "" leaves it alone) and writes y4m to a
// pipe that encoder (program and arguments) reads from its stdin. Both run
// under the worker's limits; the first error of either is returned.
func PipeChunk(ctx context.Context, src string, start, end float64, filter string, encoder []string) error {
	args := []string{"-nostdin", "-v", "error", "-ss", g(start), "-i", src, "-t", g(end - start),
		"-map", "0:v:0", "-an", "-sn", "-dn"}
	if filter != "" {
		args = append(args, "-vf", filter)
	}
	return pipeCommands(ctx, append(args, "-strict", "-1", "-f", "yuv4mpegpipe", "-"), encoder)
}

// pipeCommands runs ffmpeg with args and feeds its stdout to encoder's stdin.
func pipeCommands(ctx context.Context, args, encoder []string) error {
	if len(encoder) == 0 {
		return fmt.Errorf("no encoder command")
	}
	feed := command(ctx, "ffmpeg", args...)
	enc := command(ctx, encoder[0], encoder[1:]...)
	pipe, err := feed.StdoutPipe()
	if err != nil {
		return err
	}
	enc.Stdin = pipe
	var feedErr, encErr strings.Builder
	feed.Stderr, enc.Stderr = &feedErr, &encErr
	if err := enc.Start(); err != nil {
		return fmt.Errorf("start %s: %w", encoder[0], err)
	}
	// The encoder holds its own copy of the pipe's read end. Close ours, or a
	// dead encoder never breaks the pipe and ffmpeg blocks writing forever.
	pipe.Close()
	if err := feed.Start(); err != nil {
		enc.Process.Kill()
		enc.Wait()
		return fmt.Errorf("start ffmpeg: %w", err)
	}
	ferr := feed.Wait()
	eerr := enc.Wait()
	switch {
	case ferr != nil:
		return fmt.Errorf("ffmpeg: %w: %s", ferr, strings.TrimSpace(feedErr.String()))
	case eerr != nil:
		return fmt.Errorf("%s: %w: %s", encoder[0], eerr, strings.TrimSpace(encErr.String()))
	}
	return nil
}
