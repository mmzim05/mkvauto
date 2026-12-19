package profile

import (
	"context"
	"math"
)

// softnessBox is the side of the box the frames are averaged over before
// their edges are measured, so the grain and the disc's noise do not
// count as edges.
const softnessBox = 4

// edgeEnergy is the mean edge strength of the frames of the clip at path
// (4 frames a second): the steps between neighbouring pixels of the
// box-averaged luma. A blurred or smeared picture has less of it.
func edgeEnergy(ctx context.Context, path string) (float64, error) {
	frames, err := openFramesWith(ctx, path, nil, "fps=4")
	if err != nil {
		return 0, err
	}
	total, count := 0.0, 0
	for {
		frame, err := frames.next()
		if err != nil {
			return 0, frames.fail(err)
		}
		if frame == nil {
			frames.close()
			break
		}
		total += frameEdges(frame, frames.width, frames.height)
		count++
		if ctx.Err() != nil {
			return 0, frames.fail(ctx.Err())
		}
	}
	if count == 0 {
		return 0, nil
	}
	return total / float64(count), nil
}

// frameEdges is the mean step between neighbouring pixels (both ways) of
// a frame averaged over softnessBox.
func frameEdges(frame []uint16, width, height int) float64 {
	luma := make([]float32, len(frame))
	for i, v := range frame {
		luma[i] = float32(v)
	}
	smooth := boxMean(luma, width, height, softnessBox)
	total := 0.0
	for y := 1; y < height-1; y++ {
		for x := 1; x < width-1; x++ {
			i := y*width + x
			total += math.Abs(float64(smooth[i+1]-smooth[i-1])) +
				math.Abs(float64(smooth[i+width]-smooth[i-width]))
		}
	}
	return total / float64((width-2)*(height-2))
}

// softness is the share of the source's edge strength the encode lost
// (0: as sharp, 0.1: a tenth softer); an encode sharper than the source
// loses none.
func softness(source, encode float64) float64 {
	if source <= 0 {
		return 0
	}
	return math.Max(0, 1-encode/source)
}
