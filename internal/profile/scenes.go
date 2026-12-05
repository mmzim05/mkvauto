package profile

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// A film's grain is not even: Passion of the Christ's dark plain areas
// measure from 3.5 to 8.4 across its scenes. One grain table at one
// strength gave every scene the same grain, so calm, clean scenes got
// up to half again the grain the disc has (seen on a bright wall at
// 37:41). So the film is scanned for its grain scene by scene, and the
// table's strength follows it: each GrainScene scales the tuned strength
// by its grain against the film's typical grain.
const (
	sceneStep = 2.0 // seconds between measured frames
	// sceneSmooth is how many measured frames a scene's grain is the
	// median of, so a single odd frame does not change the strength.
	sceneSmooth   = 5
	sceneScaleMax = 2.5  // strongest scene against the typical one
	sceneQuantum  = 0.05 // scales are rounded to this, so scenes merge
	sceneMinScale = 0.05 // weaker scenes get no grain at all
)

// GrainScene is a stretch of the film, from Start (seconds) to the next
// scene's start, whose grain table strength is Scale times the tuned one.
type GrainScene struct {
	Start float64 `json:"start"`
	Scale float64 `json:"scale"`
}

// sceneGrain is the film's grain scene by scene: one level per sceneStep
// seconds, 0 where a frame had no plain area to measure.
type sceneGrain struct {
	levels  []float64
	typical float64 // median of the measured levels
}

// scanSceneGrain decodes the film's keyframes, one every sceneStep
// seconds, and measures each one's grain at every brightness (see
// frameGrainLevel). Keyframes alone decode fast.
func scanSceneGrain(ctx context.Context, path string) (sceneGrain, error) {
	var scenes sceneGrain
	frames, err := openFramesWith(ctx, path, []string{"-skip_frame", "nokey"},
		fmt.Sprintf("fps=1/%g", sceneStep))
	if err != nil {
		return scenes, err
	}
	for {
		frame, err := frames.next()
		if err != nil {
			return scenes, frames.fail(err)
		}
		if frame == nil {
			break
		}
		scenes.levels = append(scenes.levels,
			frameGrainLevel(frame, frames.width, frames.height))
	}
	if err := frames.close(); err != nil {
		return scenes, err
	}
	var measured []float64
	for _, level := range scenes.levels {
		if level > 0 {
			measured = append(measured, level)
		}
	}
	if len(measured) == 0 {
		return scenes, fmt.Errorf("no plain area to measure grain in %d frames",
			len(scenes.levels))
	}
	scenes.typical = median(measured)
	return scenes, nil
}

// frameGrainLevel is the median grain (fine plus coarse) of the plainest
// blocks of a frame at every brightness, 0 when it has none.
func frameGrainLevel(frame []uint16, width, height int) float64 {
	half := bin2(frame, width, height)
	var grains []float64
	for _, b := range plainBlocks(frame, width, height) {
		grains = append(grains, blockGrain(frame, half, width, height, b))
	}
	if len(grains) < compareMinBlocks {
		return 0
	}
	return median(grains)
}

// scale is the strength at seconds into the film against the typical:
// the median of the levels around it, 1 where none was measured.
func (s sceneGrain) scale(at float64) float64 {
	if s.typical <= 0 || len(s.levels) == 0 {
		return 1
	}
	center := min(max(int(math.Round(at/sceneStep)), 0), len(s.levels)-1)
	var near []float64
	for index := center - sceneSmooth/2; index <= center+sceneSmooth/2; index++ {
		if index >= 0 && index < len(s.levels) && s.levels[index] > 0 {
			near = append(near, s.levels[index])
		}
	}
	if len(near) == 0 {
		return 1
	}
	return min(median(near)/s.typical, sceneScaleMax)
}

// scenes turns the levels into GrainScenes: the scale every sceneStep,
// rounded to sceneQuantum, with equal neighbours merged.
func (s sceneGrain) scenes() []GrainScene {
	var out []GrainScene
	for index := range s.levels {
		at := float64(index) * sceneStep
		scale := math.Round(s.scale(at)/sceneQuantum) * sceneQuantum
		if scale < sceneMinScale {
			scale = 0
		}
		if len(out) > 0 && out[len(out)-1].Scale == scale {
			continue
		}
		start := at - sceneStep/2
		if len(out) == 0 {
			start = 0
		}
		out = append(out, GrainScene{Start: math.Max(start, 0), Scale: scale})
	}
	return out
}

// timedGrainTable writes a one-entry grain table as one entry per scene,
// each at its scene's strength; a scene of no grain gets an entry that
// applies none.
func timedGrainTable(table string, scenes []GrainScene) (string, error) {
	entries, err := parseGrainTable(table)
	if err != nil {
		return "", err
	}
	if len(entries) != 1 {
		return "", fmt.Errorf("grain table has %d entries, want 1", len(entries))
	}
	var out strings.Builder
	out.WriteString(grainTableHeader + "\n")
	for index, scene := range scenes {
		end := grainTableEnd
		if index+1 < len(scenes) {
			end = strconv.FormatInt(int64(math.Round(scenes[index+1].Start*1e7)), 10)
		}
		apply := 1
		if scene.Scale == 0 {
			apply = 0
		}
		fmt.Fprintf(&out, "E %d %s %d %s 1\n", int64(math.Round(scene.Start*1e7)),
			end, apply, entries[0].seed)
		scaled := scaleGrainTable(grainTableHeader+"\nE 0 "+grainTableEnd+" 1 "+
			entries[0].seed+" 1\n\t"+strings.Join(entries[0].params, "\n\t")+"\n",
			max(scene.Scale, sceneMinScale))
		lines := strings.Split(strings.TrimSpace(scaled), "\n")
		for _, line := range lines[2:] {
			out.WriteString("\t" + strings.TrimSpace(line) + "\n")
		}
	}
	return out.String(), nil
}

// sceneSummary describes the scenes' strengths for the reasons.
func sceneSummary(scenes []GrainScene) string {
	if len(scenes) == 0 {
		return "one strength for the whole film"
	}
	scales := make([]float64, len(scenes))
	none := 0
	for index, scene := range scenes {
		scales[index] = scene.Scale
		if scene.Scale == 0 {
			none++
		}
	}
	sort.Float64s(scales)
	return fmt.Sprintf("strength follows the film's grain in %d scenes, x%.2f to x%.2f of the tuned one (%d without grain)",
		len(scenes), scales[0], scales[len(scales)-1], none)
}
