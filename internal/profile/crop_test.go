package profile

import (
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestCropdetectOutputBecomesTheBarsOfAFrame(t *testing.T) {
	out := "[Parsed_cropdetect_0] x1:0 x2:1919 crop=1920:800:0:140\n[Parsed_cropdetect_0] crop=1920:816:0:132\n"
	m, ok := parseCropdetect(out, 1920, 1080)
	if !ok || m != (margins{top: 132, bottom: 132, left: 0, right: 0}) {
		t.Fatalf("margins = %+v, %v; want the last rectangle's bars", m, ok)
	}
	if _, ok := parseCropdetect("nothing here", 1920, 1080); ok {
		t.Error("output with no crop gave margins")
	}
	if _, ok := parseCropdetect("crop=2000:800:0:0", 1920, 1080); ok {
		t.Error("a rectangle larger than the frame was accepted")
	}
}

func letterbox(top, bottom int) margins { return margins{top: top, bottom: bottom} }

func TestTheCropIsTheLargestPictureEverySampleAllows(t *testing.T) {
	// Scope bars of 140, with scenes that fill more of the frame (IMAX): the
	// smallest bar wins, so no picture is cut.
	samples := []margins{letterbox(140, 140), letterbox(140, 140), letterbox(140, 140),
		letterbox(140, 140), letterbox(20, 20), letterbox(20, 20), letterbox(20, 20)}
	crop, why := chooseCrop(samples, 1920, 1080)
	if crop != (Crop{Top: 20, Bottom: 20}) {
		t.Fatalf("crop = %+v (%s); want the 20 px bars of the widest scenes", crop, why)
	}
}

func TestADarkSceneThatLooksLikeBarsIsOutvoted(t *testing.T) {
	samples := []margins{letterbox(140, 140), letterbox(140, 140), letterbox(140, 140),
		letterbox(140, 140), letterbox(300, 280) /* a dark scene */, letterbox(140, 138)}
	crop, _ := chooseCrop(samples, 1920, 1080)
	if crop != (Crop{Top: 140, Bottom: 138}) {
		t.Fatalf("crop = %+v; want the bars most samples show", crop)
	}
}

func TestAnEdgeOnlyOneSampleShowsIsNotCut(t *testing.T) {
	samples := []margins{{top: 140, bottom: 140}, {top: 140, bottom: 140}, {top: 140, bottom: 140},
		{top: 140, bottom: 140, left: 60}, {top: 140, bottom: 140}}
	crop, _ := chooseCrop(samples, 1920, 1080)
	if crop.Left != 0 || crop.Top != 140 {
		t.Fatalf("crop = %+v; want the vertical bars and no left bar", crop)
	}
}

func TestTooFewUsableSamplesOrTinyBarsGiveNoCrop(t *testing.T) {
	if crop, why := chooseCrop([]margins{letterbox(140, 140), letterbox(140, 140)}, 1920, 1080); !crop.Zero() ||
		!strings.Contains(why, "usable") {
		t.Errorf("two samples gave %+v (%s)", crop, why)
	}
	black := []margins{letterbox(600, 400), letterbox(600, 400), letterbox(600, 400), letterbox(600, 400)}
	if crop, _ := chooseCrop(black, 1920, 1080); !crop.Zero() {
		t.Errorf("black frames gave %+v", crop)
	}
	tiny := []margins{letterbox(2, 2), letterbox(2, 2), letterbox(2, 2), letterbox(2, 2)}
	if crop, why := chooseCrop(tiny, 1920, 1080); !crop.Zero() || !strings.Contains(why, "none cut") {
		t.Errorf("2 px bars gave %+v (%s)", crop, why)
	}
}

func TestACropIsTheFiltersAndTheHandBrakeOptionsOfTheSameBars(t *testing.T) {
	c := Crop{Top: 140, Bottom: 138, Left: 2}
	if got := c.Filter(); got != "crop=iw-2:ih-278:2:140" {
		t.Errorf("filter = %q", got)
	}
	if got := strings.Join(c.HandBrakeArgs(), " "); got != "--crop-mode custom --crop 140:138:2:0" {
		t.Errorf("HandBrake args = %q", got)
	}
	if got := strings.Join((Crop{}).HandBrakeArgs(), " "); got != "--crop-mode none" {
		t.Errorf("no crop = %q", got)
	}
	if (Crop{}).Filter() != "" || withCrop(Crop{}, "fps=2") != "fps=2" {
		t.Error("no crop changed a filter chain")
	}
}

// bars makes a clip of a moving test picture padded with black bars.
func bars(t *testing.T, name string, size string, padW, padH, padY int) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	out, err := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i",
		"testsrc2=size="+size+":rate=24:duration=12", "-vf",
		"pad="+strconv.Itoa(padW)+":"+strconv.Itoa(padH)+":0:"+strconv.Itoa(padY)+":black", "-c:v", "libx264",
		"-pix_fmt", "yuv420p", path).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return path
}

func TestDetectCropFindsTheBarsOfARealClipAndLeavesAFullFrameAlone(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	letterboxed := bars(t, "scope.mp4", "640x272", 640, 360, 44) // 44 px bars top and bottom
	crop, why, err := DetectCrop(t.Context(), letterboxed, 12, 640, 360)
	if err != nil {
		t.Fatal(err)
	}
	if crop.Left != 0 || crop.Right != 0 || crop.Top < 40 || crop.Top > 44 || crop.Bottom < 40 || crop.Bottom > 44 {
		t.Fatalf("crop = %+v (%s); want about 44 px top and bottom", crop, why)
	}
	full := bars(t, "full.mp4", "640x360", 640, 360, 0)
	if crop, why, _ := DetectCrop(t.Context(), full, 12, 640, 360); !crop.Zero() {
		t.Fatalf("a full frame gave the crop %+v (%s)", crop, why)
	}
}
