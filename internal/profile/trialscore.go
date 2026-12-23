package profile

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"time"
)

// frameMetrics are the per-frame VMAF and the worst CAMBI (banding) of a
// stretch, from libvmaf comparing dist with ref.
type frameMetrics struct {
	vmaf  []float64
	cambi float64
}

// libvmafFrames runs libvmaf on dist against ref (frames paired by number,
// see frameScores) and reads the VMAF of every frame and the worst CAMBI
// of dist. With the clip as its own reference it gives the clip's CAMBI.
func libvmafFrames(ctx context.Context, ref, dist string) (frameMetrics, error) {
	log, err := os.CreateTemp("", "mkvauto-trial-*.json")
	if err != nil {
		return frameMetrics{}, err
	}
	log.Close()
	defer os.Remove(log.Name())
	graph := "[0:v]setpts=N/FRAME_RATE/TB,format=yuv420p10le[d];" +
		"[1:v]setpts=N/FRAME_RATE/TB,format=yuv420p10le[r];" +
		"[d][r]libvmaf=model=version=vmaf_v0.6.1:feature=name=cambi:n_threads=4:" +
		"log_fmt=json:log_path=" + log.Name()
	if _, err := run(ctx, 40*time.Minute, "ffmpeg", "-hide_banner", "-nostats",
		"-v", "error", "-i", dist, "-i", ref, "-lavfi", graph,
		"-fps_mode", "passthrough", "-f", "null", "-"); err != nil {
		return frameMetrics{}, fmt.Errorf("measure trial: %w", err)
	}
	return readFrameMetrics(log.Name())
}

// readFrameMetrics reads the frames of a libvmaf JSON log.
func readFrameMetrics(path string) (frameMetrics, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return frameMetrics{}, err
	}
	var log struct {
		Frames []struct {
			Metrics map[string]float64 `json:"metrics"`
		} `json:"frames"`
	}
	if err := json.Unmarshal(data, &log); err != nil {
		return frameMetrics{}, fmt.Errorf("read the trial scores: %w", err)
	}
	var m frameMetrics
	for _, frame := range log.Frames {
		if v, ok := frame.Metrics["vmaf"]; ok {
			m.vmaf = append(m.vmaf, v)
		}
		m.cambi = math.Max(m.cambi, frame.Metrics["cambi"])
	}
	if len(m.vmaf) == 0 {
		return frameMetrics{}, fmt.Errorf("read the trial scores: no frames")
	}
	return m, nil
}

// meanAndLow is the mean and the 1% low (the 1st percentile) of values.
func meanAndLow(values []float64) (mean, low float64) {
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	sum := 0.0
	for _, v := range sorted {
		sum += v
	}
	return sum / float64(len(sorted)), sorted[max(int(math.Ceil(float64(len(sorted))*0.01))-1, 0)]
}
