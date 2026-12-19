package profile

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"time"
)

// Crop is the black bars to cut off a film, in pixels from each edge.
// The encode otherwise keeps the source's exact frame; a crop is chosen
// only when it can never cut picture (see DetectCrop).
type Crop struct {
	Top    int `json:"top,omitempty"`
	Bottom int `json:"bottom,omitempty"`
	Left   int `json:"left,omitempty"`
	Right  int `json:"right,omitempty"`
}

// Zero reports no crop.
func (c Crop) Zero() bool { return c == Crop{} }

// Filter is the ffmpeg filter that cuts a picture the way the encode does
// ("" for none), so the raw can be compared with the encode frame by frame.
func (c Crop) Filter() string {
	if c.Zero() {
		return ""
	}
	return fmt.Sprintf("crop=iw-%d:ih-%d:%d:%d", c.Left+c.Right, c.Top+c.Bottom, c.Left, c.Top)
}

// HandBrakeArgs are HandBrake's options for the crop: none, or the custom
// crop (top:bottom:left:right).
func (c Crop) HandBrakeArgs() []string {
	if c.Zero() {
		return []string{"--crop-mode", "none"}
	}
	return []string{"--crop-mode", "custom", "--crop",
		fmt.Sprintf("%d:%d:%d:%d", c.Top, c.Bottom, c.Left, c.Right)}
}

// The samples of a crop detection: how many places, how long each is
// watched, how bright a pixel must be to count as picture, and the rules
// that keep a wrong crop out.
const (
	cropSamples = 20
	cropSeconds = 2
	cropLimit   = 24
	// cropMinSeen is how many of the samples must agree on the margins
	// the crop uses (within cropAgree pixels): a dark scene that looks
	// like bars is one sample, the true picture edge shows in several.
	cropMinSeen = 3
	cropAgree   = 2
	// cropMinPicture: a sample whose picture is under this share of the
	// frame in either direction is a black or nearly black frame, not a
	// measurement.
	cropMinPicture = 0.5
	// cropMinBars is the least worth cutting: 1% of the height or width.
	cropMinBarsPercent = 1
)

var cropLine = regexp.MustCompile(`crop=(\d+):(\d+):(\d+):(\d+)`)

// margins is the bars of one sample: pixels cut from each edge.
type margins struct{ top, bottom, left, right int }

// parseCropdetect reads the last crop= rectangle of cropdetect's output
// (it keeps the largest area seen with reset=0) as margins of a width x
// height frame. ok is false when there is none or it does not fit.
func parseCropdetect(output string, width, height int) (margins, bool) {
	found := cropLine.FindAllStringSubmatch(output, -1)
	if len(found) == 0 {
		return margins{}, false
	}
	last := found[len(found)-1]
	w, _ := strconv.Atoi(last[1])
	h, _ := strconv.Atoi(last[2])
	x, _ := strconv.Atoi(last[3])
	y, _ := strconv.Atoi(last[4])
	if w <= 0 || h <= 0 || x < 0 || y < 0 || x+w > width || y+h > height {
		return margins{}, false
	}
	return margins{top: y, bottom: height - y - h, left: x, right: width - x - w}, true
}

// chooseCrop merges the samples into the largest picture they all allow:
// the smallest bar on each edge, never cutting picture a sample shows. It
// returns the zero crop, with why, when the samples are too few, too
// disagreeing or the bars too small to be worth it.
func chooseCrop(samples []margins, width, height int) (Crop, string) {
	var usable []margins
	for _, m := range samples {
		if float64(width-m.left-m.right) >= cropMinPicture*float64(width) &&
			float64(height-m.top-m.bottom) >= cropMinPicture*float64(height) {
			usable = append(usable, m)
		}
	}
	if len(usable) < cropMinSeen {
		return Crop{}, fmt.Sprintf("crop: only %d of %d samples were usable, no crop", len(usable), len(samples))
	}
	edge := func(get func(margins) int) (int, int) {
		values := make([]int, len(usable))
		for i, m := range usable {
			values[i] = get(m)
		}
		sort.Ints(values)
		least := values[0]
		seen := 0
		for _, v := range values {
			if v-least <= cropAgree {
				seen++
			}
		}
		return least, seen
	}
	var crop Crop
	var seen [4]int
	crop.Top, seen[0] = edge(func(m margins) int { return m.top })
	crop.Bottom, seen[1] = edge(func(m margins) int { return m.bottom })
	crop.Left, seen[2] = edge(func(m margins) int { return m.left })
	crop.Right, seen[3] = edge(func(m margins) int { return m.right })
	// An edge the samples do not agree on is not cropped: a bar seen in
	// one sample only may be a dark scene.
	for i, p := range []*int{&crop.Top, &crop.Bottom, &crop.Left, &crop.Right} {
		if seen[i] < cropMinSeen {
			*p = 0
		}
		*p -= *p % 2 // even sizes: chroma is half the size
	}
	if 100*(crop.Top+crop.Bottom) < cropMinBarsPercent*height &&
		100*(crop.Left+crop.Right) < cropMinBarsPercent*width {
		return Crop{}, fmt.Sprintf("crop: bars under %d%% in %d samples, none cut", cropMinBarsPercent, len(usable))
	}
	return crop, fmt.Sprintf("crop: black bars top %d, bottom %d, left %d, right %d in %d of %d samples (the least any sample shows, so no picture is cut)",
		crop.Top, crop.Bottom, crop.Left, crop.Right, len(usable), len(samples))
}

// DetectCrop watches cropSamples places of the film and returns the crop
// that cuts only bars every sample agrees on, with the reason.
func DetectCrop(ctx context.Context, path string, duration float64, width, height int) (Crop, string, error) {
	var samples []margins
	for i := range cropSamples {
		if err := ctx.Err(); err != nil {
			return Crop{}, "", err
		}
		at := duration * (0.04 + 0.92*float64(i)/(cropSamples-1))
		out, err := runStderr(ctx, "ffmpeg", "-hide_banner", "-nostats",
			"-ss", strconv.FormatFloat(at, 'f', 2, 64), "-t", strconv.Itoa(cropSeconds),
			"-i", path, "-vf", fmt.Sprintf("cropdetect=limit=%d:round=2:reset=0", cropLimit),
			"-an", "-sn", "-f", "null", "-")
		if err != nil {
			continue // a failed sample is skipped
		}
		if m, ok := parseCropdetect(out, width, height); ok {
			samples = append(samples, m)
		}
	}
	crop, why := chooseCrop(samples, width, height)
	return crop, why, nil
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

// withCrop puts the crop filter in front of a filter chain.
func withCrop(crop Crop, chain string) string {
	if crop.Zero() {
		return chain
	}
	return crop.Filter() + "," + chain
}

// cropPrefix is the crop filter and a comma, or "" for none.
func cropPrefix(crop Crop) string {
	if crop.Zero() {
		return ""
	}
	return crop.Filter() + ","
}
