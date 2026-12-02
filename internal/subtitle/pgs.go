// Package subtitle reads Blu-ray picture subtitles (PGS) and turns them
// into text with OCR, for styled text tracks beside the original ones.
package subtitle

import (
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"io"
	"time"
)

// Segment types of a PGS stream.
const (
	segmentPalette      = 0x14
	segmentObject       = 0x15
	segmentPresentation = 0x16
	segmentWindow       = 0x17
	segmentEnd          = 0x80
)

// Object flags of a presentation segment.
const (
	objectCropped = 0x80
	objectForced  = 0x40
)

// minInkLuma: a palette entry at least this bright is the letters' fill;
// darker ones are their outline or shadow.
const minInkLuma = 128

// pgsClock is the 90 kHz clock of PGS timestamps.
const pgsClock = 90000

// Caption is one subtitle as shown on screen: its time, whether the disc
// flags it forced, and its letters as black ink on white (the fill only,
// without outline), cropped to the ink and placed at Bounds on a screen
// of ScreenWidth x ScreenHeight.
type Caption struct {
	Start, End   time.Duration
	Forced       bool
	Ink          *image.Gray
	Bounds       image.Rectangle
	ScreenWidth  int
	ScreenHeight int
}

// paletteEntry is one PGS colour: luma (Y), chroma and alpha.
type paletteEntry struct {
	luma, alpha byte
}

// pgsObject is one picture of a PGS stream, possibly sent in fragments.
type pgsObject struct {
	width, height int
	data          []byte
}

// placement is an object shown by a presentation segment, at x, y.
type placement struct {
	id     uint16
	x, y   int
	forced bool
}

// composition is a presentation segment, applied at the end of its
// display set, once that set's palettes and objects have arrived.
type composition struct {
	pts          time.Duration
	screenWidth  int
	screenHeight int
	normal       bool // neither an epoch start nor an acquisition point
	paletteID    byte
	shown        []placement
}

// pgsReader keeps the state a PGS stream builds up: palettes and objects
// are defined once and reused by later display sets.
type pgsReader struct {
	palettes map[byte][256]paletteEntry
	objects  map[uint16]*pgsObject
	captions []Caption
	open     bool // the last caption is still on screen
	pending  *composition
	drawn    bool // the pending display set defines an object
}

// ReadPGS decodes a PGS (.sup) stream into its captions, in order. A
// caption ends when the next presentation segment clears or replaces it;
// a damaged caption is skipped.
func ReadPGS(sup io.Reader) ([]Caption, error) {
	reader := &pgsReader{palettes: map[byte][256]paletteEntry{},
		objects: map[uint16]*pgsObject{}}
	header := make([]byte, 13)
	for {
		if _, err := io.ReadFull(sup, header); err != nil {
			if errors.Is(err, io.EOF) {
				return reader.captions, nil
			}
			return reader.captions, fmt.Errorf("pgs segment header: %w", err)
		}
		if header[0] != 'P' || header[1] != 'G' {
			return reader.captions, errors.New("not a PGS stream")
		}
		pts := time.Duration(binary.BigEndian.Uint32(header[2:6])) *
			time.Second / pgsClock
		body := make([]byte, binary.BigEndian.Uint16(header[11:13]))
		if _, err := io.ReadFull(sup, body); err != nil {
			return reader.captions, fmt.Errorf("pgs segment: %w", err)
		}
		switch header[10] {
		case segmentPalette:
			reader.palette(body)
		case segmentObject:
			reader.object(body)
			reader.drawn = true
		case segmentPresentation:
			reader.presentation(pts, body)
		case segmentEnd:
			reader.end()
		}
	}
}

// palette stores a palette definition segment.
func (r *pgsReader) palette(body []byte) {
	if len(body) < 2 {
		return
	}
	entries := r.palettes[body[0]]
	for offset := 2; offset+5 <= len(body); offset += 5 {
		entries[body[offset]] = paletteEntry{luma: body[offset+1],
			alpha: body[offset+4]}
	}
	r.palettes[body[0]] = entries
}

// object stores an object definition segment; a large object arrives in
// fragments, the first carrying its size.
func (r *pgsReader) object(body []byte) {
	const first = 0x80
	if len(body) < 4 {
		return
	}
	id := binary.BigEndian.Uint16(body[0:2])
	if body[3]&first != 0 {
		if len(body) < 11 {
			return
		}
		r.objects[id] = &pgsObject{
			width:  int(binary.BigEndian.Uint16(body[7:9])),
			height: int(binary.BigEndian.Uint16(body[9:11])),
			data:   append([]byte(nil), body[11:]...),
		}
		return
	}
	if object := r.objects[id]; object != nil {
		object.data = append(object.data, body[4:]...)
	}
}

// presentation holds a presentation segment until its display set ends.
func (r *pgsReader) presentation(pts time.Duration, body []byte) {
	const stateMask = 0xc0
	if len(body) < 11 {
		r.pending = nil
		return
	}
	pending := &composition{
		pts:          pts,
		screenWidth:  int(binary.BigEndian.Uint16(body[0:2])),
		screenHeight: int(binary.BigEndian.Uint16(body[2:4])),
		normal:       body[7]&stateMask == 0,
		paletteID:    body[9],
	}
	offset := 11
	for count := 0; count < int(body[10]) && offset+8 <= len(body); count++ {
		flags := body[offset+3]
		pending.shown = append(pending.shown, placement{
			id:     binary.BigEndian.Uint16(body[offset : offset+2]),
			x:      int(binary.BigEndian.Uint16(body[offset+4 : offset+6])),
			y:      int(binary.BigEndian.Uint16(body[offset+6 : offset+8])),
			forced: flags&objectForced != 0,
		})
		offset += 8
		if flags&objectCropped != 0 {
			offset += 8
		}
	}
	r.pending, r.drawn = pending, false
}

// end applies the display set's presentation: it ends the caption on
// screen and starts the next one. A normal display set that shows objects
// but defines none only changes the colours of the caption on screen
// (a fade), so that caption goes on.
func (r *pgsReader) end() {
	pending := r.pending
	r.pending = nil
	if pending == nil {
		return
	}
	if r.open && pending.normal && !r.drawn && len(pending.shown) > 0 {
		return
	}
	if r.open {
		r.captions[len(r.captions)-1].End = pending.pts
		r.open = false
	}
	if len(pending.shown) == 0 {
		return
	}
	caption, ok := r.compose(pending.shown, r.palettes[pending.paletteID])
	if !ok {
		return
	}
	caption.Start = pending.pts
	caption.ScreenWidth = pending.screenWidth
	caption.ScreenHeight = pending.screenHeight
	r.captions = append(r.captions, caption)
	r.open = true
}

// compose draws the ink of the shown objects onto one image covering
// them all, cropped to the ink. ok is false when there is no ink or an
// object is missing or damaged.
func (r *pgsReader) compose(shown []placement,
	palette [256]paletteEntry) (Caption, bool) {
	var area image.Rectangle
	var caption Caption
	for _, place := range shown {
		object := r.objects[place.id]
		if object == nil || object.width == 0 || object.height == 0 {
			return caption, false
		}
		area = area.Union(image.Rect(place.x, place.y,
			place.x+object.width, place.y+object.height))
		caption.Forced = caption.Forced || place.forced
	}
	canvas := image.NewGray(area)
	for index := range canvas.Pix {
		canvas.Pix[index] = 255
	}
	ink := image.Rectangle{}
	for _, place := range shown {
		object := r.objects[place.id]
		drawn, err := drawRLE(canvas, object, place.x, place.y, palette)
		if err != nil {
			return caption, false
		}
		ink = ink.Union(drawn)
	}
	if ink.Empty() {
		return caption, false
	}
	caption.Ink = canvas.SubImage(ink).(*image.Gray)
	caption.Bounds = ink
	return caption, true
}

// drawRLE decodes an object's run-length data onto canvas at x, y, ink
// (bright, visible pixels) as black, and returns the rectangle of the ink.
func drawRLE(canvas *image.Gray, object *pgsObject, x, y int,
	palette [256]paletteEntry) (image.Rectangle, error) {
	isInk := func(colour byte) bool {
		entry := palette[colour]
		return entry.alpha > 0 && entry.luma >= minInkLuma
	}
	var ink image.Rectangle
	data := object.data
	column, row := 0, 0
	plot := func(length int, colour byte) {
		if !isInk(colour) {
			column += length
			return
		}
		end := min(column+length, object.width)
		if column < end && row < object.height {
			start := canvas.PixOffset(x+column, y+row)
			clear(canvas.Pix[start : start+end-column])
			ink = ink.Union(image.Rect(x+column, y+row, x+end, y+row+1))
		}
		column += length
	}
	for index := 0; index < len(data); {
		if data[index] != 0 {
			plot(1, data[index])
			index++
			continue
		}
		if index+1 >= len(data) {
			return ink, errors.New("truncated run")
		}
		flags := data[index+1]
		switch {
		case flags == 0: // end of line
			column, row = 0, row+1
			index += 2
		case flags < 0x40:
			plot(int(flags), 0)
			index += 2
		case flags < 0x80:
			if index+2 >= len(data) {
				return ink, errors.New("truncated run")
			}
			plot(int(flags&0x3f)<<8|int(data[index+2]), 0)
			index += 3
		case flags < 0xc0:
			if index+2 >= len(data) {
				return ink, errors.New("truncated run")
			}
			plot(int(flags&0x3f), data[index+2])
			index += 3
		default:
			if index+3 >= len(data) {
				return ink, errors.New("truncated run")
			}
			plot(int(flags&0x3f)<<8|int(data[index+2]), data[index+3])
			index += 4
		}
	}
	return ink, nil
}
