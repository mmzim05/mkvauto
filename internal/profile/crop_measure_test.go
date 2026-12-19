package profile

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestAnEncodeThatCutTheBarsIsComparedWithTheRawCutTheSameWay runs the real
// ffmpeg: a letterboxed clip and its cropped re-encode must score the
// same picture as the whole, not fail on their different sizes.
func TestAnEncodeThatCutTheBarsIsComparedWithTheRawCutTheSameWay(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	if out, err := exec.Command("ffmpeg", "-hide_banner", "-filters").Output(); err != nil ||
		!strings.Contains(string(out), "libvmaf") {
		t.Skip("ffmpeg has no libvmaf")
	}
	raw := bars(t, "raw.mp4", "640x272", 640, 360, 44)
	crop := Crop{Top: 44, Bottom: 44}
	encoded := filepath.Join(t.TempDir(), "enc.mp4")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-y", "-i", raw, "-vf",
		crop.Filter(), "-c:v", "libx264", "-crf", "18", "-pix_fmt", "yuv420p", encoded).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if _, err := frameScores(t.Context(), raw, encoded, Crop{}, 1, 3); err == nil {
		t.Fatal("frames of different sizes were compared without the crop")
	}
	got, err := frameScores(t.Context(), raw, encoded, crop, 1, 3)
	if err != nil || got.vmaf < 90 {
		t.Fatalf("scores with the crop = %+v, %v; want a high VMAF", got, err)
	}
	if loss, err := structureErrorCropped(t.Context(), encoded, raw, crop, "-ss", "1", "-t", "2"); err != nil || loss > 0.1 {
		t.Fatalf("detail loss with the crop = %v, %v", loss, err)
	}
	if _, err := os.Stat(encoded); err != nil {
		t.Fatal(err)
	}
}
