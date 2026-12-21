package profile

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"time"
)

// XPSNR (ffmpeg's xpsnr filter, the extended perceptually weighted PSNR) is
// a second picture measure next to VMAF, which can hide softness. It is read
// from the same pairs of clips, on the whole clip or a stretch of it, so its
// cost is one more fast pass over the trial clips.
//
// Reading: dB of the luma-heavy weighted score, higher is closer to the raw;
// an identical picture is infinite, which xpsnrCap stands for.
const xpsnrCap = 100.0

var xpsnrLine = regexp.MustCompile(`XPSNR\s+y:\s*(\S+)\s+u:\s*(\S+)\s+v:\s*(\S+)`)

// xpsnrOf is the XPSNR of dist against ref in dB: luma weighted four times
// the chroma, as the filter's own average does. With seconds > 0 only that
// stretch from at is compared.
func xpsnrOf(ctx context.Context, ref, dist string, at, seconds float64) (float64, error) {
	graph := "[0:v]setpts=N/FRAME_RATE/TB,format=yuv420p10le[d];" +
		"[1:v]setpts=N/FRAME_RATE/TB,format=yuv420p10le[r];" +
		"[d][r]xpsnr"
	args := []string{"-hide_banner", "-nostats", "-v", "info"}
	if seconds > 0 {
		start, length := strconv.FormatFloat(at, 'f', 2, 64), strconv.FormatFloat(seconds, 'f', 2, 64)
		args = append(args, "-ss", start, "-t", length, "-i", dist, "-ss", start, "-t", length, "-i", ref)
	} else {
		args = append(args, "-i", dist, "-i", ref)
	}
	args = append(args, "-lavfi", graph, "-fps_mode", "passthrough", "-f", "null", "-")
	out, err := runStderr(ctx, "ffmpeg", args...)
	if err != nil {
		return 0, fmt.Errorf("measure XPSNR: %w", err)
	}
	return parseXPSNR(out)
}

// parseXPSNR reads the filter's summary line from ffmpeg's log.
func parseXPSNR(log string) (float64, error) {
	matches := xpsnrLine.FindAllStringSubmatch(log, -1)
	if len(matches) == 0 {
		return 0, fmt.Errorf("no XPSNR line in the log")
	}
	last := matches[len(matches)-1]
	var values [3]float64
	for i := range values {
		v, err := strconv.ParseFloat(last[i+1], 64)
		if err != nil || math.IsNaN(v) {
			return 0, fmt.Errorf("read XPSNR %q", last[i+1])
		}
		values[i] = math.Min(v, xpsnrCap)
	}
	return (4*values[0] + values[1] + values[2]) / 6, nil
}

// runStderr runs a program and returns what it wrote to stderr, where
// ffmpeg's filters report.
func runStderr(ctx context.Context, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := command(ctx, name, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	return stderr.String(), nil
}
