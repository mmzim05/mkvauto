package profile

import (
	"github.com/mmzim/mkvauto/internal/disk"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const idetLog = `[Parsed_idet_0 @ 0x1] Repeated Fields: Neither:     0 Top:     0 Bottom:     0
[Parsed_idet_0 @ 0x1] Single frame detection: TFF:     0 BFF:     0 Progressive:     0 Undetermined:     0
[Parsed_idet_0 @ 0x1] Multi frame detection: TFF:     0 BFF:     0 Progressive:     0 Undetermined:     0
[Parsed_idet_0 @ 0x2] Repeated Fields: Neither:   215 Top:    38 Bottom:    25
[Parsed_idet_0 @ 0x2] Single frame detection: TFF:   100 BFF:     0 Progressive:   100 Undetermined:   78
[Parsed_idet_0 @ 0x2] Multi frame detection: TFF:   274 BFF:     0 Progressive:     4 Undetermined:     0
`

func TestIdetsSummaryIsReadFromTheBlockWithFramesNotTheEmptyOne(t *testing.T) {
	combed, frames, repeated := parseIdet(idetLog)
	if combed != 274 || frames != 278 || repeated != 63 {
		t.Errorf("combed %v of %v, repeated %v; want 274 of 278, 63", combed, frames, repeated)
	}
	if c, f, r := parseIdet("nothing"); c+f+r != 0 {
		t.Error("a log with no summary must count nothing")
	}
}

func TestFilmWithAFieldRepeatedInOneFrameInFiveIsTelecinedNotInterlaced(t *testing.T) {
	telecined := &samples{lumas: []float64{.3}, combed: 274, combTotal: 278, repeated: 63}
	a := &Analysis{}
	telecined.summarize(a)
	if !a.Telecined || a.Interlaced {
		t.Errorf("telecined %v interlaced %v; want telecined only", a.Telecined, a.Interlaced)
	}
	video := &samples{lumas: []float64{.3}, combed: 90, combTotal: 90, repeated: 1}
	a = &Analysis{}
	video.summarize(a)
	if a.Telecined || !a.Interlaced {
		t.Errorf("video: telecined %v interlaced %v; want interlaced only", a.Telecined, a.Interlaced)
	}
	film := &samples{lumas: []float64{.3}, combed: 0, combTotal: 144}
	a = &Analysis{}
	film.summarize(a)
	if a.Telecined || a.Interlaced {
		t.Error("progressive film is neither")
	}
}

func TestATelecinedFilmGetsTheInverseTelecineStepNotJustDecombing(t *testing.T) {
	a := Typical(disk.DiscTypeDVD)
	a.Telecined, a.FPS = true, 29.97
	s := Select(a)
	if !s.Telecine || s.Deinterlace {
		t.Fatalf("telecine %v deinterlace %v", s.Telecine, s.Deinterlace)
	}
	args := strings.Join(s.Args(nil, nil, nil), " ")
	if !strings.Contains(args, "--detelecine --comb-detect --decomb") {
		t.Errorf("args lack the inverse telecine: %s", args)
	}
	if !strings.Contains(s.Class, "telecined") {
		t.Errorf("class %q", s.Class)
	}
	// The trial encodes use the same filters.
	if got := s.combArgs(); len(got) != 3 || got[0] != "--detelecine" {
		t.Errorf("combArgs %v", got)
	}
	plain := Select(Typical(disk.DiscTypeDVD))
	if len(plain.combArgs()) != 0 {
		t.Errorf("a progressive film got filters: %v", plain.combArgs())
	}
}

func TestADVDIsKeptAtItsOwnSizeAndNeverUpscaled(t *testing.T) {
	a := Typical(disk.DiscTypeDVD)
	s := Select(a)
	if s.MaxWidth != 720 || s.MaxHeight != 480 || !strings.HasPrefix(s.Class, "SD") {
		t.Errorf("max %dx%d class %q", s.MaxWidth, s.MaxHeight, s.Class)
	}
	if !strings.Contains(strings.Join(s.Reasons, "|"), "never upscaled") {
		t.Errorf("reasons do not say so: %v", s.Reasons)
	}
}

func TestMPEG2NoiseInFlatAreasIsNotKeptAsFilmGrain(t *testing.T) {
	a := &Analysis{Codec: "mpeg2video", Grain: Grain{Fine: 3.1, Coarse: 1.5, Blocking: 1.3}}
	classify(a, Hints{})
	if !a.CompressionNoise || a.GrainLevel != GrainNone {
		t.Fatalf("noise %v grain %q", a.CompressionNoise, a.GrainLevel)
	}
	a.Width, a.Height, a.FPS = 720, 480, 23.976
	s := Select(a)
	if strings.Contains(s.Options, "film-grain") {
		t.Errorf("grain synthesis for compression noise: %s", s.Options)
	}
	if !strings.Contains(strings.Join(s.Reasons, "|"), "compression noise") {
		t.Errorf("reasons: %v", s.Reasons)
	}
	// The same grain measure in a film that is not MPEG-2, or with no blocking, stays grain.
	for _, b := range []*Analysis{
		{Codec: "h264", Grain: Grain{Fine: 3.1, Blocking: 1.3}},
		{Codec: "mpeg2video", Grain: Grain{Fine: 3.1, Blocking: 1.02}},
	} {
		classify(b, Hints{})
		if b.CompressionNoise || b.GrainLevel != GrainMedium {
			t.Errorf("%+v taken for compression noise", b)
		}
	}
}

func TestBlockEdgesSteppingMoreThanTheInsideOfBlocksAreMeasured(t *testing.T) {
	const w, h = 64, 32
	flat := make([]uint16, w*h)
	blocky := make([]uint16, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			flat[y*w+x] = uint16(500 + x%2) // the same small step everywhere
			blocky[y*w+x] = uint16(500 + x%2 + 8*((x/blockSize)%2) + 8*((y/blockSize)%2))
		}
	}
	var a, b blocking
	a.add(flat, w, h)
	b.add(blocky, w, h)
	if r := a.ratio(); r < 0.9 || r > 1.1 {
		t.Errorf("a picture with no blocks measures %.2f, want about 1", r)
	}
	if r := b.ratio(); r < 1.5 {
		t.Errorf("a blocky picture measures %.2f, want well above %v", r, mpeg2BlockMin)
	}
	if (blocking{}).ratio() != 1 {
		t.Error("nothing measured must read as no blocking")
	}
}

// TestIdetTellsTelecineFromInterlacedVideoOnRealFrames runs the real ffmpeg
// on the same 3 s picture as progressive film, as 3:2 pulldown and as video.
func TestIdetTellsTelecineFromInterlacedVideoOnRealFrames(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	dir := t.TempDir()
	film := filepath.Join(dir, "film.mkv")
	ff := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("ffmpeg", append([]string{"-v", "error", "-y"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	ff("-f", "lavfi", "-i", "gradients=s=320x240:r=24000/1001:d=4:speed=0.02:nb_colors=3", "-c:v", "ffv1", film)
	telecined := filepath.Join(dir, "tele.mkv")
	ff("-i", film, "-vf", "telecine=pattern=23", "-c:v", "ffv1", telecined)
	video := filepath.Join(dir, "video.mkv")
	ff("-i", film, "-vf", "fps=30000/1001,interlace", "-c:v", "ffv1", video)
	for name, want := range map[string]struct{ combed, telecine bool }{
		film: {false, false}, telecined: {true, true}, video: {true, false}} {
		combed, frames, repeated := combStats(t.Context(), name, 0)
		if frames == 0 {
			t.Fatalf("%s: idet counted nothing", filepath.Base(name))
		}
		gotCombed := combed/frames > combedShare
		gotTelecine := gotCombed && repeated/frames >= telecineRepeatedShare
		if gotCombed != want.combed || gotTelecine != want.telecine {
			t.Errorf("%s: combed %.0f of %.0f, repeated %.0f: combed %v telecine %v, want %v",
				filepath.Base(name), combed, frames, repeated, gotCombed, gotTelecine, want)
		}
	}
}
