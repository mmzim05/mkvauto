package subtitle

import (
	"image"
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

func TestWriteASS(t *testing.T) {
	bottom := textLine{words: []string{"...ikran", "will", "fly."},
		italic: []bool{true, false, false},
		bounds: image.Rect(800, 950, 1100, 1004)}
	top := textLine{words: []string{"(CHUCKLES)"}, italic: []bool{false},
		bounds: image.Rect(860, 110, 1060, 160)}
	script := writeASS([]textCaption{
		{start: 1500 * time.Millisecond, end: 3 * time.Second,
			lines: []textLine{bottom}, screenWidth: 1920, screenHeight: 1080},
		{start: time.Hour, end: time.Hour + time.Second,
			lines: []textLine{top}, screenWidth: 1920, screenHeight: 1080},
	})
	for _, want := range []string{
		"PlayResX: 1920", "PlayResY: 1080",
		`Dialogue: 0,0:00:01.50,0:00:03.00,Default,,0,0,0,,{\i1}...ikran{\i0} will fly.`,
		`Dialogue: 0,1:00:00.00,1:00:01.00,Default,,0,0,0,,{\an8\pos(960,110)}(CHUCKLES)`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("script lacks %q:\n%s", want, script)
		}
	}
}
