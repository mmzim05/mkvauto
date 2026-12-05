package subtitle

import (
	"strings"
	"testing"
	"time"
)

func TestNewTextLineItalics(t *testing.T) {
	// "JAKE: When I was lying there" with the narration leaning: "was"
	// has no upright strokes, so it follows its neighbours.
	ink := line{slants: []float64{0.19, 1.38, 4.84, 0.78, 2.36, 2.44}}
	got := newTextLine("JAKE: When I was lying there", ink)
	want := []bool{false, true, true, true, true, true}
	for index := range want {
		if got.italic[index] != want[index] {
			t.Fatalf("italic %v, want %v", got.italic, want)
		}
	}
	// Words read and words seen differ: the line follows most of its ink.
	whole := newTextLine("so she's", line{slants: []float64{1.5, 1.4, 2}})
	if !whole.italic[0] || !whole.italic[1] {
		t.Errorf("leaning line not italic: %v", whole.italic)
	}
}

func TestSoundOnly(t *testing.T) {
	caption := func(texts ...string) textCaption {
		var lines []textLine
		for _, text := range texts {
			lines = append(lines, textLine{words: strings.Fields(text)})
		}
		return textCaption{lines: lines}
	}
	sounds := []textCaption{caption("[ominous music]"),
		caption("-[sharp thud]", "-[groans]"), caption("(SPEAKING NA'VI)"),
		caption("JAKE: (GRUNTS)")}
	if !soundOnly(sounds) {
		t.Error("sound descriptions not recognised")
	}
	if soundOnly(append(sounds, caption("I was free."),
		caption("Sooner or later, though,"))) {
		t.Error("dialogue taken for sound descriptions")
	}
}

func TestWriteSRT(t *testing.T) {
	first := textLine{words: []string{"...ikran", "will", "fly."},
		italic: []bool{true, false, false}}
	second := textLine{words: []string{"♪", "Golden", "♪"},
		italic: []bool{false, true, false}}
	got := writeSRT([]textCaption{
		{start: 1500 * time.Millisecond, end: 3 * time.Second,
			lines: []textLine{first, second}},
		{start: time.Hour, end: time.Hour + time.Second}, // no text: skipped
		{start: time.Hour + 2*time.Second, end: time.Hour + 3*time.Second,
			lines: []textLine{{words: []string{"<sigh>"}, italic: []bool{false}}}},
	})
	want := "1\n00:00:01,500 --> 00:00:03,000\n<i>...ikran</i> will fly.\n♪ <i>Golden</i> ♪\n\n" +
		"2\n01:00:02,000 --> 01:00:03,000\n‹sigh›\n\n"
	if got != want {
		t.Errorf("srt =\n%q\nwant\n%q", got, want)
	}
}
