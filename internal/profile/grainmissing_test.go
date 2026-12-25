package profile

import (
	"context"
	"math"
	"math/rand"
	"os/exec"
	"strings"
	"testing"

	"github.com/mmzim/mkvauto/internal/tools"
)

// texturedNoise is a 10-bit 4:2:0 frame of mid grey with grain of the given
// texture and strength in each plane.
func texturedNoise(rnd *rand.Rand, w, h int, coef [grainCoefs]int, std float64) (out [3][]uint16) {
	gain := textureGain(coef)
	for p := range out {
		pw, ph := planeSize(p, w, h)
		g := make([]float64, pw*ph)
		out[p] = make([]uint16, pw*ph)
		for y := range ph {
			for x := range pw {
				v := rnd.NormFloat64()
				if y >= grainLag && x >= grainLag && x < pw-grainLag {
					for i, d := range grainNeighbours {
						v += float64(coef[i]) / 128 * g[(y+d[0])*pw+x+d[1]]
					}
				}
				g[y*pw+x] = v
				out[p][y*pw+x] = uint16(math.Round(512 + v*std/gain))
			}
		}
	}
	return out
}

// coarse is a texture of blobs about 3 pixels across.
var coarse = func() (c [grainCoefs]int) {
	for i, d := range grainNeighbours {
		switch d {
		case [2]int{0, -1}, [2]int{-1, 0}:
			c[i] = 80
		case [2]int{-1, -1}:
			c[i] = -50
		}
	}
	return c
}()

func TestTheTableHoldsTheRawsGrainLessTheEncodesInSizeAndStrength(t *testing.T) {
	const w, h = 640, 384
	rnd := rand.New(rand.NewSource(7))
	// the raw: fine grain of 12 and coarse grain of 9; the encode kept the coarse
	fine := [grainCoefs]int{}
	a, b := texturedNoise(rnd, w, h, fine, 12), texturedNoise(rnd, w, h, coarse, 9)
	raw := [3][]uint16{}
	for p := range raw {
		raw[p] = make([]uint16, len(a[p]))
		for i := range raw[p] {
			raw[p][i] = a[p][i] + b[p][i] - 512
		}
	}
	places := flatPlaces([][3][]uint16{b}, 0, w, h)
	if len(places) < grainFewPlaces {
		t.Fatalf("%d places", len(places))
	}
	r := measureGrain([][3][]uint16{raw}, 0, w, h, places)
	e := measureGrain([][3][]uint16{b}, 0, w, h, places)
	m := missing(&r, &e)
	coef, gain := fitTexture(&m.cov, math.Inf(1))
	for i, c := range coef {
		if c > 16 || c < -16 {
			t.Errorf("coefficient %d is %d: the missing grain is fine, not the raw's mix", i, c)
		}
	}
	if gain > 1.1 {
		t.Errorf("gain %.2f", gain)
	}
	if s := m.std[binOf(512)]; math.Abs(s-12) > 0.8 {
		t.Errorf("missing strength %.1f, want 12", s)
	}
}

// Fine detail that stays (or moves with the picture) is not grain (#123).
func TestDetailThatRepeatsIsNotMeasuredAsGrain(t *testing.T) {
	const w, h, grain = 640, 384, 6
	rnd := rand.New(rand.NewSource(11))
	detail := texturedNoise(rnd, w, h, coarse, 12)
	var raw [][3][]uint16
	for f := range 4 {
		px := texturedNoise(rnd, w, h, [grainCoefs]int{}, grain)
		for p := range px {
			pw, _ := planeSize(p, w, h)
			for i := range px[p] {
				// the middle half, moving 3 pixels a frame (what leaves the frame has no match)
				if x := i % pw; x >= pw/4 && x < pw*3/4 {
					px[p][i] += detail[p][i-x+(x+3*f)%pw] - 512
				}
			}
		}
		raw = append(raw, px)
	}
	for p := range 3 {
		pw, ph := planeSize(p, w, h)
		var places []grainPlace
		for f := range raw {
			for top := 0; top+grainSquare <= ph; top += grainSquare {
				for left := 0; left+grainSquare <= pw; left += grainSquare {
					places = append(places, grainPlace{f, left, top, 512})
				}
			}
		}
		kept := dropRepeating(raw, []int{2, 2}, p, w, h, places)
		if len(kept) < len(places)*3/10 {
			t.Errorf("plane %d: %d of %d places kept, want the part without detail", p, len(kept), len(places))
		}
		m := measureGrain(raw, p, w, h, kept)
		if s := math.Sqrt(m.variance()); math.Abs(s-grain) > 0.5 {
			t.Errorf("plane %d: grain %.1f, want %d", p, s, grain)
		}
		// a piece of one frame has nothing to compare with
		if n := len(dropRepeating(raw, []int{1, 1, 1, 1}, p, w, h, places)); n != len(places) {
			t.Errorf("plane %d: %d of %d places kept of single frames", p, n, len(places))
		}
	}
}

func TestFitTextureFindsTheGrainsOwnFilter(t *testing.T) {
	const w, h = 960, 640
	f := texturedNoise(rand.New(rand.NewSource(3)), w, h, coarse, 20)
	p := measureGrain([][3][]uint16{f}, 0, w, h, flatPlaces([][3][]uint16{f}, 0, w, h))
	coef, _ := fitTexture(&p.Cov, math.Inf(1))
	for i := range coef {
		if d := coef[i] - coarse[i]; d > 14 || d < -14 {
			t.Errorf("coefficient %d (%v): %d, want about %d", i, grainNeighbours[i], coef[i], coarse[i])
		}
	}
}

// Grain much wider than the filter sees must not become a tint of the frame (#123).
func TestTheTextureIsNoCoarserThanTheGrain(t *testing.T) {
	var c grainCov
	for dy := range c {
		for k := range c[dy] {
			c[dy][k] = math.Exp(-math.Hypot(float64(dy), float64(k-2*grainLag)) / 5)
		}
	}
	for _, area := range []float64{4, 15} {
		coef, gain := fitTexture(&c, area)
		if got := textureArea(coef, gain); got > area*1.05 || got < area/2 {
			t.Errorf("grain of area %.1f, want up to %.0f", got, area)
		}
	}
}

func TestAnEncodeThatKeptAllTheGrainGetsNone(t *testing.T) {
	const w, h = 640, 384
	f := texturedNoise(rand.New(rand.NewSource(5)), w, h, coarse, 10)
	var raw [3]planeGrain
	var planes [3]planeTable
	for p := range planes {
		raw[p] = measureGrain([][3][]uint16{f}, p, w, h, flatPlaces([][3][]uint16{f}, p, w, h))
		planes[p] = missing(&raw[p], &raw[p])
		planes[p].coef, planes[p].gain = fitTexture(&planes[p].cov, math.Inf(1))
	}
	if tbl := grainTable(&planes, &raw); tbl != "" {
		t.Errorf("want no table:\n%s", tbl)
	}
}

// A nearly black Moneyball scene had two bins at level 25 (24.5 and 25.5 in 8
// bit), and grav1synth refused the table (#140). The ends can meet a bin too.
func TestTheTablesBrightnessLevelsAlwaysRise(t *testing.T) {
	var raw [3]planeGrain
	var planes [3]planeTable
	raw[0].Level = [grainBins]float64{98.1024, 101.9332}
	raw[0].Blocks = [grainBins]int{100, 300}
	planes[0].std = [grainBins]float64{4, 8}
	raw[1].Level = [grainBins]float64{1, 1021}
	raw[1].Blocks = [grainBins]int{100, 100}
	planes[1].std = [grainBins]float64{4, 4}
	for p := range planes {
		planes[p].gain = 1
	}
	tbl := grainTable(&planes, &raw)
	// by blocks: (4*100 + 8*300) / 400 = 7, of 128, times 2^11
	for _, want := range []string{"sY 3 0 112 25 112 255 112\n", "sCb 2 0 64 255 64\n"} {
		if !strings.Contains(tbl, want) {
			t.Errorf("want %q in\n%s", want, tbl)
		}
	}
}

func TestGrainPiecesSpreadOverALongSceneAndStayInsideIt(t *testing.T) {
	for _, c := range []struct{ frames, pieces int }{{5, 1}, {40, 1}, {96, 1}, {240, 2}, {1073, 6}, {9000, 6}} {
		got := grainPieces(Chunk{First: 1000, Frames: c.frames})
		if len(got) != c.pieces {
			t.Errorf("%d frames: %v", c.frames, got)
		}
		end := 1000
		for _, p := range got {
			if p.First < end || p.Frames < 1 || p.First+p.Frames > 1000+c.frames {
				t.Errorf("%d frames: piece %v outside the scene or over another", c.frames, p)
			}
			end = p.First + p.Frames
		}
	}
}

// The real thing on a made film: noise that the encode smooths away comes
// back at grainShare of the raw's strength. (grav1synth cannot write tables into NTSC DVD sizes.)
func TestMissingGrainBringsAnEncodeBackToTheRawsGrain(t *testing.T) {
	for _, p := range []string{"ffmpeg", "ffprobe", "SvtAv1EncApp"} {
		if _, err := exec.LookPath(p); err != nil {
			t.Skip("no " + p)
		}
	}
	if _, err := tools.Grav1synth(); err != nil {
		t.Skip("no grav1synth")
	}
	ctx, dir := context.Background(), t.TempDir()
	src := dir + "/src.mkv"
	if _, err := run(ctx, encodeTimeout, "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=c=gray:s=960x540:r=24:d=2.5",
		"-vf", "format=yuv420p,noise=alls=14:allf=t,gblur=sigma=0.6", "-c:v", "ffv1", src); err != nil {
		t.Fatal(err)
	}
	filter := DefaultDenoisers[0].Filter(4)
	rec, err := RecordGrain(ctx, src, Chunk{Frames: 60}, 24, filter)
	if err != nil {
		t.Fatal(err)
	}
	got, err := MissingGrain(ctx, rec, GrainSample{Src: src, FPS: 24, Filter: filter, CRF: 30, Encode: SvtAv1App("", 10, nil), WorkDir: dir + "/w"})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Kept[0] > 0.8 || got.Kept < grainShare-0.1 || got.Kept > grainShare+0.1 || !strings.Contains(got.Table, "sY") {
		t.Errorf("denoise left %.2f, kept %.2f with the table: %s", rec.Kept[0], got.Kept, got.Reason)
	}
}
