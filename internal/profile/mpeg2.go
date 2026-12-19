package profile

// MPEG-2 (DVD) pictures are coded in 8x8 blocks. At the DVD's bitrates the
// blocks show as small steps between neighbouring pixels at the block edges
// that the picture itself does not have, and mosquito noise rings the edges.
// Both are compression noise, not film grain, but they sit in the same flat
// areas the grain is measured in. The analysis therefore measures the
// blocking on the frames it already decodes (grainMeter.blocking): the mean
// small step across the 8-pixel block edges against the mean small step
// inside blocks. A picture with no blocking gives about 1.
const (
	blockSize = 8
	// blockStepMax is the largest step (10-bit code values, about 10 of 255)
	// that counts: bigger ones are real edges of the picture.
	blockStepMax = 40
	// mpeg2BlockMin is the ratio from which an MPEG-2 source's noise in
	// flat areas is taken for compression noise, not film grain.
	// Measured on a clip coded as MPEG-2 at 2.5 Mbit/s: 1.31, at 0.7 Mbit/s:
	// 1.58; the same picture as H.264 CRF 14: 1.08.
	mpeg2BlockMin = 1.15
)

// blocking accumulates the small steps across and inside block edges, both
// horizontally and vertically.
type blocking struct {
	edgeSum, innerSum float64
	edgeN, innerN     int
}

// add counts the small steps of one frame of luma.
func (b *blocking) add(frame []uint16, width, height int) {
	for y := 0; y < height; y++ {
		row := frame[y*width : (y+1)*width]
		for x := 1; x < width; x++ {
			b.count(int(row[x])-int(row[x-1]), x%blockSize == 0)
		}
	}
	for y := 1; y < height; y++ {
		upper, row := frame[(y-1)*width:y*width], frame[y*width:(y+1)*width]
		edge := y%blockSize == 0
		for x := range row {
			b.count(int(row[x])-int(upper[x]), edge)
		}
	}
}

func (b *blocking) count(step int, edge bool) {
	if step < 0 {
		step = -step
	}
	if step > blockStepMax {
		return
	}
	if edge {
		b.edgeSum += float64(step)
		b.edgeN++
	} else {
		b.innerSum += float64(step)
		b.innerN++
	}
}

// ratio is the mean small step at block edges over the mean inside blocks,
// 1 when there is nothing to compare.
func (b blocking) ratio() float64 {
	if b.edgeN == 0 || b.innerN == 0 || b.innerSum == 0 {
		return 1
	}
	return (b.edgeSum / float64(b.edgeN)) / (b.innerSum / float64(b.innerN))
}
