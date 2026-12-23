package profile

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// The grain strength phase 4 finds is fitted on a lossless copy of the
// denoised clip, against luma only: the final encode smooths the noise the
// denoise left, and the chroma grain is never measured. In HA2 the film kept
// 62-87% of the raw's grain and the owner saw it fainter (#123). So the final
// encode measures, scene by scene, each plane's grain on its own chunk with
// the table applied against the raw, and sets the luma, Cb and Cr strengths
// so each has all of the raw's grain back. The table's texture (its
// coefficients) is kept: only its strengths change.

// planeFactors multiply a scene table's luma, Cb and Cr strengths.
type planeFactors [3]float64

// calibrationSeconds is the stretch of each scene measured, at 4 frames a
// second, from the scene's clip window.
const calibrationSeconds = 2

// scalePlanes multiplies a table's sY, sCb and sCr strengths each by its
// factor (8-bit strengths, kept within 0-255).
func scalePlanes(table string, f planeFactors) string {
	names := map[string]float64{"sY": f[0], "sCb": f[1], "sCr": f[2]}
	lines := strings.Split(table, "\n")
	for i, line := range lines {
		fields := strings.Fields(line)
		factor, ok := 0.0, false
		if len(fields) > 1 {
			factor, ok = names[fields[0]]
		}
		if !ok || factor == 1 {
			continue
		}
		for at := 3; at < len(fields); at += 2 {
			v, err := strconv.ParseFloat(fields[at], 64)
			if err != nil {
				continue
			}
			fields[at] = strconv.Itoa(int(min(255, max(0, math.Round(v*factor)))))
		}
		lines[i] = "\t" + strings.Join(fields, " ")
	}
	return strings.Join(lines, "\n")
}

// planeFactor is the factor that gives a plane all of the source's grain:
// off is the encode's grain without the table and on with it, both against
// the source's (1). Grain adds in power, the encode's own noise and the
// synthetic grain: on² = off² + g², wanted 1 = off² + (f·g)². A plane the
// table adds nothing measurable to keeps its strength; the factor stays
// within x0.25 to x4.
func planeFactor(off, on float64) float64 {
	added := on*on - off*off
	if added < 0.01 {
		return 1
	}
	return min(4, max(0.25, math.Sqrt(max(0, 1-off*off)/added)))
}

// planeFilter takes plane 0 (Y), 1 (Cb) or 2 (Cr), at its own size: a
// doubled 4:2:0 chroma plane has no fine grain left to measure.
func planeFilter(plane int) string {
	return "fps=4,extractplanes=" + []string{"y", "u", "v"}[plane]
}

// flatBlock is the side of the blocks planeGrainRatio measures, and
// flatLimit the most a block's 4x4 cell means may vary (10-bit) for it to
// count as flat: a plain wall or sky, where grain shows.
const (
	flatBlock = 16
	flatLimit = 6.0
)

// highPassStd is the standard deviation of a block's pixels less their 3x3
// mean: the grain, finest to about 3 pixels across.
func highPassStd(f []uint16, width, left, top int) float64 {
	sum, sq, n := 0.0, 0.0, 0.0
	for y := top; y < top+flatBlock; y++ {
		for x := left; x < left+flatBlock; x++ {
			m := 0.0
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					m += float64(f[(y+dy)*width+x+dx])
				}
			}
			r := float64(f[y*width+x]) - m/9
			sum, sq, n = sum+r, sq+r*r, n+1
		}
	}
	mean := sum / n
	return math.Sqrt(max(0, sq/n-mean*mean))
}

// isFlat says whether a block's 4x4 cell means stay within flatLimit of
// each other's spread (standard deviation).
func isFlat(f []uint16, width, left, top int) bool {
	var means []float64
	for cy := top; cy < top+flatBlock; cy += 4 {
		for cx := left; cx < left+flatBlock; cx += 4 {
			m := 0.0
			for y := cy; y < cy+4; y++ {
				for x := cx; x < cx+4; x++ {
					m += float64(f[y*width+x])
				}
			}
			means = append(means, m/16)
		}
	}
	sum, sq := 0.0, 0.0
	for _, m := range means {
		sum, sq = sum+m, sq+m*m
	}
	n := float64(len(means))
	return math.Sqrt(max(0, sq/n-(sum/n)*(sum/n))) < flatLimit
}

// flatGrain adds up the grain of the source's flat blocks in a frame of the
// source and the same blocks of the encode.
func flatGrain(src, enc []uint16, width, height int) (s, e float64, blocks int) {
	for top := 1; top+flatBlock < height-1; top += flatBlock {
		for left := 1; left+flatBlock < width-1; left += flatBlock {
			if !isFlat(src, width, left, top) {
				continue
			}
			s += highPassStd(src, width, left, top)
			e += highPassStd(enc, width, left, top)
			blocks++
		}
	}
	return s, e, blocks
}

// planeGrainRatio is the grain of one plane of enc against src's, over
// src's flat blocks, seconds from srcAt and encAt.
func planeGrainRatio(ctx context.Context, src string, srcAt float64, enc string, encAt, seconds float64, plane int) (float64, error) {
	span := func(at float64) []string {
		return []string{"-ss", strconv.FormatFloat(at, 'f', 3, 64), "-t", strconv.FormatFloat(seconds, 'f', 3, 64)}
	}
	width, height, err := frameSize(ctx, src)
	if err != nil {
		return 0, err
	}
	if plane > 0 { // 4:2:0
		width, height = width/2, height/2
	}
	a, err := openFramesSized(ctx, src, span(srcAt), planeFilter(plane), width, height)
	if err != nil {
		return 0, err
	}
	b, err := openFramesSized(ctx, enc, span(encAt), planeFilter(plane), width, height)
	if err != nil {
		return 0, errors.Join(err, a.fail(errors.New("stopped")))
	}
	var s, e float64
	blocks := 0
	for {
		x, err := a.next()
		if err != nil {
			return 0, errors.Join(a.fail(err), b.fail(errors.New("stopped")))
		}
		y, err := b.next()
		if err != nil {
			return 0, errors.Join(b.fail(err), a.fail(errors.New("stopped")))
		}
		if x == nil || y == nil {
			break
		}
		ds, de, n := flatGrain(x, y, width, height)
		s, e, blocks = s+ds, e+de, blocks+n
	}
	if err := errors.Join(a.close(), b.close()); err != nil {
		return 0, err
	}
	if blocks < compareMinBlocks || s == 0 {
		return 0, errors.New("no flat blocks to compare")
	}
	return e / s, nil
}

// calibrateScene finds the plane factors of one scene: its chunk without
// grain and with table (at its strength) written in, each plane against src
// over the same frames (src from srcAt, the chunk from chunkAt).
func calibrateScene(ctx context.Context, grav1synth, src, chunk, table string, srcAt, chunkAt float64) (planeFactors, error) {
	f := planeFactors{1, 1, 1}
	grained := strings.TrimSuffix(chunk, ".ivf") + ".calib.ivf"
	defer os.Remove(grained)
	if err := applyGrainTable(ctx, grav1synth, chunk, grained, table); err != nil {
		return f, err
	}
	for plane := range 3 {
		off, err := planeGrainRatio(ctx, src, srcAt, chunk, chunkAt, calibrationSeconds, plane)
		if err != nil {
			return f, fmt.Errorf("plane %d without grain: %w", plane, err)
		}
		on, err := planeGrainRatio(ctx, src, srcAt, grained, chunkAt, calibrationSeconds, plane)
		if err != nil {
			return f, fmt.Errorf("plane %d with grain: %w", plane, err)
		}
		f[plane] = math.Round(planeFactor(off, on)*100) / 100
	}
	return f, nil
}

// savedCalibration is one scene's calibration, kept beside its chunk: it is
// reused while the chunk (its .done marker) and the table are the same.
type savedCalibration struct {
	Made    string       `json:"made"`
	Factors planeFactors `json:"factors"`
}

// CalibrateGrain finds the plane factors of every scene that has grain
// (tables: each scene's table at its strength), parallel at a time. A scene
// too short to measure, or one that fails to measure, keeps its strengths
// (factor 1) and is named in the notes.
func CalibrateGrain(ctx context.Context, grav1synth, src, workDir string, scenes []PassScene,
	tables map[int]string, parallel int, progress func(done, total int)) (map[int]planeFactors, []string, error) {
	out := map[int]planeFactors{}
	var notes []string
	var mu sync.Mutex
	var todo []PassScene
	for _, s := range scenes {
		if tables[s.ID] != "" {
			todo = append(todo, s)
		}
	}
	done := 0
	err := forEach(ctx, len(todo), max(parallel, 1), func(ctx context.Context, i int) error {
		s := todo[i]
		chunk := filepath.Join(workDir, fmt.Sprintf("chunk-%04d.ivf", s.ID))
		marker, err := os.ReadFile(chunk + ".done")
		if err != nil {
			return fmt.Errorf("grain calibration of scene %d: %w", s.ID, err)
		}
		sum := sha256.Sum256([]byte(tables[s.ID]))
		made := string(marker) + " table " + hex.EncodeToString(sum[:8])
		saved := filepath.Join(workDir, fmt.Sprintf("calib-%04d.json", s.ID))
		var memo savedCalibration
		f := planeFactors{1, 1, 1}
		var note string
		if readJSON(saved, &memo) && memo.Made == made {
			f = memo.Factors
		} else {
			// the scene's clip window (phase 1 picked it as typical), else its start
			at := s.ClipAt
			if at < s.Start || at+calibrationSeconds > s.End {
				at = s.Start
			}
			if s.End-at < calibrationSeconds {
				note = fmt.Sprintf("scene %d: too short to calibrate its grain, kept as tuned", s.ID)
			} else if f, err = calibrateScene(ctx, grav1synth, src, chunk, tables[s.ID], at, at-s.Start); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				f = planeFactors{1, 1, 1}
				note = fmt.Sprintf("scene %d: grain calibration failed (%v), kept as tuned", s.ID, err)
			} else {
				writeJSON(saved, savedCalibration{Made: made, Factors: f})
			}
		}
		mu.Lock()
		defer mu.Unlock()
		out[s.ID] = f
		if note != "" {
			notes = append(notes, note)
		}
		done++
		if progress != nil {
			progress(done, len(todo))
		}
		return nil
	})
	return out, notes, err
}

// describeFactors says how the calibration moved the strengths: the median
// and range of each plane's factor.
func describeFactors(factors map[int]planeFactors) string {
	if len(factors) == 0 {
		return "grain calibration: no scene with grain"
	}
	var parts []string
	for plane, name := range []string{"luma", "Cb", "Cr"} {
		var v []float64
		for _, f := range factors {
			v = append(v, f[plane])
		}
		sort.Float64s(v)
		parts = append(parts, fmt.Sprintf("%s x%.2f (x%.2f-x%.2f)", name, v[len(v)/2], v[0], v[len(v)-1]))
	}
	return fmt.Sprintf("grain calibrated in %d scenes against the raw: %s", len(factors), strings.Join(parts, ", "))
}
