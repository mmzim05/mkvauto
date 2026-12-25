package profile

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mmzim/mkvauto/internal/tools"
)

// Phase 4 of the encoder tuning (#121, #123): the grain to add is the raw's
// grain minus what the finished encode still has, in size and in strength
// (owner, #123). Phase 2 saves each scene's grain as measured on the raw's
// flat blocks and how much of it the denoise removed (GrainRecord). Phase 4
// encodes the scene's denoised clip as the balanced preset would, measures
// the same blocks there, and writes the difference as an AV1 grain table:
// the texture (AR coefficients) from the difference of the autocovariances,
// the strength by brightness from the difference of the variances. The table
// is then played on the sample and what is still off is corrected.
//
// The way before this fitted the texture to raw minus denoised. The encode
// keeps part of the grain, mostly the coarse part, so coarse grain was added
// on top of coarse grain and the owner saw it too large and too strong.

const (
	grainSquare = 32 // pixels across, in each plane's own pixels
	grainLag    = 3  // the AR filter's reach in AV1's grain synthesis
	grainStride = 5  // every 5th frame: SVT-AV1's hierarchy is 16 frames, 5 shares no factor with it
	// grainCoefs is how many earlier pixels the filter reads: three rows of
	// seven above, three pixels to the left.
	grainCoefs = 2 * grainLag * (grainLag + 1)
	// grainMostPlaces and grainFewPlaces bound the blocks measured per plane.
	grainMostPlaces = 6000
	grainFewPlaces  = 60
	// grainRepeats is the correlation with the next measured frame from which
	// a block is picture, not grain (dropRepeating); its pattern is looked for
	// up to grainShift pixels away, for the picture moves.
	grainRepeats = 0.35
	grainShift   = 8
	// grainShapeLimit is the most a flat block's 4x4 cell means may vary (10
	// bit) once its shading is taken off, on the denoised clip.
	grainShapeLimit = 4.0
	grainRounds     = 4
	// A scene is measured in pieces of 2 s (grainPieces). The first frames
	// of each are left out: a temporal denoiser has not settled there.
	grainPieceFrames = 48
	grainWarmup      = 8
	grainMostPieces  = 6
)

// grainShare is how much of the raw's strength the film gets. The owner's eye
// set it on HA2 in motion (#123, #135): all of it was a little too strong, 85%
// with finer grain slightly too soft, 92% still a little too strong over the
// whole film.
const grainShare = 0.84

// grainLevels are the edges of the brightness bins (10-bit luma) the
// strength is measured in.
var grainLevels = [...]float64{0, 100, 150, 210, 280, 360, 460, 600, 1024}

const grainBins = len(grainLevels) - 1

// grainCov is a plane's grain autocovariance at 0-3 rows down and 6 pixels
// left to 6 right: all the AR fit needs.
type grainCov [grainLag + 1][4*grainLag + 1]float64

func (c *grainCov) at(dy, dx int) float64 {
	if dy < 0 {
		dy, dx = -dy, -dx
	}
	return c[dy][dx+2*grainLag]
}

// planeGrain is the grain of one plane over its blocks.
type planeGrain struct {
	Cov    grainCov           `json:"cov"`
	Var    [grainBins]float64 `json:"var"`   // variance by brightness
	Level  [grainBins]float64 `json:"level"` // mean luma of the bin's blocks
	Blocks [grainBins]int     `json:"blocks"`
}

func (p *planeGrain) variance() float64 { return p.Cov.at(0, 0) }

// scaled is the same grain at share of its strength.
func (p planeGrain) scaled(share float64) planeGrain {
	for dy := range p.Cov {
		for k := range p.Cov[dy] {
			p.Cov[dy][k] *= share * share
		}
	}
	for k := range p.Var {
		p.Var[k] *= share * share
	}
	return p
}

// area is the grain's size: the pixels that move together, 1 for plain noise.
// It reads low, for a block's shading is taken off before it is measured.
func (c *grainCov) area() float64 {
	if c.at(0, 0) <= 0 {
		return 1
	}
	sum := 0.0
	for dy := range c {
		for _, v := range c[dy] {
			if dy > 0 {
				v *= 2 // the rows above are the same as those below
			}
			sum += v
		}
	}
	return max(1, sum/c.at(0, 0))
}

// grainPlace is where a block was measured: the frame, the left and top
// pixel, and the luma there (10 bit).
type grainPlace [4]int

// GrainPiece is a stretch of the film, in frames.
type GrainPiece struct{ First, Frames int }

// GrainRecord is a scene's grain as phase 2 saves it.
type GrainRecord struct {
	Pieces []GrainPiece    `json:"pieces"`
	Raw    [3]planeGrain   `json:"raw"`
	Kept   [3]float64      `json:"kept"` // share of the raw's strength the denoise left
	Places [3][]grainPlace `json:"places"`
}

// detrendBasis are the constant, slopes and curves over a block, made
// orthonormal: a block's shading, which is not grain.
var detrendBasis = func() [6][grainSquare * grainSquare]float64 {
	var q [6][grainSquare * grainSquare]float64
	for y := range grainSquare {
		for x := range grainSquare {
			i := y*grainSquare + x
			u, v := float64(x)/grainSquare-0.5, float64(y)/grainSquare-0.5
			for k, f := range [6]float64{1, u, v, u * u, v * v, u * v} {
				q[k][i] = f
			}
		}
	}
	for k := range q {
		for j := range k {
			dot := 0.0
			for i := range q[k] {
				dot += q[k][i] * q[j][i]
			}
			for i := range q[k] {
				q[k][i] -= dot * q[j][i]
			}
		}
		n := 0.0
		for _, v := range q[k] {
			n += v * v
		}
		for i := range q[k] {
			q[k][i] /= math.Sqrt(n)
		}
	}
	return q
}()

type grainPixels [grainSquare * grainSquare]float64

// grainOf reads a block without its shading.
func grainOf(plane []uint16, width, left, top int, out *grainPixels) {
	for y := range grainSquare {
		row := plane[(top+y)*width+left:]
		for x := range grainSquare {
			out[y*grainSquare+x] = float64(row[x])
		}
	}
	for k := range detrendBasis {
		dot := 0.0
		for i, v := range out {
			dot += v * detrendBasis[k][i]
		}
		for i := range out {
			out[i] -= dot * detrendBasis[k][i]
		}
	}
}

// shapeOf is how much a block's 4x4 cell means vary: picture, not grain.
func shapeOf(b *grainPixels) float64 {
	sq := 0.0
	for cy := 0; cy < grainSquare; cy += 4 {
		for cx := 0; cx < grainSquare; cx += 4 {
			m := 0.0
			for y := cy; y < cy+4; y++ {
				for x := cx; x < cx+4; x++ {
					m += b[y*grainSquare+x]
				}
			}
			sq += m * m / 256
		}
	}
	return math.Sqrt(sq / (grainSquare * grainSquare / 16))
}

func (c *grainCov) add(b *grainPixels) {
	for dy := range c {
		for k := range c[dy] {
			dx := k - 2*grainLag
			sum := 0.0
			for y := 0; y+dy < grainSquare; y++ {
				for x := max(0, -dx); x < min(grainSquare, grainSquare-dx); x++ {
					sum += b[y*grainSquare+x] * b[(y+dy)*grainSquare+x+dx]
				}
			}
			n := (grainSquare - dy) * (grainSquare - max(dx, -dx))
			c[dy][k] += sum / float64(n)
		}
	}
}

func planeSize(plane, width, height int) (int, int) {
	if plane > 0 {
		return width / 2, height / 2
	}
	return width, height
}

// levelAt is the luma under a plane's block, which is what AV1 scales the
// grain by, for chroma too.
func levelAt(luma []uint16, width, plane, left, top int) float64 {
	size := grainSquare
	if plane > 0 {
		size, left, top = 2*size, 2*left, 2*top
	}
	sum := 0.0
	for y := top; y < top+size; y += 2 {
		for x := left; x < left+size; x += 2 {
			sum += float64(luma[y*width+x])
		}
	}
	return sum / float64(size*size/4)
}

// flatPlaces picks a plane's flat blocks on the denoised clip, whose grain
// is not in the way; when too few are flat, the flattest there are. The
// black bars and black itself have no grain and are left out.
func flatPlaces(frames [][3][]uint16, plane, width, height int) []grainPlace {
	type cand struct {
		grainPlace
		shape float64
	}
	var all []cand
	w, h := planeSize(plane, width, height)
	var b grainPixels
	for f := range frames {
		for top := 0; top+grainSquare <= h; top += grainSquare {
			for left := 0; left+grainSquare <= w; left += grainSquare {
				level := levelAt(frames[f][0], width, plane, left, top)
				if level < 68 || level > 930 {
					continue
				}
				grainOf(frames[f][plane], w, left, top, &b)
				all = append(all, cand{grainPlace{f, left, top, int(math.Round(level))}, shapeOf(&b)})
			}
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].shape < all[j].shape })
	n := sort.Search(len(all), func(i int) bool { return all[i].shape > grainShapeLimit })
	n = min(max(n, grainFewPlaces), len(all))
	// not only the flattest of many: an even pick of all that are flat
	var out []grainPlace
	step := max(1, float64(n)/grainMostPlaces)
	for at := 0.0; int(at) < n; at += step {
		out = append(out, all[int(at)].grainPlace)
	}
	return out
}

// dropRepeating leaves out the places whose pattern in the raw shows again in
// the piece's next measured frame. Grain is new in every frame; detail so fine
// that the denoiser took it for grain is not. Counted as grain it came back as
// noise: colour specks on the buildings of HA2 s388 (#123). lengths are the
// frames measured per piece. When nearly all repeat, the least repeating stay.
func dropRepeating(raw [][3][]uint16, lengths []int, plane, width, height int, places []grainPlace) []grainPlace {
	other := make([]int, len(raw)) // the frame to compare with; itself: none
	at := 0
	for _, n := range lengths {
		for i := range n {
			switch {
			case i+1 < n:
				other[at+i] = at + i + 1
			case i > 0:
				other[at+i] = at + i - 1
			default:
				other[at+i] = at + i
			}
		}
		at += n
	}
	w, h := planeSize(plane, width, height)
	type found struct {
		place  int
		repeat float64
	}
	all := make([]found, len(places))
	for i, q := range places {
		all[i].place = i
		if o := other[q[0]]; o != q[0] {
			all[i].repeat = repeatOf(raw[q[0]][plane], raw[o][plane], w, h, q[1], q[2])
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].repeat < all[j].repeat })
	n := sort.Search(len(all), func(i int) bool { return all[i].repeat >= grainRepeats })
	all = all[:min(max(n, grainFewPlaces), len(all))]
	sort.Slice(all, func(i, j int) bool { return all[i].place < all[j].place })
	out := make([]grainPlace, len(all))
	for i, f := range all {
		out[i] = places[f.place]
	}
	return out
}

// repeatOf is the best correlation of a's block at left, top with b around
// the same place.
func repeatOf(a, b []uint16, width, height, left, top int) float64 {
	const size = grainSquare + 2*grainShift
	var block [grainSquare * grainSquare]float64
	var around [size * size]float64
	highPass(a, width, height, left, top, grainSquare, block[:])
	highPass(b, width, height, left-grainShift, top-grainShift, size, around[:])
	mean, power := 0.0, 0.0
	for _, v := range block {
		mean += v / float64(len(block))
	}
	for i := range block {
		block[i] -= mean
		power += block[i] * block[i]
	}
	best := 0.0
	for dy := range 2*grainShift + 1 {
		for dx := range 2*grainShift + 1 {
			if x, y := left-grainShift+dx, top-grainShift+dy; x < 0 || y < 0 || x+grainSquare > width || y+grainSquare > height {
				continue
			}
			dot, sum, sq := 0.0, 0.0, 0.0
			for y := range grainSquare {
				row := around[(dy+y)*size+dx:][:grainSquare]
				for x, t := range block[y*grainSquare:][:grainSquare] {
					v := row[x]
					dot += t * v
					sum += v
					sq += v * v
				}
			}
			if d := power * (sq - sum*sum/float64(len(block))); d > 0 {
				best = max(best, dot/math.Sqrt(d))
			}
		}
	}
	return best
}

// highPass reads a square less the mean of the 13x13 pixels around each.
// Past the plane's edge its last pixel repeats.
func highPass(plane []uint16, width, height, left, top, size int, out []float64) {
	const r = 6
	n := size + 2*r
	sums := make([]float64, (n+1)*(n+1))
	at := func(x, y int) float64 {
		return float64(plane[min(max(y, 0), height-1)*width+min(max(x, 0), width-1)])
	}
	for y := range n {
		row := 0.0
		for x := range n {
			row += at(left-r+x, top-r+y)
			sums[(y+1)*(n+1)+x+1] = sums[y*(n+1)+x+1] + row
		}
	}
	const d = 2*r + 1
	for y := range size {
		for x := range size {
			m := sums[(y+d)*(n+1)+x+d] - sums[y*(n+1)+x+d] - sums[(y+d)*(n+1)+x] + sums[y*(n+1)+x]
			out[y*size+x] = at(left+x, top+y) - m/(d*d)
		}
	}
}

func binOf(level float64) int {
	for i := 1; i < grainBins; i++ {
		if level < grainLevels[i] {
			return i - 1
		}
	}
	return grainBins - 1
}

// measureGrain is a plane's grain at the given places.
func measureGrain(frames [][3][]uint16, plane, width, height int, places []grainPlace) planeGrain {
	var p planeGrain
	w, _ := planeSize(plane, width, height)
	var b grainPixels
	n := 0
	for _, at := range places {
		grainOf(frames[at[0]][plane], w, at[1], at[2], &b)
		p.Cov.add(&b)
		sq := 0.0
		for _, v := range b {
			sq += v * v
		}
		k := binOf(float64(at[3]))
		p.Var[k] += sq / float64(len(b))
		p.Level[k] += float64(at[3])
		p.Blocks[k]++
		n++
	}
	for dy := range p.Cov {
		for k := range p.Cov[dy] {
			p.Cov[dy][k] /= float64(max(n, 1))
		}
	}
	for k, c := range p.Blocks {
		if c > 0 {
			p.Var[k] /= float64(c)
			p.Level[k] /= float64(c)
		}
	}
	return p
}

// grainPieces spreads short pieces over a scene: one stretch misses how the
// shots of a long scene differ (HA2 s269: a table fitted on 4 s of it gave
// 100% of the grain there and 86% ten seconds earlier).
func grainPieces(scene Chunk) []GrainPiece {
	const whole = grainWarmup + grainPieceFrames
	n := min(max(1, scene.Frames/(2*grainPieceFrames)), grainMostPieces)
	if scene.Frames <= whole*n {
		return []GrainPiece{{scene.First, min(scene.Frames, whole)}}
	}
	var out []GrainPiece
	for i := range n {
		mid := float64(scene.Frames) * (float64(i) + 0.5) / float64(n)
		out = append(out, GrainPiece{scene.First + int(mid) - whole/2, whole})
	}
	return out
}

// grainFrames decodes a piece of path through filter: every grainStride-th
// frame after the warm-up (all from the start in a piece too short for it).
func grainFrames(ctx context.Context, path string, piece GrainPiece, fps float64, filter string, width, height int) ([][3][]uint16, error) {
	skip := grainWarmup
	if piece.Frames <= 2*grainWarmup {
		skip = 0
	}
	opts, filter := hwFilter(filter)
	vf := fmt.Sprintf("trim=end_frame=%d,select=gte(n\\,%d)*not(mod(n-%d\\,%d)),format=yuv420p10le", piece.Frames, skip, skip, grainStride)
	if filter != "" {
		vf = filter + "," + vf
	}
	args := append([]string{"-nostdin", "-v", "error"}, opts...)
	args = append(args, "-ss", g(math.Max(0, (float64(piece.First)-0.25)/fps)), "-i", path, "-map", "0:v:0", "-vf", vf,
		"-fps_mode", "passthrough", "-frames:v", fmt.Sprint((piece.Frames-skip+grainStride-1)/grainStride), "-f", "rawvideo", "-")
	out, err := run(ctx, encodeTimeout, "ffmpeg", args...)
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
	if want := (piece.Frames - skip + grainStride - 1) / grainStride; len(frames) != want {
		return nil, fmt.Errorf("%s from frame %d: %d frames to measure, want %d", filepath.Base(path), piece.First, len(frames), want)
	}
	return frames, nil
}

// RecordGrain is phase 2's part: the scene's grain in src, and what the
// denoise filter leaves of it.
func RecordGrain(ctx context.Context, src string, scene Chunk, fps float64, filter string) (GrainRecord, error) {
	rec := GrainRecord{Pieces: grainPieces(scene)}
	width, height, err := frameSize(ctx, src)
	if err != nil {
		return rec, err
	}
	var raw, den [][3][]uint16
	var lengths []int
	for _, p := range rec.Pieces {
		a, err := grainFrames(ctx, src, p, fps, "", width, height)
		if err != nil {
			return rec, err
		}
		b, err := grainFrames(ctx, src, p, fps, filter, width, height)
		if err != nil {
			return rec, err
		}
		raw, den = append(raw, a...), append(den, b...)
		lengths = append(lengths, len(a))
	}
	for p := range 3 {
		rec.Places[p] = dropRepeating(raw, lengths, p, width, height, flatPlaces(den, p, width, height))
		if len(rec.Places[p]) == 0 {
			continue // a black scene
		}
		rec.Raw[p] = measureGrain(raw, p, width, height, rec.Places[p])
		left := measureGrain(den, p, width, height, rec.Places[p])
		if v := rec.Raw[p].variance(); v > 0 {
			rec.Kept[p] = math.Sqrt(left.variance() / v)
		}
	}
	return rec, nil
}

// grainNeighbours are the pixels the AR filter reads, in the table's order.
var grainNeighbours = func() (out [grainCoefs][2]int) {
	i := 0
	for dy := -grainLag; dy <= 0; dy++ {
		for dx := -grainLag; dx <= grainLag; dx++ {
			if dy == 0 && dx == 0 {
				return
			}
			out[i] = [2]int{dy, dx}
			i++
		}
	}
	return
}()

// fitTexture is the AR filter whose grain has the autocovariance c (the
// Yule-Walker equations), as the table's integers, and its gain: how much
// stronger its grain is than the noise it filters. The ridge grows until
// the filter is a calm one: a difference of two measurements need not be the
// autocovariance of anything.
//
// The covariance reaches 6 pixels, so the equations leave open what the filter
// does beyond, and the answer was coarser than the grain: up to 9 times its
// area in the colours of HA2 s49, whose whole frame then changed its tint from
// frame to frame (#123). The filter is therefore shortened until its grain is
// no larger than area.
func fitTexture(c *grainCov, area float64) (coef [grainCoefs]int, gain float64) {
	for ridge := 1e-3; ridge < 100; ridge *= 3 {
		a := make([][]float64, grainCoefs)
		for i, u := range grainNeighbours {
			a[i] = make([]float64, grainCoefs+1)
			for j, v := range grainNeighbours {
				a[i][j] = c.at(u[0]-v[0], u[1]-v[1])
			}
			a[i][i] += ridge * c.at(0, 0)
			a[i][grainCoefs] = c.at(u[0], u[1])
		}
		x, ok := solveLinear(a)
		if !ok {
			continue
		}
		for i, v := range x {
			coef[i] = int(math.Round(v * 128))
			ok = ok && coef[i] >= -128 && coef[i] <= 127
		}
		if gain = textureGain(coef); !ok || gain >= 4 {
			continue
		}
		for reach := 0.98; textureArea(coef, gain) > area*1.05 && reach > 0.02; reach -= 0.02 {
			for i, v := range x {
				d := grainNeighbours[i]
				coef[i] = int(math.Round(v * 128 * math.Pow(reach, math.Hypot(float64(d[0]), float64(d[1])))))
			}
			gain = textureGain(coef)
		}
		return coef, gain
	}
	return [grainCoefs]int{}, 1 // plain noise
}

// textureArea is the size of a filter's grain, as grainCov.area.
func textureArea(coef [grainCoefs]int, gain float64) float64 {
	sum := 0
	for _, c := range coef {
		sum += c
	}
	if sum >= 128 {
		return math.Inf(1)
	}
	flat := 1 / (1 - float64(sum)/128) // how much stronger an even patch gets
	return flat * flat / (gain * gain)
}

// textureGain filters noise as AV1 does and reads how much stronger it is.
func textureGain(coef [grainCoefs]int) float64 {
	const size = 160
	rnd := rand.New(rand.NewSource(1))
	g := make([]float64, size*size)
	in, out, n := 0.0, 0.0, 0.0
	for y := range size {
		for x := range size {
			v := rnd.NormFloat64()
			e := v
			if y >= grainLag && x >= grainLag && x < size-grainLag {
				for i, d := range grainNeighbours {
					v += float64(coef[i]) / 128 * g[(y+d[0])*size+x+d[1]]
				}
			}
			if math.Abs(v) > 1e6 {
				return math.Inf(1)
			}
			g[y*size+x] = v
			if y > 16 && x > 16 && x < size-16 {
				in, out, n = in+e*e, out+v*v, n+1
			}
		}
	}
	return math.Sqrt(out / in)
}

// solveLinear solves the rows of a (each with its right side last).
func solveLinear(a [][]float64) ([]float64, bool) {
	n := len(a)
	for i := range n {
		p := i
		for r := i + 1; r < n; r++ {
			if math.Abs(a[r][i]) > math.Abs(a[p][i]) {
				p = r
			}
		}
		if math.Abs(a[p][i]) < 1e-12 {
			return nil, false
		}
		a[i], a[p] = a[p], a[i]
		for r := range n {
			if r != i {
				f := a[r][i] / a[i][i]
				for k := i; k <= n; k++ {
					a[r][k] -= f * a[i][k]
				}
			}
		}
	}
	x := make([]float64, n)
	for i := range x {
		x[i] = a[i][n] / a[i][i]
	}
	return x, true
}

// planeTable is one plane's part of a table: what is still to be added.
type planeTable struct {
	cov  grainCov           // the texture wanted
	area float64            // the largest its grain may be
	std  [grainBins]float64 // the strength wanted, by brightness
	coef [grainCoefs]int
	gain float64
}

// missing is the grain the encode lacks against the raw.
func missing(raw, enc *planeGrain) (t planeTable) {
	for dy := range t.cov {
		for k := range t.cov[dy] {
			t.cov[dy][k] = raw.Cov[dy][k] - enc.Cov[dy][k]
		}
	}
	for k := range t.std {
		t.std[k] = math.Sqrt(max(0, raw.Var[k]-enc.Var[k]))
	}
	return t
}

// correct moves the table by what its grain, played on the sample, still
// misses of the raw's.
func (t *planeTable) correct(raw, enc, played *planeGrain) {
	for dy := range t.cov {
		for k := range t.cov[dy] {
			t.cov[dy][k] += raw.Cov[dy][k] - played.Cov[dy][k]
		}
	}
	for k := range t.std {
		want, got := raw.Var[k]-enc.Var[k], played.Var[k]-enc.Var[k]
		if want > 0 && got > 0 {
			t.std[k] *= min(2, max(0.5, math.Sqrt(want/got)))
		}
	}
}

// grainTable writes the three planes as a table. raw has the bins' levels
// and block counts.
func grainTable(planes *[3]planeTable, raw *[3]planeGrain) string {
	// A strength s adds grain of 128 (the noise's deviation in 10 bit) times
	// the filter's gain times s, over 2^shift. A finer shift when a strong
	// grain needs more than the largest strength, 255.
	type point struct {
		level, strength float64
		blocks          int
	}
	var pts [3][]point
	most := 0.0
	for p := range planes {
		for k, std := range planes[p].std {
			if raw[p].Blocks[k] < grainFewPlaces/4 {
				continue // too few blocks to say: the curve runs on between its neighbours
			}
			s := std / (128 * planes[p].gain)
			most = max(most, s)
			at, n := math.Round(raw[p].Level[k]/4), raw[p].Blocks[k]
			// Two bins of a dark scene can round to one level, and AV1 wants
			// rising ones: they become one point, by their blocks.
			if i := len(pts[p]) - 1; i >= 0 && pts[p][i].level == at {
				q := &pts[p][i]
				q.strength = (q.strength*float64(q.blocks) + s*float64(n)) / float64(q.blocks+n)
				q.blocks += n
				continue
			}
			pts[p] = append(pts[p], point{at, s, n})
		}
	}
	if most == 0 {
		return ""
	}
	shift := 11
	for shift > 8 && most*math.Pow(2, float64(shift)) > 255 {
		shift--
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s\nE 0 %s 1 7391 1\n\tp 3 7 0 %d 0 1 128 192 256 128 192 256\n", grainTableHeader, grainTableEnd, shift)
	for p, name := range [3]string{"sY", "sCb", "sCr"} {
		list := pts[p]
		if len(list) == 0 {
			list = []point{{level: 0}, {level: 255}}
		}
		if list[0].level > 0 {
			list = append([]point{{level: 0, strength: list[0].strength}}, list...)
		}
		if last := list[len(list)-1]; last.level < 255 {
			list = append(list, point{level: 255, strength: last.strength})
		}
		fmt.Fprintf(&b, "\t%s %d", name, len(list))
		for _, q := range list {
			fmt.Fprintf(&b, " %d %d", int(q.level), int(min(255, math.Round(q.strength*math.Pow(2, float64(shift))))))
		}
		b.WriteString("\n")
	}
	for p, name := range [3]string{"cY", "cCb", "cCr"} {
		b.WriteString("\t" + name)
		for _, c := range planes[p].coef {
			fmt.Fprintf(&b, " %d", c)
		}
		if p > 0 {
			b.WriteString(" 0") // nothing taken over from the luma's grain
		}
		b.WriteString("\n")
	}
	return b.String()
}

// grainError is how far a plane's played grain is from the raw's: the size
// (the autocovariance) and the strength in each brightness bin, 0 the same.
func grainError(raw, played *planeGrain) float64 {
	v := raw.variance()
	if v <= 0 {
		return 0
	}
	size := 0.0
	for dy := range raw.Cov {
		for k := range raw.Cov[dy] {
			size += math.Abs(raw.Cov[dy][k]-played.Cov[dy][k]) / v
		}
	}
	strength, n := 0.0, 0
	for k, c := range raw.Blocks {
		if c >= grainFewPlaces/4 && raw.Var[k] > 0 {
			strength += float64(c) * math.Abs(math.Sqrt(played.Var[k]/raw.Var[k])-1)
			n += c
		}
	}
	return size/8 + strength/float64(max(n, 1))
}

// GrainSample is how phase 4 encodes a scene's pieces: as the film will be.
type GrainSample struct {
	Src    string
	FPS    float64
	Filter string // the scene's denoise ("": none)
	CRF    int    // the balanced preset's
	Encode EncoderCommand
	// Apply writes a table into an encode; nil: grav1synth.
	Apply   func(ctx context.Context, in, out, table string) error
	WorkDir string
}

// MissingGrain is phase 4 for one scene: it encodes the recorded pieces and
// returns the table that gives them the grain they lack of the raw's.
func MissingGrain(ctx context.Context, rec GrainRecord, s GrainSample) (SceneGrain, error) {
	if len(rec.Places[0]) == 0 {
		return SceneGrain{Reason: "nothing but black: no grain"}, nil
	}
	if s.WorkDir == "" {
		return SceneGrain{}, errors.New("the grain pass needs a work folder")
	}
	if s.Apply == nil {
		gs, err := tools.Grav1synth()
		if err != nil {
			return SceneGrain{}, fmt.Errorf("grain table: %w", err)
		}
		s.Apply = func(ctx context.Context, in, out, table string) error {
			return applyGrainTable(ctx, gs, in, out, table)
		}
	}
	if err := os.MkdirAll(s.WorkDir, 0o755); err != nil {
		return SceneGrain{}, err
	}
	width, height, err := frameSize(ctx, s.Src)
	if err != nil {
		return SceneGrain{}, err
	}
	sample := func(i int) string { return filepath.Join(s.WorkDir, fmt.Sprintf("piece-%d.ivf", i)) }
	played := filepath.Join(s.WorkDir, "played.ivf")
	defer os.Remove(played)
	for i, p := range rec.Pieces {
		defer os.Remove(sample(i))
		if err := PipeFrames(ctx, s.Src, p.First, p.Frames, s.FPS, s.Filter, s.Encode(s.CRF, sample(i))); err != nil {
			return SceneGrain{}, fmt.Errorf("encode the grain sample: %w", err)
		}
	}
	// measure reads the recorded places in the pieces, with table's grain
	measure := func(table string) (out [3]planeGrain, err error) {
		var frames [][3][]uint16
		for i, p := range rec.Pieces {
			path := sample(i)
			if table != "" {
				if err := s.Apply(ctx, path, played, table); err != nil {
					return out, err
				}
				path = played
			}
			f, err := grainFrames(ctx, path, GrainPiece{0, p.Frames}, s.FPS, "", width, height)
			if err != nil {
				return out, err
			}
			frames = append(frames, f...)
		}
		for p := range out {
			out[p] = measureGrain(frames, p, width, height, rec.Places[p])
		}
		return out, nil
	}
	enc, err := measure("")
	if err != nil {
		return SceneGrain{}, err
	}
	share := func(m *[3]planeGrain) string {
		var out [3]string
		for p := range out {
			out[p] = fmt.Sprintf("%.0f%%", 100*math.Sqrt(m[p].variance()/max(rec.Raw[p].variance(), 1e-9)))
		}
		return strings.Join(out[:], " / ")
	}
	// Each plane is corrected on its own and keeps its best round; a plane no
	// table brings nearer to the raw gets none.
	var planes, best [3]planeTable
	var want [3]planeGrain
	var off [3]float64
	for p := range planes {
		want[p] = rec.Raw[p].scaled(grainShare)
		planes[p] = missing(&want[p], &enc[p])
		planes[p].area = math.Inf(1)
		if p > 0 {
			// Colour grain is coarse, and AV1 cuts all of a frame's grain from
			// one small sample: too coarse, and the frame's tint jumps.
			planes[p].area = planes[p].cov.area()
		}
		off[p] = grainError(&want[p], &enc[p])
		best[p].gain = 1
	}
	kept := enc
	for range grainRounds {
		for p := range planes {
			planes[p].coef, planes[p].gain = fitTexture(&planes[p].cov, planes[p].area)
		}
		table := grainTable(&planes, &rec.Raw)
		if table == "" {
			break
		}
		got, err := measure(table)
		if err != nil {
			return SceneGrain{}, err
		}
		for p := range planes {
			if e := grainError(&want[p], &got[p]); e < off[p] {
				off[p], best[p], kept[p] = e, planes[p], got[p]
			}
			planes[p].correct(&want[p], &enc[p], &got[p])
		}
	}
	return SceneGrain{Table: grainTable(&best, &rec.Raw), Scale: 1, Loss: off[0],
		Kept: math.Sqrt(kept[0].variance() / max(rec.Raw[0].variance(), 1e-9)),
		Reason: fmt.Sprintf("of the source's grain (Y / Cb / Cr) the denoise left %.0f%% / %.0f%% / %.0f%% and the encode %s; with the table %s",
			100*rec.Kept[0], 100*rec.Kept[1], 100*rec.Kept[2], share(&enc), share(&kept))}, nil
}
