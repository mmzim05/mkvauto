// Package profile inspects a ripped movie and picks encoder settings for it.
//
// Analyze measures the file (ffprobe for the format, ffmpeg on a dozen
// short samples for brightness and grain) and classifies it. Select turns
// that classification into HandBrake settings with a table of rules, each
// with a stated reason, so the result is explainable and easy to tune.
package profile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Dynamic range of the video.
const (
	SDR         = "sdr"
	HDR10       = "hdr10"
	HLG         = "hlg"
	DolbyVision = "dolby-vision"
)

// Grain levels, from the measured high-frequency noise in flat areas.
const (
	GrainNone   = "none"
	GrainLight  = "light"
	GrainMedium = "medium"
	GrainHeavy  = "heavy"
)

// Analysis is what was measured and inferred about one movie file.
type Analysis struct {
	Width    int     `json:"width"`
	Height   int     `json:"height"`
	BitDepth int     `json:"bit_depth"`
	FPS      float64 `json:"fps"`
	Duration float64 `json:"duration_seconds"`
	Codec    string  `json:"codec"`

	// Interlaced is true when the sampled frames show combing.
	Interlaced bool   `json:"interlaced"`
	Range      string `json:"range"` // sdr, hdr10, hlg or dolby-vision

	// Animated comes from TMDB's genres; without them it is not guessed.
	Animated bool `json:"animated"`
	// Clip is set for loose recordings; see Hints.Clip.
	Clip bool `json:"clip,omitempty"`

	// Luma is the mean brightness (0..1) over the samples; Dark is the
	// share of samples whose mean brightness is below darkLuma.
	Luma float64 `json:"luma"`
	Dark float64 `json:"dark_share"`
	// Noise is the median high-frequency residual in flat areas (0..1000
	// scale, so 1 means 0.1% of full range); GrainLevel buckets it.
	Noise      float64 `json:"noise"`
	GrainLevel string  `json:"grain"`

	Samples int `json:"samples"`
}

// Hints are facts from outside the file.
type Hints struct {
	// Genres are TMDB genre names ("Animation", "Horror", ...).
	Genres []string
	// Clip marks a loose recording (game capture, phone video) where saving
	// space matters more than archival fidelity to film grain.
	Clip bool
}

const (
	sampleCount   = 12
	sampleSeconds = 6
	darkLuma      = 0.18
)

// Analyze measures the movie at path. A failed sample is skipped; it only
// fails when nothing could be measured.
func Analyze(ctx context.Context, path string, hints Hints) (*Analysis, error) {
	a, err := probe(ctx, path)
	if err != nil {
		return nil, err
	}
	var lumas, noises []float64
	var combed, combTotal float64
	for _, at := range samplePoints(a.Duration) {
		s, err := measure(ctx, path, at, a)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}
		lumas = append(lumas, s.luma)
		noises = append(noises, s.noise)
		combed += s.combed
		combTotal += s.frames
	}
	if len(lumas) == 0 {
		return nil, errors.New("could not measure any part of the movie")
	}
	a.Samples = len(lumas)
	a.Luma = mean(lumas)
	dark := 0
	for _, l := range lumas {
		if l < darkLuma {
			dark++
		}
	}
	a.Dark = float64(dark) / float64(len(lumas))
	a.Noise = median(noises)
	a.Interlaced = combTotal > 0 && combed/combTotal > 0.3
	classify(a, hints)
	return a, nil
}

// classify fills the fields derived from the measurements and hints.
func classify(a *Analysis, hints Hints) {
	a.GrainLevel = grainLevel(a.Noise)
	a.Clip = hints.Clip
	for _, g := range hints.Genres {
		if strings.EqualFold(g, "Animation") {
			a.Animated = true
		}
	}
}

func grainLevel(noise float64) string {
	switch {
	case noise < 0.8:
		return GrainNone
	case noise < 2.0:
		return GrainLight
	case noise < 4.0:
		return GrainMedium
	default:
		return GrainHeavy
	}
}

// samplePoints spreads the samples over the film, skipping the opening
// logos and the credits.
func samplePoints(duration float64) []float64 {
	if duration <= 0 {
		return nil
	}
	if duration < sampleCount*sampleSeconds*2 {
		return []float64{0} // a clip: one pass over the start
	}
	start, end := duration*0.08, duration*0.85
	step := (end - start) / float64(sampleCount)
	points := make([]float64, sampleCount)
	for i := range points {
		points[i] = start + step*float64(i)
	}
	return points
}

type ffprobeOut struct {
	Streams []struct {
		CodecType     string `json:"codec_type"`
		CodecName     string `json:"codec_name"`
		Width         int    `json:"width"`
		Height        int    `json:"height"`
		PixFmt        string `json:"pix_fmt"`
		BitsPerRaw    string `json:"bits_per_raw_sample"`
		ColorTransfer string `json:"color_transfer"`
		AvgFrameRate  string `json:"avg_frame_rate"`
		SideDataList  []struct {
			Type string `json:"side_data_type"`
		} `json:"side_data_list"`
	} `json:"streams"`
	Format struct {
		Duration string `json:"duration"`
	} `json:"format"`
}

func probe(ctx context.Context, path string) (*Analysis, error) {
	out, err := run(ctx, 30*time.Second, "ffprobe", "-v", "error",
		"-select_streams", "v:0", "-show_streams", "-show_format",
		"-of", "json", path)
	if err != nil {
		return nil, fmt.Errorf("ffprobe: %w", err)
	}
	var p ffprobeOut
	if err := json.Unmarshal(out, &p); err != nil {
		return nil, err
	}
	if len(p.Streams) == 0 {
		return nil, errors.New("no video stream")
	}
	s := p.Streams[0]
	a := &Analysis{Width: s.Width, Height: s.Height, Codec: s.CodecName,
		BitDepth: bitDepth(s.PixFmt, s.BitsPerRaw), FPS: frameRate(s.AvgFrameRate),
		Range: SDR}
	a.Duration, _ = strconv.ParseFloat(p.Format.Duration, 64)
	switch s.ColorTransfer {
	case "smpte2084":
		a.Range = HDR10
	case "arib-std-b67":
		a.Range = HLG
	}
	for _, sd := range s.SideDataList {
		if strings.Contains(sd.Type, "DOVI") || strings.Contains(sd.Type, "Dolby Vision") {
			a.Range = DolbyVision
		}
	}
	return a, nil
}

func bitDepth(pixFmt, raw string) int {
	if n, err := strconv.Atoi(raw); err == nil && n > 0 {
		return n
	}
	switch {
	case strings.Contains(pixFmt, "12le"), strings.Contains(pixFmt, "12be"):
		return 12
	case strings.Contains(pixFmt, "10le"), strings.Contains(pixFmt, "10be"):
		return 10
	}
	return 8
}

func frameRate(rate string) float64 {
	num, den, ok := strings.Cut(rate, "/")
	if !ok {
		f, _ := strconv.ParseFloat(rate, 64)
		return f
	}
	n, _ := strconv.ParseFloat(num, 64)
	d, _ := strconv.ParseFloat(den, 64)
	if d == 0 {
		return 0
	}
	return math.Round(n/d*1000) / 1000
}

type sample struct {
	luma, noise, combed, frames float64
}

// measure decodes sampleSeconds of video at the given offset at 2 frames a
// second and reads its statistics. The noise value is the median of the
// difference between each frame and a blurred copy of itself: edges are a
// small share of pixels, so the median is what the flat areas look like,
// which is where grain shows.
func measure(ctx context.Context, path string, at float64, a *Analysis) (sample, error) {
	scale := float64(int(1)<<a.BitDepth - 1)
	// Edges and real detail give big differences; flat-area noise gives
	// small ones. Zeroing everything above 4% of full range leaves the noise.
	edge := int(scale * 0.04)
	graph := "[0:v]fps=2,split=2[l][n];" +
		"[l]signalstats,metadata=print:key=lavfi.signalstats.YAVG:file=-[o1];" +
		"[n]split[n1][n2];[n2]gblur=sigma=1.2[nb];[n1][nb]blend=all_mode=difference,lutyuv=y='if(gt(val,%d),0,val)',signalstats,metadata=print:key=lavfi.signalstats.YAVG:file=%s[o2]"
	// Both brightness and noise are YAVG, so noise goes to its own file.
	noiseFile, err := os.CreateTemp("", "mkvauto-noise-*.txt")
	if err != nil {
		return sample{}, err
	}
	noiseFile.Close()
	defer os.Remove(noiseFile.Name())
	graph = fmt.Sprintf(graph, edge, noiseFile.Name())
	args := []string{"-v", "error", "-ss", strconv.FormatFloat(at, 'f', 2, 64),
		"-t", strconv.Itoa(sampleSeconds), "-i", path, "-an", "-sn", "-dn",
		"-filter_complex", graph}
	for _, label := range []string{"o1", "o2"} {
		args = append(args, "-map", "["+label+"]", "-f", "null", "-")
	}
	out, err := run(ctx, 2*time.Minute, "ffmpeg", args...)
	if err != nil {
		return sample{}, err
	}
	var luma, noise []float64
	for _, line := range strings.Split(string(out), "\n") {
		key, val, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		f, err := strconv.ParseFloat(val, 64)
		if err != nil {
			continue
		}
		switch {
		case strings.HasSuffix(key, "signalstats.YAVG"):
			luma = append(luma, f/scale)
		}
	}
	if data, err := os.ReadFile(noiseFile.Name()); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if _, val, ok := strings.Cut(strings.TrimSpace(line), "YAVG="); ok {
				if f, err := strconv.ParseFloat(val, 64); err == nil {
					noise = append(noise, f/scale*1000)
				}
			}
		}
	}
	if len(luma) == 0 || len(noise) == 0 {
		return sample{}, errors.New("no frames measured")
	}
	// Combing: idet counts frames by type; its totals are in the log, so
	// read them separately (cheap, short).
	combed, frames := combStats(ctx, path, at)
	return sample{luma: mean(luma), noise: mean(noise),
		combed: combed, frames: frames}, nil
}

// combStats runs idet over the sample and returns interlaced and total
// frame counts.
func combStats(ctx context.Context, path string, at float64) (combed, frames float64) {
	cmd := exec.CommandContext(ctx, "ffmpeg", "-hide_banner", "-ss",
		strconv.FormatFloat(at, 'f', 2, 64), "-t", strconv.Itoa(sampleSeconds),
		"-i", path, "-an", "-sn", "-dn", "-vf", "idet", "-f", "null", "-")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if cmd.Run() != nil {
		return 0, 0
	}
	for _, line := range strings.Split(stderr.String(), "\n") {
		if !strings.Contains(line, "Multi frame detection:") {
			continue
		}
		var tff, bff, prog float64
		for _, field := range strings.Fields(line) {
			if v, ok := strings.CutPrefix(field, "TFF:"); ok {
				tff, _ = strconv.ParseFloat(v, 64)
			} else if v, ok := strings.CutPrefix(field, "BFF:"); ok {
				bff, _ = strconv.ParseFloat(v, 64)
			} else if v, ok := strings.CutPrefix(field, "Progressive:"); ok {
				prog, _ = strconv.ParseFloat(v, 64)
			}
		}
		return tff + bff, tff + bff + prog
	}
	return 0, 0
}

func run(ctx context.Context, timeout time.Duration, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return nil, fmt.Errorf("%s: %w: %s", name, err, msg)
	}
	return stdout.Bytes(), nil
}

func mean(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	sum := 0.0
	for _, x := range v {
		sum += x
	}
	return sum / float64(len(v))
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	if len(s)%2 == 1 {
		return s[len(s)/2]
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}
