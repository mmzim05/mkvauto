package profile

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/mmzim/mkvauto/internal/tools"
)

// Phase 4 of the encoder tuning (#121, #127): the grain, judged apart from
// the encoder. Per scene (or group leader) the raw clip and its denoised
// clip (phase 2) are encoded as AV1 that loses nothing (SVT-AV1 lossless),
// grav1synth measures the grain between the two into a table, the table is
// written into copies of the denoised carrier at several strengths, each
// copy is decoded (the decoder applies the grain) and compared with the raw
// clip by compareGrain. No lossy encode is involved, so encoder settings and
// presets cannot move the grain strength: one table per scene serves all
// three presets.

// GrainOptions are the settings of the grain pass.
type GrainOptions struct {
	// Lossless makes the carriers lossless AV1 (default for the final
	// pipeline; to be proved end to end, #123). False: a lossy carrier at
	// CarrierCRF, which costs the encoder's own error in the judged grain.
	Lossless   bool
	CarrierCRF float64 // default 10, used when Lossless is false
	// Encode makes an AV1 carrier of in at out; nil: ffmpeg's libsvtav1.
	Encode func(ctx context.Context, in, out string) error
	// Compare judges decoded against the raw clip; nil: compareGrain.
	Compare func(ctx context.Context, raw, decoded string) (grainDiff, error)
	// Apply writes a table into a carrier; nil: grav1synth.
	Apply func(ctx context.Context, in, out, table string) error
	// Table measures the grain table between the raw and denoised carriers;
	// nil: grav1synth diff.
	Table   func(ctx context.Context, rawCarrier, denCarrier string) (string, error)
	WorkDir string
	// Seconds is the clip length compared (default 4).
	Seconds float64
}

// SceneGrain is the grain result for a clip.
type SceneGrain struct {
	Table string  `json:"table"` // brightness-shaped when that fit better
	Scale float64 `json:"scale"` // strength against the measured table
	Loss  float64 `json:"loss"`
	// Kept is the share of the source's grain the clip has back at Scale
	// (compareGrain's ratio; 1 is all of it). 0 in tunings before #123's fix.
	Kept float64 `json:"kept,omitempty"`
	// Bands are the brightness factors applied (nil: none).
	Bands  []float64 `json:"bands,omitempty"`
	Reason string    `json:"reason"`
}

func (o *GrainOptions) defaults() {
	if o.CarrierCRF == 0 {
		o.CarrierCRF = 10
	}
	if o.Seconds == 0 {
		o.Seconds = 4
	}
	if o.Encode == nil {
		lossless, crf := o.Lossless, o.CarrierCRF
		o.Encode = func(ctx context.Context, in, out string) error {
			return carrierEncode(ctx, in, out, lossless, crf)
		}
	}
	if o.Compare == nil {
		secs := o.Seconds
		o.Compare = func(ctx context.Context, raw, decoded string) (grainDiff, error) {
			return compareGrain(ctx, raw, decoded, secs, 4)
		}
	}
	if o.Apply == nil || o.Table == nil {
		gs, err := tools.Grav1synth()
		if o.Apply == nil {
			o.Apply = func(ctx context.Context, in, out, table string) error {
				if err != nil {
					return fmt.Errorf("grain table: %w", err)
				}
				return applyGrainTable(ctx, gs, in, out, table)
			}
		}
		if o.Table == nil {
			o.Table = func(ctx context.Context, raw, den string) (string, error) {
				if err != nil {
					return "", fmt.Errorf("grain table: %w", err)
				}
				return measureTableBetween(ctx, gs, raw, den)
			}
		}
	}
}

// carrierEncode writes in as 10-bit AV1 with SVT-AV1: lossless, or at crf.
func carrierEncode(ctx context.Context, in, out string, lossless bool, crf float64) error {
	args := []string{"-nostdin", "-v", "error", "-y", "-i", in, "-map", "0:v:0", "-an", "-sn", "-dn",
		"-pix_fmt", "yuv420p10le", "-c:v", "libsvtav1", "-preset", "8"}
	if lossless {
		args = append(args, "-svtav1-params", "lossless=1")
	} else {
		args = append(args, "-crf", g(crf))
	}
	if b, err := run(ctx, encodeTimeout, "ffmpeg", append(args, out)...); err != nil {
		return fmt.Errorf("carrier encode: %w: %s", err, b)
	}
	return nil
}

// measureTableBetween is grav1synth's diff of two AV1 files as one table.
func measureTableBetween(ctx context.Context, grav1synth, raw, den string) (string, error) {
	tbl := den + ".tbl"
	defer os.Remove(tbl)
	if b, err := run(ctx, grainMatchTimeout, grav1synth, "diff", raw, den, "-o", tbl, "-y"); err != nil {
		return "", fmt.Errorf("grav1synth diff: %w: %s", err, b)
	}
	text, err := os.ReadFile(tbl)
	if err != nil {
		return "", err
	}
	entries, err := parseGrainTable(string(text))
	if err != nil {
		return "", err
	}
	return filmGrainTable(entries)
}

// fitAt writes table at scale into a copy of the carrier, decodes it and
// compares it with the raw clip.
func (o *GrainOptions) fitAt(ctx context.Context, rawClip, carrier, table string, scale float64) (grainFit, error) {
	out := filepath.Join(o.WorkDir, "restored.mkv")
	defer os.Remove(out)
	if err := o.Apply(ctx, carrier, out, scaleGrainTable(table, scale)); err != nil {
		return grainFit{}, err
	}
	diff, err := o.Compare(ctx, rawClip, out)
	if err != nil {
		return grainFit{}, fmt.Errorf("compare grain at x%.2f: %w", scale, err)
	}
	return grainFit{scale: scale, diff: diff}, nil
}

// TuneSceneGrain finds the grain strength of one clip. Rough pass: the
// eight strengths x0.3 to x1.4 (tableScales). Fine pass: steps around the
// best (tableSteps). Then the table is shaped by brightness from the band
// that fits best at each strength, kept only if it fits better.
func TuneSceneGrain(ctx context.Context, rawClip, denoisedClip string, opt GrainOptions) (SceneGrain, error) {
	opt.defaults()
	if opt.WorkDir == "" {
		return SceneGrain{}, errors.New("grain tuning needs a work folder")
	}
	if err := os.MkdirAll(opt.WorkDir, 0o755); err != nil {
		return SceneGrain{}, err
	}
	rawCar := filepath.Join(opt.WorkDir, "raw.av1.mkv")
	denCar := filepath.Join(opt.WorkDir, "den.av1.mkv")
	defer os.Remove(rawCar)
	defer os.Remove(denCar)
	if err := opt.Encode(ctx, rawClip, rawCar); err != nil {
		return SceneGrain{}, err
	}
	if err := opt.Encode(ctx, denoisedClip, denCar); err != nil {
		return SceneGrain{}, err
	}
	table, err := opt.Table(ctx, rawCar, denCar)
	if errors.Is(err, errNoGrain) {
		return SceneGrain{Reason: "no grain measured: the clip is left without grain"}, nil
	}
	if err != nil {
		return SceneGrain{}, err
	}
	fits := map[float64]grainFit{}
	try := func(scales []float64) error {
		for _, s := range scales {
			if _, done := fits[s]; done || s <= 0 {
				continue
			}
			f, err := opt.fitAt(ctx, rawClip, denCar, table, s)
			if err != nil {
				return err
			}
			fits[s] = f
		}
		return nil
	}
	// The strength is where the clip has all of the source's grain back:
	// choosing by the loss, which counts added grain twice, kept 62-87% of
	// it in HA2 and the owner saw the film fainter than the raw (#123).
	if err := try(tableScales); err != nil {
		return SceneGrain{}, err
	}
	rough := scaleForAllGrain(fits, -1)
	if rough <= 0 {
		return SceneGrain{}, errors.New("grain: no strength could be compared")
	}
	var fine []float64
	for _, step := range tableSteps {
		fine = append(fine, math.Round(rough*step*100)/100)
	}
	if err := try(fine); err != nil {
		return SceneGrain{}, err
	}
	scale := math.Round(scaleForAllGrain(fits, -1)*100) / 100
	if err := try([]float64{scale}); err != nil {
		return SceneGrain{}, err
	}
	best := fits[scale]
	out := SceneGrain{Table: table, Scale: scale, Loss: best.score(), Kept: best.diff.ratio(),
		Reason: fmt.Sprintf("strength x%.2f of the measured table (%s), %s carrier", scale, best.describe(), carrierName(opt.Lossless))}
	// Each brightness band to all of its grain too: one strength left the
	// dark band of HA2's fog sky at 78% while the rest had 98%.
	if factors := bandFactors(fits, scale); factors != nil {
		shaped := shapeGrainTable(table, factors)
		at := scale
		f, err := opt.fitAt(ctx, rawClip, denCar, shaped, at)
		if err != nil {
			return SceneGrain{}, err
		}
		// the shaping moves the whole too (HA2's fog sky: 116%): back to all of it
		if r := f.diff.ratio(); r > 0 && math.Abs(r-1) > 0.03 {
			at = math.Round(at/r*100) / 100
			if f, err = opt.fitAt(ctx, rawClip, denCar, shaped, at); err != nil {
				return SceneGrain{}, err
			}
		}
		if bandsOff(f.diff) < bandsOff(best.diff) && math.Abs(f.diff.ratio()-1) <= math.Abs(best.diff.ratio()-1)+0.03 {
			out.Table, out.Bands, out.Scale, out.Loss, out.Kept = shaped, factors, at, f.score(), f.diff.ratio()
			out.Reason = fmt.Sprintf("strength x%.2f of the measured table shaped by brightness %v (%s), %s carrier",
				at, factors, f.describe(), carrierName(opt.Lossless))
		}
	}
	return out, nil
}

func carrierName(lossless bool) string {
	if lossless {
		return "lossless"
	}
	return "lossy"
}

// GrainClip is a clip's raw and denoised files.
type GrainClip struct{ Raw, Denoised string }

// CheckGrainMembers judges a group's table and strength on every other
// clip: a member fails when its loss at the group's strength is more than
// tolerance (a ratio, default 1.25) over its own best among the group's
// strength and the steps around it. Failed members are returned by index;
// they are tuned alone.
func CheckGrainMembers(ctx context.Context, group SceneGrain, members []GrainClip, tolerance float64, opt GrainOptions) ([]int, error) {
	opt.defaults()
	if group.Table == "" {
		return nil, nil // a group without grain: nothing to check its members against
	}
	if tolerance == 0 {
		tolerance = 1.25
	}
	if err := os.MkdirAll(opt.WorkDir, 0o755); err != nil {
		return nil, err
	}
	var failed []int
	for i, m := range members {
		car := filepath.Join(opt.WorkDir, fmt.Sprintf("member-%d.av1.mkv", i))
		err := opt.Encode(ctx, m.Denoised, car)
		if err != nil {
			return failed, err
		}
		at, err := opt.fitAt(ctx, m.Raw, car, group.Table, group.Scale)
		if err != nil {
			os.Remove(car)
			return failed, err
		}
		own := at.score()
		for _, step := range tableSteps {
			f, err := opt.fitAt(ctx, m.Raw, car, group.Table, math.Round(group.Scale*step*100)/100)
			if err != nil {
				os.Remove(car)
				return failed, err
			}
			own = math.Min(own, f.score())
		}
		os.Remove(car)
		if own > 0 && at.score() > tolerance*own {
			failed = append(failed, i)
		}
	}
	return failed, nil
}

// SmoothScales keeps the strengths of neighbouring scenes within maxRatio
// of each other (default 1.5), pulling the stronger one down, so the grain
// does not jump at a cut. A scene without grain (0) is a boundary, never a
// neighbour to match: matching it pulled a whole film to 0 (#132). It
// changes the slice and returns how many it moved.
func SmoothScales(scales []float64, maxRatio float64) int {
	if maxRatio <= 1 {
		maxRatio = 1.5
	}
	before := append([]float64(nil), scales...)
	for i := 1; i < len(scales); i++ {
		if scales[i-1] > 0 {
			scales[i] = math.Min(scales[i], scales[i-1]*maxRatio)
		}
	}
	for i := len(scales) - 2; i >= 0; i-- {
		if scales[i+1] > 0 {
			scales[i] = math.Min(scales[i], scales[i+1]*maxRatio)
		}
	}
	moved := 0
	for i := range scales {
		if scales[i] != before[i] {
			moved++
		}
	}
	return moved
}

// SceneTable is one scene's table at its final strength, from its start.
type SceneTable struct {
	Start float64
	Table string // single entry
	Scale float64
}

// JoinGrainTables joins per-scene tables into one table for the whole
// film: each scene's entry runs from its start to the next scene's start
// (the last to the end), with its own parameters at its strength.
func JoinGrainTables(scenes []SceneTable) (string, error) {
	if len(scenes) == 0 {
		return "", errors.New("no scene tables")
	}
	// A scene without grain (empty table, strength 0) is written with the
	// parameters of its nearest neighbour that has a table, at strength 0; a
	// film where no scene has grain gets no table at all. Never apply_grain 0:
	// in HA2 every frame after such an entry decoded without grain (#132).
	scenes = append([]SceneTable(nil), scenes...)
	have := -1
	for i := range scenes {
		if scenes[i].Table != "" {
			have = i
			break
		}
	}
	if have < 0 {
		return "", nil
	}
	for i := range scenes {
		if scenes[i].Table != "" {
			have = i
			continue
		}
		scenes[i].Table, scenes[i].Scale = scenes[have].Table, 0
	}
	var out strings.Builder
	out.WriteString(grainTableHeader + "\n")
	for i, s := range scenes {
		entries, err := parseGrainTable(s.Table)
		if err != nil {
			return "", fmt.Errorf("scene %d: %w", i+1, err)
		}
		if len(entries) != 1 {
			return "", fmt.Errorf("scene %d: table has %d entries, want 1", i+1, len(entries))
		}
		end := grainTableEnd
		if i+1 < len(scenes) {
			end = strconv.FormatInt(int64(math.Round(scenes[i+1].Start*1e7)), 10)
		}
		fmt.Fprintf(&out, "E %d %s 1 %s 1\n", int64(math.Round(s.Start*1e7)), end, entries[0].seed)
		scaled := scaleGrainTable(grainTableHeader+"\nE 0 "+grainTableEnd+" 1 "+entries[0].seed+" 1\n\t"+
			strings.Join(entries[0].params, "\n\t")+"\n", max(0, s.Scale))
		for _, line := range strings.Split(strings.TrimSpace(scaled), "\n")[2:] {
			out.WriteString("\t" + strings.TrimSpace(line) + "\n")
		}
	}
	return out.String(), nil
}

// grainFit is how well a grain table at a strength brings back the grain
// of a clip, compared block by block (compareGrain): its loss counts grain
// added where the source is clean twice as much as grain missing.
type grainFit struct {
	scale float64 // the table's strength
	diff  grainDiff
}

// score is the fit's loss; a fit of nothing scores worst.
func (f grainFit) score() float64 {
	if f.diff.blocks == 0 {
		return math.Inf(1)
	}
	return f.diff.loss()
}

// describe says how far off the fit is.
func (f grainFit) describe() string {
	return fmt.Sprintf("loss %.2f, %.0f%% of the source's grain", f.score(),
		f.diff.ratio()*100)
}
