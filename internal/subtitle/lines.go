package subtitle

import (
	"image"
)

// minLineShare: a band of ink lower than this share of the tallest band is
// not a line of its own but marks (dots, accents) of the line below it.
const minLineShare = 0.4

// italicShear is the lean of italic letters (about 12 degrees): shearing
// a word back by it stands italic strokes upright.
const italicShear = 0.21

// wordGapShare: a gap of ink-free columns at least this share of the line
// height separates two words.
const wordGapShare = 0.22

// line is one line of text of a caption: its ink and where it sits on the
// screen.
type line struct {
	ink    *image.Gray
	bounds image.Rectangle
	// slants holds, for each word (ink separated by a space-wide gap), how
	// much better its strokes line up leaning than upright (see slant).
	slants []float64
}

// splitLines cuts a caption at its ink-free rows into lines of text, top
// to bottom, and measures the slant of each word.
func splitLines(caption Caption) []line {
	ink := caption.Ink
	bounds := ink.Bounds()
	type band struct{ top, bottom int }
	var bands []band
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		if !rowHasInk(ink, y) {
			continue
		}
		if len(bands) > 0 && bands[len(bands)-1].bottom == y {
			bands[len(bands)-1].bottom = y + 1
		} else {
			bands = append(bands, band{y, y + 1})
		}
	}
	tallest := 0
	for _, b := range bands {
		tallest = max(tallest, b.bottom-b.top)
	}
	var lines []line
	top := -1
	for _, b := range bands {
		if top < 0 {
			top = b.top
		}
		if float64(b.bottom-b.top) >= minLineShare*float64(tallest) {
			lines = append(lines, makeLine(ink, top, b.bottom))
			top = -1
		}
	}
	if top >= 0 && len(lines) > 0 {
		// low marks at the bottom (an ellipsis) belong to the line above
		last := lines[len(lines)-1]
		lines[len(lines)-1] = makeLine(ink, last.bounds.Min.Y,
			bands[len(bands)-1].bottom)
	}
	if len(lines) == 0 {
		lines = append(lines, makeLine(ink, bounds.Min.Y, bounds.Max.Y))
	}
	return lines
}

// makeLine crops the rows top to bottom of ink to their ink.
func makeLine(ink *image.Gray, top, bottom int) line {
	bounds := ink.Bounds()
	left, right := bounds.Max.X, bounds.Min.X
	for y := top; y < bottom; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			if ink.Pix[ink.PixOffset(x, y)] == 0 {
				left, right = min(left, x), max(right, x+1)
			}
		}
	}
	rect := image.Rect(left, top, right, bottom)
	cropped := ink.SubImage(rect).(*image.Gray)
	return line{ink: cropped, bounds: rect, slants: wordSlants(cropped)}
}

// rowHasInk reports whether row y of ink has a black pixel.
func rowHasInk(ink *image.Gray, y int) bool {
	bounds := ink.Bounds()
	start := ink.PixOffset(bounds.Min.X, y)
	for _, pixel := range ink.Pix[start : start+bounds.Dx()] {
		if pixel == 0 {
			return true
		}
	}
	return false
}

// wordSlants measures the slant of each word of a line.
func wordSlants(ink *image.Gray) []float64 {
	var slants []float64
	for _, word := range words(ink) {
		slants = append(slants, slant(word))
	}
	return slants
}

// words splits a line into words at space-wide ink-free gaps.
func words(ink *image.Gray) []*image.Gray {
	bounds := ink.Bounds()
	gap := max(2, int(wordGapShare*float64(bounds.Dy())))
	var found []*image.Gray
	start, empty := -1, 0
	for x := bounds.Min.X; x <= bounds.Max.X; x++ {
		if x < bounds.Max.X && columnHasInk(ink, x) {
			if start < 0 {
				start = x
			}
			empty = 0
			continue
		}
		empty++
		if start >= 0 && (empty >= gap || x == bounds.Max.X) {
			end := x - empty + 1
			found = append(found, ink.SubImage(image.Rect(start, bounds.Min.Y,
				end, bounds.Max.Y)).(*image.Gray))
			start = -1
		}
	}
	return found
}

// columnHasInk reports whether column x of ink has a black pixel.
func columnHasInk(ink *image.Gray, x int) bool {
	bounds := ink.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		if ink.Pix[ink.PixOffset(x, y)] == 0 {
			return true
		}
	}
	return false
}

// slant compares how well the left edges of a word's strokes line up
// in columns when sheared back by italicShear against upright: above 1
// the word leans. Letters made of diagonals (W, V, A) give no clear
// answer either way.
func slant(word *image.Gray) float64 {
	upright := edgeScore(word, 0)
	if upright == 0 {
		return 1
	}
	return edgeScore(word, italicShear) / upright
}

// edgeScore shears the word back (each row moved left by shear times its
// height above the bottom row, split between the two nearest columns)
// and sums the squared count of stroke left edges in each column.
func edgeScore(word *image.Gray, shear float64) float64 {
	bounds := word.Bounds()
	columns := map[int]float64{}
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		shift := shear * float64(bounds.Max.Y-1-y)
		whole := int(shift)
		part := shift - float64(whole)
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			ink := word.Pix[word.PixOffset(x, y)] == 0
			inkLeft := x > bounds.Min.X &&
				word.Pix[word.PixOffset(x-1, y)] == 0
			if ink && !inkLeft {
				columns[x-whole] += 1 - part
				columns[x-whole-1] += part
			}
		}
	}
	score := 0.0
	for _, count := range columns {
		score += count * count
	}
	return score
}
