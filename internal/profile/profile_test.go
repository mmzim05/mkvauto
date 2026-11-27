package profile

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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
		s := settingsFor(Analysis{Width: c.w, Height: c.h, FPS: 24, Luma: 0.4, Noise: 0.1})
		if s.Quality != c.crf {
			t.Errorf("%dx%d: CRF %v, want %v", c.w, c.h, s.Quality, c.crf)
		}
		if s.MaxWidth != c.w || s.MaxHeight != c.h {
			t.Errorf("%dx%d: encode size capped at %dx%d, want the source size (no upscaling)", c.w, c.h, s.MaxWidth, s.MaxHeight)
		}
	}
}

func TestSelectDarkAndGrainLowerCRF(t *testing.T) {
	base := settingsFor(Analysis{Width: 1920, Height: 1080, FPS: 24, Luma: 0.4, Noise: 0.1})
	dark := settingsFor(Analysis{Width: 1920, Height: 1080, FPS: 24, Luma: 0.1, Dark: 0.8, Noise: 0.1})
	grainy := settingsFor(Analysis{Width: 1920, Height: 1080, FPS: 24, Luma: 0.4, Noise: 5})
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
	live := settingsFor(Analysis{Width: 3840, Height: 2160, FPS: 24, Luma: 0.4, Noise: 0.1})
	a := Analysis{Width: 3840, Height: 2160, FPS: 24, Luma: 0.4, Noise: 0.1}
	classify(&a, Hints{Genres: []string{"Family", "animation"}})
	anim := Select(&a)
	if !a.Animated || !strings.Contains(anim.Class, "animation") {
		t.Fatalf("TMDB genre Animation not recognised: %+v", a)
	}
	if anim.Quality > live.Quality {
		t.Errorf("animation CRF %v is higher than live action %v: quality must not be relaxed", anim.Quality, live.Quality)
	}
	b := Analysis{Width: 3840, Height: 2160, Noise: 0.1}
	classify(&b, Hints{})
	if b.Animated {
		t.Error("animation guessed without TMDB genres")
	}
}

func TestSelectInterlacedAndHDR(t *testing.T) {
	s := settingsFor(Analysis{Width: 720, Height: 480, FPS: 29.97, Interlaced: true, Luma: 0.4})
	if !s.Deinterlace || !strings.Contains(strings.Join(s.Args(nil, nil), " "), "--decomb") {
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
	got := strings.Join(s.Args([]string{"eng", "fra"}, []string{"eng"}), " ")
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
	for noise, want := range map[float64]string{0: GrainNone, 0.79: GrainNone, 0.8: GrainLight,
		1.9: GrainLight, 2: GrainMedium, 3.9: GrainMedium, 4: GrainHeavy, 50: GrainHeavy} {
		if got := grainLevel(noise); got != want {
			t.Errorf("grainLevel(%v) = %s, want %s", noise, got, want)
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

// makeClip writes a 4 s test clip with ffmpeg: a gradient with optional
// noise, at the given brightness.
func makeClip(t *testing.T, name, filter string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name+".mkv")
	out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i",
		"gradients=s=640x360:d=4:r=24:c0=gray:c1=white:speed=0:seed=7", "-vf", filter,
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
	if g.Noise <= c.Noise*3 {
		t.Errorf("noise clean %.2f vs grainy %.2f: grain not told apart", c.Noise, g.Noise)
	}
	if g.GrainLevel == GrainNone {
		t.Errorf("grainy clip classed as %s (noise %.2f)", g.GrainLevel, g.Noise)
	}
	if c.GrainLevel != GrainNone {
		t.Errorf("clean clip classed as %s (noise %.2f)", c.GrainLevel, c.Noise)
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
	a := Analysis{Width: 3840, Height: 2160, FPS: 60, Luma: 0.1, Dark: 0.9, Noise: 6, Range: HDR10, Clip: true}
	classify(&a, Hints{Clip: true})
	s := Select(&a)
	film := settingsFor(Analysis{Width: 3840, Height: 2160, FPS: 60, Luma: 0.1, Dark: 0.9, Noise: 6})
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
