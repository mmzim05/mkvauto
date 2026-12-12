package profile

import (
	"math/rand"
	"testing"
)

// A picture of soft blobs and fine texture, 10-bit values.
func detailPicture(width, height int) []uint16 {
	frame := make([]uint16, width*height)
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			texture := 60 * float64((x/6+y/6)%2) // structure a few pixels wide
			frame[y*width+x] = uint16(300 + texture)
		}
	}
	return frame
}

func TestDetailFrame(t *testing.T) {
	const width, height = 320, 192
	source := detailPicture(width, height)

	// Identical: nothing lost.
	lost, detail := detailFrame(source, source, width, height)
	if detail == 0 || lost != 0 {
		t.Fatalf("identical: lost %v of %v", lost, detail)
	}

	// Independent grain: mostly cancels in the box average.
	r := rand.New(rand.NewSource(2))
	noisy := make([]uint16, len(source))
	for i, v := range source {
		noisy[i] = uint16(int(v) + r.Intn(21) - 10)
	}
	lost, detail = detailFrame(source, noisy, width, height)
	grain := lost / detail

	// Blurred: the fine structure is gone.
	blurred := make([]uint16, len(source))
	for i := range source {
		blurred[i] = 330
	}
	lost, detail = detailFrame(source, blurred, width, height)
	soft := lost / detail
	if soft < 0.5 || grain > soft/4 {
		t.Fatalf("grain loss %.3f, blur loss %.3f: want blur far above grain", grain, soft)
	}
}
