// Package profile is the tuner (#121): it finds the film's scenes and groups
// them, picks each group's denoise, tunes the encoder (CRF sweeps, three
// presets) and the film grain, writes the tuning report and encodes the
// film scene by scene. This file holds what looking at a file needs: ffprobe
// and the programs it runs.
package profile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mmzim/mkvauto/internal/proc"
)

// Dynamic range of the video.
const (
	SDR         = "sdr"
	HDR10       = "hdr10"
	HLG         = "hlg"
	DolbyVision = "dolby-vision"
)

// Analysis is what ffprobe says about a movie's picture.
type Analysis struct {
	Width    int     `json:"width"`
	Height   int     `json:"height"`
	BitDepth int     `json:"bit_depth"`
	FPS      float64 `json:"fps"`
	Duration float64 `json:"duration_seconds"`
	Codec    string  `json:"codec"`
	Range    string  `json:"range"` // sdr, hdr10, hlg or dolby-vision
}

// command starts a program under the limits in ctx (core limit, adaptive
// priority: see proc.WithLimits).
func command(ctx context.Context, name string, args ...string) *exec.Cmd {
	return proc.Command(ctx, name, args...)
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

func run(ctx context.Context, timeout time.Duration, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := command(ctx, name, args...)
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
