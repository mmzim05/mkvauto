package subtitle

import (
	"testing"
	"time"
)

func TestAddSymbols(t *testing.T) {
	for _, test := range []struct{ ours, nocr, want string }{
		// KPop Demon Hunters: Tesseract's J and &, PP-OCR's s and S.
		{"-& Gonna be, gonna be golden!", "-♪ Gonna be, gonna be goIden! ♪",
			"-♪ Gonna be, gonna be golden! ♪"},
		{"Gonna be, gonna be golden! Oh!", "♪ Gonna be, gonna be goIden! Oh! ♪",
			"♪ Gonna be, gonna be golden! Oh! ♪"},
		{"[crowd] ♪ Oh!s", "[crowd] ♪ Oh! ♪", "[crowd] ♪ Oh! ♪"},
		{"This is what it sounds like, hey! S", "♪ This is what it sounds Iike, hey! ♪",
			"♪ This is what it sounds like, hey! ♪"},
		{"-♪ [heavy metal]", "-♪♪ [heavy metal]", "-♪♪ [heavy metal]"},
		// nOCR's letters never win.
		{"I don't have walls.", "l don't have walls.", "I don't have walls."},
		{"", "♪", ""},
		// Nightmare Before Christmas: the letter beside the note stays.
		{"I am the one hiding under your bed", "♪ l am the one hiding under your bed",
			"♪ I am the one hiding under your bed"},
		{"JIn this town of Halloween", "♪ ln this town of Halloween",
			"♪ In this town of Halloween"},
		{"This is Halloween J", "This is HaIloween ♪", "This is Halloween ♪"},
	} {
		if got := addSymbols(test.ours, test.nocr); got != test.want {
			t.Errorf("addSymbols(%q, %q) = %q, want %q", test.ours, test.nocr,
				got, test.want)
		}
	}
}

func TestParseSRT(t *testing.T) {
	srt := "\ufeff1\r\n00:15:26,134 --> 00:15:27,885\r\n<i>-♪ Gonna be! ♪</i>\r\n" +
		"-Play it again!\r\n\r\n2\r\n01:22:53,469 --> 01:22:57,345\r\n[crowd] ♪\r\n"
	got := parseSRT(srt)
	if len(got) != 2 || got[0].start != 15*time.Minute+26134*time.Millisecond ||
		len(got[0].lines) != 2 || got[0].lines[0] != "-♪ Gonna be! ♪" ||
		got[1].lines[0] != "[crowd] ♪" {
		t.Fatalf("parseSRT = %+v", got)
	}
}

func TestSymbolLines(t *testing.T) {
	captions := []Caption{{Start: time.Second}, {Start: 5 * time.Second}}
	nocr := []srtCaption{{start: time.Second + 20*time.Millisecond,
		lines: []string{"a", "b"}}, {start: 5 * time.Second, lines: []string{"x", "y"}}}
	// The second caption has one line here, so nOCR's two do not pair.
	got := symbolLines(captions, []int{0, 0, 1}, []int{2, 1}, nocr)
	if len(got) != 3 || got[0] != "a" || got[1] != "b" || got[2] != "" {
		t.Fatalf("symbolLines = %q", got)
	}
}
