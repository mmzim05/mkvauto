package encode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"strconv"
	"strings"
)

// Verification of a finished encode before its raw rip is deleted.
const (
	// verifyTolerance is how far the encode's length may be from the raw's.
	verifyTolerance = 1.0 // seconds
	// verifySeconds are decoded at each of verifySpots.
	verifySeconds = 3.0
)

// verifySpots are where the encode is decoded, as parts of its length:
// from the start to the end, so a cut or damaged stretch shows.
var verifySpots = []float64{0.02, 0.25, 0.5, 0.75, 1}

// probe is what ffprobe says about a file.
type probe struct {
	Format struct {
		Duration string `json:"duration"`
	} `json:"format"`
	Streams []struct {
		CodecType string `json:"codec_type"`
	} `json:"streams"`
}

func probeFile(ctx context.Context, path string) (probe, float64, error) {
	var p probe
	out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error",
		"-show_entries", "format=duration:stream=codec_type",
		"-of", "json", path).Output()
	if err != nil {
		return p, 0, fmt.Errorf("ffprobe %s: %w", path, err)
	}
	if err := json.Unmarshal(out, &p); err != nil {
		return p, 0, fmt.Errorf("ffprobe %s: %w", path, err)
	}
	duration, err := strconv.ParseFloat(p.Format.Duration, 64)
	if err != nil {
		return p, 0, fmt.Errorf("%s has no length", path)
	}
	return p, duration, nil
}

// VerifyEncode checks that encoded is a whole, playable copy of raw: the
// same length (within verifyTolerance), video and audio present, and
// ffmpeg decoding verifySeconds at each of verifySpots without an error.
// step names what it checks, for the card.
func VerifyEncode(ctx context.Context, raw, encoded string,
	step func(string, float64)) error {
	step("Checking the length", 0)
	_, rawLength, err := probeFile(ctx, raw)
	if err != nil {
		return err
	}
	p, length, err := probeFile(ctx, encoded)
	if err != nil {
		return err
	}
	if diff := math.Abs(length - rawLength); diff > verifyTolerance {
		return fmt.Errorf("the encode is %.1f s long, the raw %.1f s", length, rawLength)
	}
	kinds := map[string]bool{}
	for _, s := range p.Streams {
		kinds[s.CodecType] = true
	}
	if !kinds["video"] || !kinds["audio"] {
		return fmt.Errorf("the encode is missing its video or audio")
	}
	for i, spot := range verifySpots {
		at := math.Max(0, math.Min(spot*length, length-verifySeconds-1))
		step(fmt.Sprintf("Decoding spot %d of %d", i+1, len(verifySpots)),
			float64(i+1)/float64(len(verifySpots)+1)*100)
		cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error",
			"-ss", strconv.FormatFloat(at, 'f', 2, 64), "-i", encoded,
			"-t", strconv.FormatFloat(verifySeconds, 'f', 0, 64),
			"-map", "0:v:0", "-map", "0:a", "-f", "null", "-")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		runErr := cmd.Run()
		if runErr != nil || stderr.Len() > 0 {
			line, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n")
			return errors.Join(fmt.Errorf("decoding at %.0f s failed: %s", at, line),
				runErr)
		}
	}
	step("Encode checked", 100)
	return nil
}
