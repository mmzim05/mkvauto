package encode

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
)

// testMovie makes a short movie with video and audio, seconds long.
func testMovie(t *testing.T, name string, seconds string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	out, err := exec.Command("ffmpeg", "-v", "error",
		"-f", "lavfi", "-i", "testsrc=size=160x90:rate=24:duration="+seconds,
		"-f", "lavfi", "-i", "sine=duration="+seconds,
		"-c:v", "libx264", "-c:a", "aac", path).CombinedOutput()
	if err != nil {
		t.Fatalf("make test movie: %v %s", err, out)
	}
	return path
}

func TestVerifyEncode(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	raw := testMovie(t, "raw.mkv", "20")
	good := testMovie(t, "good.mkv", "20")
	short := testMovie(t, "short.mkv", "15")
	step := func(string, float64) {}
	if err := VerifyEncode(context.Background(), raw, good, step); err != nil {
		t.Fatalf("good encode: %v", err)
	}
	if err := VerifyEncode(context.Background(), raw, short, step); err == nil {
		t.Fatal("a shorter encode passed")
	}
}
