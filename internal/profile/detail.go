package profile

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
)

// Detail loss: how much of the picture's fine structure an encode softens,
// judged where the picture is busiest, apart from its grain.
//
// The difference of a source frame and its encode holds the detail the
// encoder lost plus the grain (the two pictures' grain differs, as it is
// noise). Averaging the difference over detailBox x detailBox pixels keeps
// the lost detail, which is spread over several pixels and has one sign,
// and cuts the grain, which changes sign from pixel to pixel, to a
// fraction of its size. That energy is set against the source's own detail
// in the same blocks (its detailBox average minus its wider average): 0 is
// nothing lost, 1 is all of the source's detail gone (a blurred picture).
const (
	detailBox      = 4    // pixels averaged: grain cancels, detail stays
	detailWide     = 16   // pixels averaged for what is not fine detail
	detailShare    = 0.25 // busiest share of the blocks that is judged
	detailMinLuma  = 60   // blocks darker than this (black bars) do not count
	detailMinBlock = 16   // blocks a frame needs to count
)

// compareDetail decodes the first seconds of source and encode, fps frames
// a second, and returns the share of the source's fine detail the encode
// lost in the busiest blocks. Both must hold the same frames at the same
// size.
func compareDetail(ctx context.Context, source, encode string, seconds float64,
	fps int) (float64, error) {
	return compareDetailWith(ctx, source, encode, []string{"-t",
		strconv.FormatFloat(seconds, 'f', 2, 64)}, fmt.Sprintf("fps=%d", fps))
}

// compareDetailWith is compareDetail on the frames that ffmpeg's input
// options and filter pick, the same for both files.
func compareDetailWith(ctx context.Context, source, encode string,
	input []string, filter string) (float64, error) {
	src, err := openFramesWith(ctx, source, input, filter)
	if err != nil {
		return 0, err
	}
	enc, err := openFramesWith(ctx, encode, input, filter)
	if err != nil {
		return 0, errors.Join(err, src.fail(errors.New("stopped")))
	}
	if src.width != enc.width || src.height != enc.height {
		return 0, errors.Join(fmt.Errorf("encode %dx%d against source %dx%d",
			enc.width, enc.height, src.width, src.height),
			src.fail(errors.New("stopped")), enc.fail(errors.New("stopped")))
	}
	var lost, detail float64
	for {
		a, err := src.next()
		if err != nil {
			return 0, errors.Join(src.fail(err), enc.fail(errors.New("stopped")))
		}
		b, err := enc.next()
		if err != nil {
			return 0, errors.Join(enc.fail(err), src.fail(errors.New("stopped")))
		}
		if a == nil || b == nil {
			break
		}
		l, d := detailFrame(a, b, src.width, src.height)
		lost += l
		detail += d
	}
	if err := errors.Join(src.close(), enc.close()); err != nil {
		return 0, err
	}
	if detail == 0 {
		return 0, errors.New("no detailed blocks to compare")
	}
	return lost / detail, nil
}

// detailFrame returns, for the busiest blocks of a source frame, the
// energy of the (box-averaged) difference with the encode and the energy
// of the source's fine detail.
func detailFrame(source, encode []uint16, width, height int) (lost, detail float64) {
	diff := make([]float32, len(source))
	src := make([]float32, len(source))
	for i := range source {
		src[i] = float32(source[i])
		diff[i] = float32(source[i]) - float32(encode[i])
	}
	boxDiff := boxMean(diff, width, height, detailBox)
	fine := boxMean(src, width, height, detailBox)
	wide := boxMean(src, width, height, detailWide)

	type block struct {
		left, top int
		detail    float64
	}
	var blocks []block
	for top := 0; top+grainBlock <= height; top += grainBlock {
		for left := 0; left+grainBlock <= width; left += grainBlock {
			luma, _ := blockShape(source, width, left, top)
			if luma < detailMinLuma {
				continue
			}
			energy := 0.0
			for y := top; y < top+grainBlock; y++ {
				for x := left; x < left+grainBlock; x++ {
					d := float64(fine[y*width+x] - wide[y*width+x])
					energy += d * d
				}
			}
			blocks = append(blocks, block{left, top, energy})
		}
	}
	if len(blocks) < detailMinBlock {
		return 0, 0
	}
	sort.Slice(blocks, func(i, j int) bool { return blocks[i].detail > blocks[j].detail })
	for _, b := range blocks[:int(float64(len(blocks))*detailShare)] {
		detail += b.detail
		for y := b.top; y < b.top+grainBlock; y++ {
			for x := b.left; x < b.left+grainBlock; x++ {
				d := float64(boxDiff[y*width+x])
				lost += d * d
			}
		}
	}
	return lost, detail
}

// boxMean is each pixel's mean over the size x size box around it (the
// box shrinks at the frame's edge).
func boxMean(in []float32, width, height, size int) []float32 {
	half := size / 2
	horizontal := make([]float32, len(in))
	for y := 0; y < height; y++ {
		row := in[y*width : (y+1)*width]
		prefix := make([]float64, width+1)
		for x, v := range row {
			prefix[x+1] = prefix[x] + float64(v)
		}
		for x := 0; x < width; x++ {
			lo, hi := max(0, x-half), min(width, x-half+size)
			horizontal[y*width+x] = float32((prefix[hi] - prefix[lo]) / float64(hi-lo))
		}
	}
	out := make([]float32, len(in))
	prefix := make([]float64, height+1)
	for x := 0; x < width; x++ {
		for y := 0; y < height; y++ {
			prefix[y+1] = prefix[y] + float64(horizontal[y*width+x])
		}
		for y := 0; y < height; y++ {
			lo, hi := max(0, y-half), min(height, y-half+size)
			out[y*width+x] = float32((prefix[hi] - prefix[lo]) / float64(hi-lo))
		}
	}
	return out
}

// DetailLoss is compareDetail over a whole file, on every 12th frame, the
// frames of the two files paired by position (a raw rip's frames may have
// no timestamps).
func DetailLoss(ctx context.Context, source, encode string) (float64, error) {
	return compareDetailWith(ctx, source, encode, nil, `select=not(mod(n\,12)),setpts=N/24/TB`)
}
