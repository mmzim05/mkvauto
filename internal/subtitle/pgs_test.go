package subtitle

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
	"time"
)

// segment builds one PGS segment shown at ms milliseconds.
func segment(kind byte, ms int, body []byte) []byte {
	header := make([]byte, 13)
	header[0], header[1] = 'P', 'G'
	binary.BigEndian.PutUint32(header[2:6], uint32(ms*pgsClock/1000))
	header[10] = kind
	binary.BigEndian.PutUint16(header[11:13], uint16(len(body)))
	return append(header, body...)
}

// presenting builds a presentation segment on a 1920x1080 screen:
// state 0x80 starts an epoch, 0 is a normal update. Each flags byte shows
// object 1 at 100, 900.
func presenting(ms int, state byte, flags ...byte) []byte {
	body := []byte{7, 128, 4, 56, 0x10, 0, 1, state, 0, 0, byte(len(flags))}
	for _, flag := range flags {
		body = append(body, 0, 1, 0, flag, 0, 100, 3, 132)
	}
	return segment(segmentPresentation, ms, body)
}

// displaySet is a caption: a palette where colour 1 is white ink and 2 a
// dark outline, and a 4x2 object drawn as "ink ink outline clear" over two
// rows, shown at ms.
func displaySet(ms int, flags byte) []byte {
	var out []byte
	out = append(out, presenting(ms, 0x80, flags)...)
	out = append(out, segment(segmentPalette, ms,
		[]byte{0, 0, 1, 235, 128, 128, 255, 2, 16, 128, 128, 255})...)
	rle := []byte{1, 1, 2, 0, 0x01, 0, 0, 1, 1, 2, 0, 0x01, 0, 0}
	object := []byte{0, 1, 0, 0xc0, 0, 0, byte(len(rle) + 4), 0, 4, 0, 2}
	out = append(out, segment(segmentObject, ms, append(object, rle...))...)
	return append(out, segment(segmentEnd, ms, nil)...)
}

func TestReadPGS(t *testing.T) {
	var sup bytes.Buffer
	sup.Write(displaySet(1000, 0))
	// A normal update with no new object only fades the caption.
	sup.Write(presenting(1500, 0, 0))
	sup.Write(segment(segmentEnd, 1500, nil))
	sup.Write(presenting(2000, 0))
	sup.Write(segment(segmentEnd, 2000, nil))
	sup.Write(displaySet(3000, objectForced))
	sup.Write(presenting(4000, 0))
	sup.Write(segment(segmentEnd, 4000, nil))
	captions, err := ReadPGS(&sup)
	if err != nil {
		t.Fatal(err)
	}
	if len(captions) != 2 {
		t.Fatalf("%d captions, want 2", len(captions))
	}
	first := captions[0]
	if first.Start != time.Second || first.End != 2*time.Second ||
		first.Forced || !captions[1].Forced {
		t.Errorf("timing or forced flags wrong: %+v / %+v", first, captions[1])
	}
	if got := first.Bounds; got.Min.X != 100 || got.Min.Y != 900 ||
		got.Dx() != 2 || got.Dy() != 2 {
		t.Errorf("ink bounds %v, want 2x2 at 100,900", got)
	}
	for _, pixel := range first.Ink.Pix[:2] {
		if pixel != 0 {
			t.Errorf("ink not black: %v", first.Ink.Pix)
		}
	}
	if _, err := ReadPGS(strings.NewReader("not a subtitle stream")); err == nil {
		t.Error("junk decoded")
	}
}
