package profile

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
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

// planeFactors multiply a scene table's strengths: the luma by brightness
// band (compareBands, shapeGrainTable: synthetic grain follows the table's
// brightness curve, and one luma factor left HA2 s75 at 122% in its bright
// shots and 70% in its dark ones), Cb and Cr each by one.
type planeFactors struct {
	Luma   [3]float64 `json:"luma"`
	Cb, Cr float64
	// Seeded: the table had no grain in a chroma plane the calibration gave
	// some (seedChroma), Cb and Cr then scale the seed.
	Seeded bool `json:"seeded,omitempty"`
}

// noChange leaves a table as it is.
var noChange = planeFactors{Luma: [3]float64{1, 1, 1}, Cb: 1, Cr: 1}

// apply writes the factors into a table.
func (f planeFactors) apply(table string) string {
	if f.Seeded {
		table = seedChroma(table)
	}
	return scalePlanes(shapeGrainTable(table, f.Luma[:]), 1, f.Cb, f.Cr)
}

// seedShare is the share of the luma strength a chroma plane without grain
// starts from (seedChroma): raw chroma grain is far weaker than luma (HA2
// s215: half the luma strength still gave 8 times too much at x0.1).
const seedShare = 0.1

// seedChroma gives each chroma plane a table has no grain in (its
// strengths all 0: grav1synth found none in HA2 s215, whose raw has chroma
// grain) a flat strength of seedShare of the luma's mean. Its texture stays
// as the table has it (no coefficients: the finest grain, which chroma's
// half resolution makes about the luma's size; the luma's own texture
// there was twice as coarse and too strong to calibrate). Strengths scale
// with the luma's, so it may be done before or after a table is scaled.
func seedChroma(table string) string {
	lines := strings.Split(table, "\n")
	sum, n := 0.0, 0
	zero := map[string]bool{}
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "sY":
			for at := 3; at < len(fields); at += 2 {
				if v, err := strconv.ParseFloat(fields[at], 64); err == nil {
					sum, n = sum+v, n+1
				}
			}
		case "sCb", "sCr":
			zero[fields[0]] = true
			for at := 3; at < len(fields); at += 2 {
				if v, err := strconv.ParseFloat(fields[at], 64); err != nil || v != 0 {
					zero[fields[0]] = false
				}
			}
		}
	}
	if n == 0 {
		return table
	}
	seed := strconv.Itoa(int(min(255, math.Round(seedShare*sum/float64(n)))))
	for i, line := range lines {
		fields := strings.Fields(line)
		if len(fields) > 1 && (fields[0] == "sCb" || fields[0] == "sCr") && zero[fields[0]] {
			lines[i] = "\t" + fields[0] + " 2 0 " + seed + " 255 " + seed
		}
	}
	return strings.Join(lines, "\n")
}

// scalePlanes multiplies a table's sY, sCb and sCr strengths each by its
// factor (8-bit strengths, kept within 0-255).
func scalePlanes(table string, y, cb, cr float64) string {
	names := map[string]float64{"sY": y, "sCb": cb, "sCr": cr}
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

// calibrationWindows stretches of calibrationSeconds, spread over the
// scene, are measured: one stretch missed how a long scene's shots differ
// (HA2 s75: 90% of the grain where measured, 57% further on; s269: about
// 100% in four stretches of 2 s, 86% over the scene). Every
// calibrationStride-th frame is taken: the encoder's frame hierarchy keeps
// more grain in some frames (s75: 70% and 81% in turn), and a stride that
// shares no factor with its 16-frame groups meets every layer.
const (
	calibrationWindows = 8
	calibrationSeconds = 1.0
	calibrationStride  = 5
	calibrationVersion = 7 // with what the saved calibrations were measured
)

// planeFactor is the factor that gives a plane all of the source's grain:
// off is the encode's grain without the table and on with it, both against
// the source's (1). Grain adds in power, the encode's own noise and the
// synthetic grain: on² = off² + g², wanted 1 = off² + (f·g)². A plane the
// table adds nothing measurable to keeps its strength; the factor stays
// within x0.1 to x4 (HA2 s224's bright shots still had 129% at x0.25).
func planeFactor(off, on float64) float64 {
	added := on*on - off*off
	if added < 0.01 {
		return 1
	}
	return min(4, max(0.1, math.Sqrt(max(0, 1-off*off)/added)))
}

// flatLimit is the most a block's cell means (a quarter of the block
// across) may spread (standard deviation, 10-bit) for it to count as flat:
// a plain wall or sky, where grain shows.
const flatLimit = 6.0

// highPassStd is the standard deviation of a block's pixels less their 3x3
// mean: the grain, finest to about 3 pixels across.
func highPassStd(f []uint16, width, left, top, size int) float64 {
	sum, sq, n := 0.0, 0.0, 0.0
	for y := top; y < top+size; y++ {
		for x := left; x < left+size; x++ {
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

// isFlat says whether a block's 4x4 cell means spread less than flatLimit.
func isFlat(f []uint16, width, left, top, size int) bool {
	cell := size / 4
	sum, sq, n := 0.0, 0.0, 0.0
	for cy := top; cy < top+size; cy += cell {
		for cx := left; cx < left+size; cx += cell {
			m := 0.0
			for y := cy; y < cy+cell; y++ {
				for x := cx; x < cx+cell; x++ {
					m += float64(f[y*width+x])
				}
			}
			m /= float64(cell * cell)
			sum, sq, n = sum+m, sq+m*m, n+1
		}
	}
	return math.Sqrt(max(0, sq/n-(sum/n)*(sum/n))) < flatLimit
}

// flatBlock is one flat block of the source's plane: its grain, the same
// block's in the encode, and its brightness band (compareBands, the darkest
// band reaching down to black).
type flatBlock struct {
	src, enc  float64
	band      int
	left, top int
}

// flatBlocks are the source plane's flat blocks.
func flatBlocks(src, enc []uint16, width, height, size int) []flatBlock {
	var out []flatBlock
	for top := 1; top+size < height-1; top += size {
		for left := 1; left+size < width-1; left += size {
			if !isFlat(src, width, left, top, size) {
				continue
			}
			mean := 0.0
			for y := top; y < top+size; y++ {
				for x := left; x < left+size; x++ {
					mean += float64(src[y*width+x])
				}
			}
			mean /= float64(size * size)
			band := len(compareBands) - 1
			for i, b := range compareBands {
				if mean <= b[1] {
					band = i
					break
				}
			}
			out = append(out, flatBlock{src: highPassStd(src, width, left, top, size),
				enc: highPassStd(enc, width, left, top, size), band: band, left: left, top: top})
		}
	}
	return out
}

// grainHist counts the magnitudes of a plane's grain (pixel less its 3x3
// mean, 10-bit) in steps of grainHistStep, the last bin holding the rest.
type grainHist [1024]uint32

const grainHistStep = 0.125

// add counts the grain of a block.
func (h *grainHist) add(f []uint16, width, left, top, size int) {
	for y := top; y < top+size; y++ {
		for x := left; x < left+size; x++ {
			m := 0.0
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					m += float64(f[(y+dy)*width+x+dx])
				}
			}
			bin := int(math.Abs(float64(f[y*width+x])-m/9) / grainHistStep)
			h[min(bin, len(h)-1)]++
		}
	}
}

// percentile is the magnitude that share of the counted grain stays under.
func (h *grainHist) percentile(share float64) float64 {
	total := uint64(0)
	for _, c := range h {
		total += uint64(c)
	}
	want, seen := share*float64(total), 0.0
	for bin, c := range h {
		if seen+float64(c) >= want && c > 0 {
			return (float64(bin) + (want-seen)/float64(c)) * grainHistStep
		}
		seen += float64(c)
	}
	return 0
}

// lumaGrainShare is the percentile of the grain's magnitude the luma is
// calibrated at. Film grain has heavy tails (HA2's raw: kurtosis 4.5 to 7),
// AV1's synthetic grain is Gaussian (about 3): at the same standard
// deviation the raw shows more distinct specks and looks stronger (s49:
// 90% of the deviation kept was 76% at the 99th percentile, and the owner
// saw the grain too weak). Chroma stays on the deviation: the raw's Cr has
// sparse compression spikes (kurtosis 93) a percentile would follow.
const lumaGrainShare = 0.99

// yuvFrames decodes seconds of path from at, every calibrationStride-th frame, as 10-bit
// 4:2:0 and returns each frame's Y, Cb and Cr planes.
func yuvFrames(ctx context.Context, path string, at, seconds float64, width, height int) ([][3][]uint16, error) {
	out, err := run(ctx, encodeTimeout, "ffmpeg", "-nostdin", "-v", "error",
		"-ss", strconv.FormatFloat(at, 'f', 3, 64), "-t", strconv.FormatFloat(seconds, 'f', 3, 64), "-i", path,
		"-map", "0:v:0", "-vf", fmt.Sprintf("select=not(mod(n\\,%d)),format=yuv420p10le", calibrationStride),
		"-fps_mode", "passthrough", "-f", "rawvideo", "-")
	if err != nil {
		return nil, err
	}
	luma, chroma := width*height, width*height/4
	size := 2 * (luma + 2*chroma)
	var frames [][3][]uint16
	for off := 0; off+size <= len(out); off += size {
		px := make([]uint16, luma+2*chroma)
		for i := range px {
			px[i] = binary.LittleEndian.Uint16(out[off+2*i:])
		}
		frames = append(frames, [3][]uint16{px[:luma], px[luma : luma+chroma], px[luma+chroma:]})
	}
	if len(frames) == 0 {
		return nil, fmt.Errorf("no frames of %s at %g s", path, at)
	}
	return frames, nil
}

// planeRatios are the grain of each plane of the encodes against the
// source's, over the source's flat blocks (luma 32 pixels across, chroma 16),
// over the windows (src from srcAt[i], each encode from encAt[i]): Y, Cb,
// Cr, then Y in each brightness band (0 when a band has too few). Luma is
// compared at the lumaGrainShare percentile of the grain's magnitude,
// chroma by its summed block deviation.
func planeRatios(ctx context.Context, src string, srcAt []float64, encs []string, encAt []float64,
	seconds float64) ([][6]float64, error) {
	width, height, err := frameSize(ctx, src)
	if err != nil {
		return nil, err
	}
	// planes 0-2: Y, Cb, Cr; 3-5: Y by brightness band
	type sums struct{ s, e [6]float64 }
	acc := make([]sums, len(encs))
	var blocks [6]int
	// luma: the grain's magnitudes, for its percentile (lumaGrainShare)
	srcHist := make([]grainHist, 4) // Y, then Y by band
	encHist := make([][]grainHist, len(encs))
	for k := range encHist {
		encHist[k] = make([]grainHist, 4)
	}
	for w := range srcAt {
		a, err := yuvFrames(ctx, src, srcAt[w], seconds, width, height)
		if err != nil {
			return nil, err
		}
		for k, enc := range encs {
			b, err := yuvFrames(ctx, enc, encAt[w], seconds, width, height)
			if err != nil {
				return nil, err
			}
			for f := range min(len(a), len(b)) {
				for p := range 3 {
					wd, ht, size := width, height, 32
					if p > 0 {
						wd, ht, size = width/2, height/2, 16
					}
					for _, bl := range flatBlocks(a[f][p], b[f][p], wd, ht, size) {
						slots := []int{p}
						if p == 0 {
							slots = append(slots, 3+bl.band)
						}
						for _, at := range slots {
							acc[k].s[at] += bl.src
							acc[k].e[at] += bl.enc
							if k == 0 {
								blocks[at]++
							}
						}
						if p == 0 {
							for _, h := range []int{0, 1 + bl.band} {
								if k == 0 {
									srcHist[h].add(a[f][0], wd, bl.left, bl.top, size)
								}
								encHist[k][h].add(b[f][0], wd, bl.left, bl.top, size)
							}
						}
					}
				}
			}
		}
	}
	out := make([][6]float64, len(encs))
	for p := range 6 {
		if blocks[p] < compareMinBlocks {
			if p < 3 {
				return nil, fmt.Errorf("plane %d: no flat blocks to compare", p)
			}
			continue // a band with too few blocks: 0, the luma's factor serves
		}
		for k := range encs {
			switch {
			case p == 0 || p >= 3: // luma: at the percentile
				h := 0
				if p >= 3 {
					h = p - 2
				}
				if src := srcHist[h].percentile(lumaGrainShare); src > 0 {
					out[k][p] = encHist[k][h].percentile(lumaGrainShare) / src
				}
			case acc[k].s[p] > 0:
				out[k][p] = acc[k].e[p] / acc[k].s[p]
			}
		}
	}
	return out, nil
}

// calibrationAt are the starts of the windows measured in a scene, spread
// evenly, and their length: calibrationSeconds, as many as fit (at most
// calibrationWindows), or the whole of a shorter scene.
func calibrationAt(s PassScene) ([]float64, float64) {
	length := s.End - s.Start
	if length <= calibrationSeconds {
		return []float64{s.Start}, length
	}
	n := min(calibrationWindows, int(length/calibrationSeconds))
	var at []float64
	for i := range n {
		at = append(at, s.Start+(float64(i)+0.5)*length/float64(n)-calibrationSeconds/2)
	}
	return at, calibrationSeconds
}

// calibrateScene finds the plane factors of one scene: its chunk without
// grain and with table (at its strength) written in, each plane against src
// over the same frames.
func calibrateScene(ctx context.Context, grav1synth, src, chunk, table string, s PassScene) (planeFactors, error) {
	f := noChange
	if seeded := seedChroma(table); seeded != table {
		table, f.Seeded = seeded, true
	}
	grained := strings.TrimSuffix(chunk, ".ivf") + ".calib.ivf"
	defer os.Remove(grained)
	if err := applyGrainTable(ctx, grav1synth, chunk, grained, table); err != nil {
		return f, err
	}
	srcAt, seconds := calibrationAt(s)
	var encAt []float64
	for _, t := range srcAt {
		encAt = append(encAt, t-s.Start)
	}
	r, err := planeRatios(ctx, src, srcAt, []string{chunk, grained}, encAt, seconds)
	if err != nil {
		return f, err
	}
	round := func(v float64) float64 { return math.Round(v*100) / 100 }
	luma := planeFactor(r[0][0], r[1][0])
	for b := range f.Luma {
		f.Luma[b] = round(luma)
		if r[0][3+b] > 0 || r[1][3+b] > 0 {
			f.Luma[b] = round(planeFactor(r[0][3+b], r[1][3+b]))
		}
	}
	f.Cb, f.Cr = round(planeFactor(r[0][1], r[1][1])), round(planeFactor(r[0][2], r[1][2]))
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
		made := fmt.Sprintf("v%d %s table %s", calibrationVersion, marker, hex.EncodeToString(sum[:8]))
		saved := filepath.Join(workDir, fmt.Sprintf("calib-%04d.json", s.ID))
		var memo savedCalibration
		f := noChange
		var note string
		if readJSON(saved, &memo) && memo.Made == made {
			f = memo.Factors
		} else {
			if s.End-s.Start < 1 {
				note = fmt.Sprintf("scene %d: too short to calibrate its grain, kept as tuned", s.ID)
			} else if f, err = calibrateScene(ctx, grav1synth, src, chunk, tables[s.ID], s); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				f = noChange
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
// and range of each factor.
func describeFactors(factors map[int]planeFactors) string {
	if len(factors) == 0 {
		return "grain calibration: no scene with grain"
	}
	names := []string{"luma dark", "luma mid", "luma bright", "Cb", "Cr"}
	var parts []string
	for i, name := range names {
		var v []float64
		for _, f := range factors {
			v = append(v, []float64{f.Luma[0], f.Luma[1], f.Luma[2], f.Cb, f.Cr}[i])
		}
		sort.Float64s(v)
		parts = append(parts, fmt.Sprintf("%s x%.2f (x%.2f-x%.2f)", name, v[len(v)/2], v[0], v[len(v)-1]))
	}
	return fmt.Sprintf("grain calibrated in %d scenes against the raw: %s", len(factors), strings.Join(parts, ", "))
}
