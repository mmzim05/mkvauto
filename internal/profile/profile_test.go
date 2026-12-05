package profile

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/proc"
)

func settingsFor(a Analysis) Settings {
	classify(&a, Hints{})
	return Select(&a)
}

func TestSelectByPictureSize(t *testing.T) {
	cases := []struct {
		w, h int
		crf  float64
	}{{720, 480, crfSD}, {1920, 1080, crfHD}, {3840, 2160, crfUHD}, {3840, 1600, crfUHD}, {1920, 800, crfHD}}
	for _, c := range cases {
		s := settingsFor(Analysis{Width: c.w, Height: c.h, FPS: 24, Luma: 0.4, Grain: Grain{Fine: 0.1}})
		if s.Quality != c.crf {
			t.Errorf("%dx%d: CRF %v, want %v", c.w, c.h, s.Quality, c.crf)
		}
		if s.MaxWidth != c.w || s.MaxHeight != c.h {
			t.Errorf("%dx%d: encode size capped at %dx%d, want the source size (no upscaling)", c.w, c.h, s.MaxWidth, s.MaxHeight)
		}
	}
}

func TestSelectDarkAndGrainLowerCRF(t *testing.T) {
	base := settingsFor(Analysis{Width: 1920, Height: 1080, FPS: 24, Luma: 0.4, Grain: Grain{Fine: 0.1}})
	dark := settingsFor(Analysis{Width: 1920, Height: 1080, FPS: 24, Luma: 0.1, Dark: 0.8, Grain: Grain{Fine: 0.1}})
	grainy := settingsFor(Analysis{Width: 1920, Height: 1080, FPS: 24, Luma: 0.4, Grain: Grain{Fine: 5}})
	if dark.Quality >= base.Quality || grainy.Quality >= base.Quality {
		t.Errorf("CRF base %v dark %v grainy %v: dark and grainy films must get more bits", base.Quality, dark.Quality, grainy.Quality)
	}
	if !strings.Contains(dark.Options, "variance-boost-strength=3") {
		t.Errorf("dark options %q lack the stronger variance boost", dark.Options)
	}
	if strings.Contains(base.Options, "film-grain") {
		t.Errorf("clean film got grain synthesis: %q", base.Options)
	}
	if !strings.Contains(grainy.Options, "film-grain=") {
		t.Errorf("grainy film options %q lack grain synthesis", grainy.Options)
	}
}

func TestSelectAnimationIsNotRelaxed(t *testing.T) {
	live := settingsFor(Analysis{Width: 3840, Height: 2160, FPS: 24, Luma: 0.4, Grain: Grain{Fine: 0.1}})
	a := Analysis{Width: 3840, Height: 2160, FPS: 24, Luma: 0.4, Grain: Grain{Fine: 0.1}}
	classify(&a, Hints{Genres: []string{"Family", "animation"}})
	anim := Select(&a)
	if !a.Animated || !strings.Contains(anim.Class, "animation") {
		t.Fatalf("TMDB genre Animation not recognised: %+v", a)
	}
	if anim.Quality > live.Quality {
		t.Errorf("animation CRF %v is higher than live action %v: quality must not be relaxed", anim.Quality, live.Quality)
	}
	b := Analysis{Width: 3840, Height: 2160, Grain: Grain{Fine: 0.1}}
	classify(&b, Hints{})
	if b.Animated {
		t.Error("animation guessed without TMDB genres")
	}
}

func TestSelectInterlacedAndHDR(t *testing.T) {
	s := settingsFor(Analysis{Width: 720, Height: 480, FPS: 29.97, Interlaced: true, Luma: 0.4})
	if !s.Deinterlace || !strings.Contains(strings.Join(s.Args(nil, nil, nil), " "), "--decomb") {
		t.Errorf("interlaced DVD not deinterlaced: %+v", s)
	}
	dv := settingsFor(Analysis{Width: 3840, Height: 2160, Range: DolbyVision, Luma: 0.4})
	if !strings.Contains(strings.Join(dv.Reasons, " "), "Dolby Vision") {
		t.Errorf("Dolby Vision limit not explained: %v", dv.Reasons)
	}
	hfr := settingsFor(Analysis{Width: 1920, Height: 1080, FPS: 59.94, Luma: 0.4})
	if hfr.Quality != crfHD+1 {
		t.Errorf("60 fps CRF %v, want %v", hfr.Quality, crfHD+1)
	}
}

func TestArgs(t *testing.T) {
	s := Settings{Encoder: "svt_av1_10bit", Quality: 20, EncoderPreset: "4",
		Options: "film-grain=6", MaxWidth: 1920, MaxHeight: 1080}
	got := strings.Join(s.Args([]string{"eng", "fra"}, []string{"eng"}, nil), " ")
	for _, want := range []string{"-e svt_av1_10bit", "-q 20", "--encoder-preset 4",
		"--encopts film-grain=6", "--maxWidth 1920", "--aencoder copy",
		"--audio-lang-list eng,fra", "--subtitle-lang-list eng"} {
		if !strings.Contains(got, want) {
			t.Errorf("args %q lack %q", got, want)
		}
	}
	if strings.Contains(got, "--decomb") {
		t.Errorf("progressive film got deinterlacing: %q", got)
	}
}

func TestGrainLevelBoundaries(t *testing.T) {
	for fine, want := range map[float64]string{0: GrainNone, 0.49: GrainNone, 0.5: GrainLight,
		2.4: GrainLight, 2.5: GrainMedium, 4.4: GrainMedium, 4.5: GrainHeavy, 50: GrainHeavy} {
		if got := grainLevel(fine); got != want {
			t.Errorf("grainLevel(%v) = %s, want %s", fine, got, want)
		}
	}
}

func TestSamplePoints(t *testing.T) {
	if p := samplePoints(0); p != nil {
		t.Errorf("zero duration gave %v", p)
	}
	if p := samplePoints(30); len(p) != 1 || p[0] != 0 {
		t.Errorf("30 s clip gave %v, want one sample at the start", p)
	}
	p := samplePoints(7200)
	if len(p) != sampleCount || p[0] < 7200*0.07 || p[len(p)-1] > 7200*0.85 {
		t.Errorf("film samples %v: want %d between 8%% and 85%%", p, sampleCount)
	}
}

// makeClip writes a 4 s test clip with ffmpeg: a slow dark gradient (its
// 8-bit steps far apart, so they are not mistaken for grain) with optional
// noise, at the given brightness.
func makeClip(t *testing.T, name, filter string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name+".mkv")
	out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i",
		"gradients=s=640x360:d=4:r=24:c0=0x181818:c1=0x606060:speed=0:seed=7", "-vf", filter,
		"-pix_fmt", "yuv420p", "-c:v", "libx264", "-crf", "12", path).CombinedOutput()
	if err != nil {
		t.Fatalf("ffmpeg: %v: %s", err, out)
	}
	return path
}

func TestAnalyzeSeparatesGrainAndDarkness(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	clean := makeClip(t, "clean", "null")
	grainy := makeClip(t, "grainy", "noise=alls=25:allf=t+u")
	dark := makeClip(t, "dark", "lutyuv=y=val/8")

	ctx := context.Background()
	c, err := Analyze(ctx, clean, Hints{})
	if err != nil {
		t.Fatal(err)
	}
	g, err := Analyze(ctx, grainy, Hints{})
	if err != nil {
		t.Fatal(err)
	}
	d, err := Analyze(ctx, dark, Hints{})
	if err != nil {
		t.Fatal(err)
	}
	if g.Grain.Fine <= c.Grain.Fine*3 {
		t.Errorf("grain clean %.2f vs grainy %.2f: grain not told apart", c.Grain.Fine, g.Grain.Fine)
	}
	if g.GrainLevel == GrainNone || len(g.GrainClips) == 0 {
		t.Errorf("grainy clip classed as %s (grain %+v, clips %v)", g.GrainLevel, g.Grain, g.GrainClips)
	}
	if c.GrainLevel != GrainNone {
		t.Errorf("clean clip classed as %s (grain %+v)", c.GrainLevel, c.Grain)
	}
	if d.Luma >= c.Luma || d.Dark < 0.9 {
		t.Errorf("dark clip luma %.2f dark share %.2f vs clean luma %.2f", d.Luma, d.Dark, c.Luma)
	}
	if c.Width != 640 || c.Height != 360 || c.BitDepth != 8 || c.Range != SDR {
		t.Errorf("probe: %+v", c)
	}
}

func TestAnalyzeErrors(t *testing.T) {
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}
	if _, err := Analyze(context.Background(), filepath.Join(t.TempDir(), "missing.mkv"), Hints{}); err == nil {
		t.Error("missing file analyzed")
	}
	junk := filepath.Join(t.TempDir(), "junk.mkv")
	os.WriteFile(junk, []byte("not a video"), 0644)
	if _, err := Analyze(context.Background(), junk, Hints{}); err == nil {
		t.Error("junk file analyzed")
	}
}

func TestSelectClipIsSmallAndPlain(t *testing.T) {
	a := Analysis{Width: 3840, Height: 2160, FPS: 60, Luma: 0.1, Dark: 0.9, Grain: Grain{Fine: 6}, Range: HDR10, Clip: true}
	classify(&a, Hints{Clip: true})
	s := Select(&a)
	film := settingsFor(Analysis{Width: 3840, Height: 2160, FPS: 60, Luma: 0.1, Dark: 0.9, Grain: Grain{Fine: 6}})
	if s.Quality <= film.Quality {
		t.Errorf("clip CRF %v not higher than film CRF %v", s.Quality, film.Quality)
	}
	if strings.Contains(s.Options, "film-grain") {
		t.Errorf("clip got grain handling: %q", s.Options)
	}
	if !strings.HasPrefix(s.Class, "Clip, 4K") || s.MaxWidth != 3840 {
		t.Errorf("clip class %q, max width %d", s.Class, s.MaxWidth)
	}
}

func TestGrainingAnimationIsKept(t *testing.T) {
	a := Analysis{Width: 3840, Height: 2160, FPS: 24, Luma: 0.4, Grain: Grain{Fine: 3}}
	classify(&a, Hints{Genres: []string{"Animation"}})
	s := Select(&a)
	if !strings.Contains(s.Options, "film-grain=9:film-grain-denoise=0") {
		t.Errorf("animation with grain 3 got options %q, want grain synthesis kept", s.Options)
	}
	if !strings.Contains(s.Class, "medium grain") {
		t.Errorf("class %q does not name the grain", s.Class)
	}
}

func TestNextLevel(t *testing.T) {
	cases := []struct {
		tries []levelTry
		want  int
		ok    bool
	}{
		{[]levelTry{{10, 0.8, 0.3}}, 18, true},                                // too little: step up
		{[]levelTry{{10, 1.3, 0.3}}, 2, true},                                 // too much: step down
		{[]levelTry{{10, 0.8, 0.3}, {18, 0.95, 0.2}}, 26, true},               // better: go on
		{[]levelTry{{10, 0.8, 0.3}, {18, 1.1, 0.4}}, 2, true},                 // worse: other side
		{[]levelTry{{10, 0.8, 0.3}, {18, 1.1, 0.4}, {2, 0.6, 0.5}}, 14, true}, // halve
		{[]levelTry{{50, 0.5, 0.3}}, 42, true},                                // capped: down only
		{[]levelTry{{0, 1.2, 0.3}}, 8, true},                                  // none: try a little
	}
	for _, c := range cases {
		got, ok := nextLevel(c.tries)
		if got != c.want || ok != c.ok {
			t.Errorf("nextLevel(%v) = %d, %v, want %d, %v", c.tries, got, ok, c.want, c.ok)
		}
	}
	if got := withoutGrainOptions("a=1:film-grain=6:film-grain-denoise=0:b=2"); got != "a=1:b=2" {
		t.Errorf("withoutGrainOptions = %q", got)
	}
}

func TestGrainMeterSeesNoiseOnlyInPlainDarkAreas(t *testing.T) {
	const w, h = 256, 128
	frame := func(noise float64, texture bool) []uint16 {
		y := make([]uint16, w*h)
		seed := uint32(1)
		for i := range y {
			seed = seed*1664525 + 1013904223
			v := 250 + noise*(float64(seed>>16)/65535-0.5)*3.46 // uniform, std = noise
			if texture && (i/w/8+i%w/8)%2 == 0 {
				v += 120 // 8x8 checkerboard: detail, not grain
			}
			y[i] = uint16(v)
		}
		return y
	}
	var plain, clean grainMeter
	plain.add(frame(6, false), w, h)
	clean.add(frame(0, false), w, h)
	if g := plain.result(); g.Fine < 4 || g.Fine > 8 || g.Blocks == 0 {
		t.Errorf("noise std 6: measured %+v", g)
	}
	if g := clean.result(); g.Fine > 0.5 {
		t.Errorf("clean frame: measured %+v", g)
	}
}

func TestCommandKeepsCoreLimit(t *testing.T) {
	ctx := context.Background()
	if got := command(ctx, "ffmpeg", "-i", "x").Args; got[0] != "ffmpeg" {
		t.Errorf("no limit: %q", got)
	}
	if runtime.NumCPU() < 2 {
		t.Skip("needs 2 cores")
	}
	got := command(proc.WithLimits(ctx, proc.Limits{Cores: 1}), "ffmpeg",
		"-i", "x").Args
	if strings.Join(got, " ") != "taskset -c 0 ffmpeg -i x" {
		t.Errorf("one core: %q", got)
	}
}

func TestDetectFallsBackToTypicalDisc(t *testing.T) {
	steps := 0
	settings := Detect(context.Background(), "HandBrakeCLI",
		filepath.Join(t.TempDir(), "missing.mkv"), Hints{}, disk.DiscTypeUHD4K,
		func(string, float64) { steps++ })
	if steps == 0 || settings.MaxWidth != 3840 || len(settings.Reasons) == 0 ||
		!strings.HasPrefix(settings.Reasons[0], "inspection failed") {
		t.Errorf("fallback settings %+v after %d steps", settings, steps)
	}
}
