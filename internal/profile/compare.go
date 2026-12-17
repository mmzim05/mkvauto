package profile

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
)

// Grain added where the source is clean shows as a fizz on every plain
// surface; grain missing where the source has it only looks a little
// smoother. A median match of the grain hides the first: uniform synthetic
// grain set to the median of uneven source noise adds grain to every
// block that was cleaner than the median (The Polar Express: CGI whose
// only noise is the disc encoder's, patchy, read as "light grain 2.0", got
// an even fizz on every surface). So trial encodes are compared with their
// source block by block, at every brightness, and grain added counts
// excessWeight times grain missing.
const (
	excessWeight = 2
	// compareBrightMax is the brightest block compared, full-range 10-bit:
	// grain synthesis acts up to white, unlike the grain measure, which
	// stays in the dark.
	compareBrightMax = 940
	compareMinBlocks = 8 // plain blocks a band of a frame needs to count
)

// bandWeights count each compareBands band in a fit's loss. The dark band
// counts double: grain shows in dark, plain areas first (it is what the
// encode report measures and what is judged by eye), and the encoder's
// grain, which cannot follow brightness, otherwise fits the bright bands
// at the dark band's cost (Robin Hood: a 95% fit left the dark plain
// areas 14-37% short).
var bandWeights = []float64{2, 1, 1}

// compareBands split the compared blocks by brightness, so bright areas,
// which hold fewer plain blocks, are not outvoted by dark ones.
var compareBands = [][2]float64{{grainDarkMin, grainDarkMax},
	{grainDarkMax, 700}, {700, compareBrightMax}}

// grainDiff is a block by block comparison of an encode's grain with its
// source's: sums of the source's block grain and of the grain the encode
// adds and loses, fine and coarse together, in 10-bit code values.
type grainDiff struct {
	source, excess, deficit float64
	blocks                  int
	bands                   []grainDiff // the same per compareBands band
}

// loss is the grain added (counted excessWeight times) and lost, as a
// share of the source's grain: 0 is a perfect match.
func (d grainDiff) loss() float64 {
	if len(d.bands) == len(bandWeights) {
		num, den := 0.0, 0.0
		for index, band := range d.bands {
			num += bandWeights[index] * (excessWeight*band.excess + band.deficit)
			den += bandWeights[index] * band.source
		}
		if den == 0 {
			return 0
		}
		return num / den
	}
	if d.source == 0 {
		return 0
	}
	return (excessWeight*d.excess + d.deficit) / d.source
}

// ratio is the encode's grain against the source's (1 is equal).
func (d grainDiff) ratio() float64 {
	if d.source == 0 {
		return 0
	}
	return (d.source + d.excess - d.deficit) / d.source
}

func (d *grainDiff) addDiff(other grainDiff) {
	d.source += other.source
	d.excess += other.excess
	d.deficit += other.deficit
	d.blocks += other.blocks
	if len(other.bands) > 0 && len(d.bands) == 0 {
		d.bands = make([]grainDiff, len(other.bands))
	}
	for index, band := range other.bands {
		d.bands[index].addDiff(band)
	}
}

// compareGrain decodes the first seconds of source and encode, fps frames
// a second, and compares their grain block by block. Both must hold the
// same frames at the same size (a trial encode of a cut clip).
func compareGrain(ctx context.Context, source, encode string, seconds float64,
	fps int) (grainDiff, error) {
	var diff grainDiff
	src, err := openFrames(ctx, source, 0, seconds, fps)
	if err != nil {
		return diff, err
	}
	enc, err := openFrames(ctx, encode, 0, seconds, fps)
	if err != nil {
		return diff, errors.Join(err, src.fail(errors.New("stopped")))
	}
	if src.width != enc.width || src.height != enc.height {
		return diff, errors.Join(fmt.Errorf("encode %dx%d against source %dx%d",
			enc.width, enc.height, src.width, src.height),
			src.fail(errors.New("stopped")), enc.fail(errors.New("stopped")))
	}
	for {
		a, err := src.next()
		if err != nil {
			return diff, errors.Join(src.fail(err), enc.fail(errors.New("stopped")))
		}
		b, err := enc.next()
		if err != nil {
			return diff, errors.Join(enc.fail(err), src.fail(errors.New("stopped")))
		}
		if a == nil || b == nil {
			break
		}
		diff.addDiff(compareFrame(a, b, src.width, src.height))
	}
	if err := errors.Join(src.close(), enc.close()); err != nil {
		return diff, err
	}
	if diff.blocks == 0 {
		return diff, errors.New("no plain blocks to compare")
	}
	return diff, nil
}

// plainBlock is a block of a frame, at (left, top), in the plainest
// share of its brightness band.
type plainBlock struct {
	left, top, band int
	detail          float64
}

// plainBlocks picks the plainest blocks (grainFlatShare, at least
// compareMinBlocks) of each brightness band of a frame; a band with fewer
// blocks is left out.
func plainBlocks(frame []uint16, width, height int) []plainBlock {
	bands := make([][]plainBlock, len(compareBands))
	for row := 0; row < (height-2)/grainBlock; row++ {
		for col := 0; col < (width-2)/grainBlock; col++ {
			left, top := 1+col*grainBlock, 1+row*grainBlock
			luma, detail := blockShape(frame, width, left, top)
			for index, band := range compareBands {
				if luma > band[0] && luma <= band[1] {
					bands[index] = append(bands[index],
						plainBlock{left: left, top: top, band: index, detail: detail})
				}
			}
		}
	}
	var plain []plainBlock
	for _, blocks := range bands {
		if len(blocks) < compareMinBlocks {
			continue
		}
		sort.Slice(blocks, func(i, j int) bool { return blocks[i].detail < blocks[j].detail })
		plain = append(plain, blocks[:max(compareMinBlocks,
			int(math.Ceil(float64(len(blocks))*grainFlatShare)))]...)
	}
	return plain
}

// blockGrain is a block's fine plus coarse grain (see residualStd).
func blockGrain(frame, half []uint16, width, height int, b plainBlock) float64 {
	return residualStd(frame, width, height, b.left, b.top, grainBlock) +
		max(0, residualStd(half, width/2, height/2, b.left/2, b.top/2, grainBlock/2))
}

// compareFrame compares the plainest blocks of each brightness band of a
// source frame with the same blocks of the encode, band by band.
func compareFrame(source, encode []uint16, width, height int) grainDiff {
	diff := grainDiff{bands: make([]grainDiff, len(compareBands))}
	srcHalf, encHalf := bin2(source, width, height), bin2(encode, width, height)
	for _, b := range plainBlocks(source, width, height) {
		src := blockGrain(source, srcHalf, width, height, b)
		enc := blockGrain(encode, encHalf, width, height, b)
		band := &diff.bands[b.band]
		band.source += src
		band.excess += max(0, enc-src)
		band.deficit += max(0, src-enc)
		band.blocks++
	}
	for _, band := range diff.bands {
		diff.source += band.source
		diff.excess += band.excess
		diff.deficit += band.deficit
		diff.blocks += band.blocks
	}
	return diff
}
