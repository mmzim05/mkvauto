package subtitle

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// stemLetters have upright strokes, so their words show clearly whether
// they lean; words of only round or diagonal letters (was, We, VA) take
// the slant of the words around them.
const stemLetters = "bdfhiklmnprtuBDEFHIJKLNPRTU"

// minItalicSlant: a word whose slant reaches this leans (see slant).
const minItalicSlant = 1.0

// soundShare: a track whose captions are at least this share of sound
// descriptions ("[sharp thud]", "(SPEAKING NA'VI)") carries no dialogue.
const soundShare = 0.9

// textLine is one read line of a caption, with the italic words marked.
type textLine struct {
	words  []string
	italic []bool
}

// textCaption is a caption turned into text.
type textCaption struct {
	start, end time.Duration
	forced     bool
	lines      []textLine
}

// newTextLine pairs the words read on a line with the slants measured on
// its ink. When the two count words differently, the line is italic as a
// whole if most of its ink leans.
func newTextLine(text string, ink line) textLine {
	words := strings.Fields(text)
	italic := make([]bool, len(words))
	if len(words) != len(ink.slants) {
		leaning := 0
		for _, slant := range ink.slants {
			if slant >= minItalicSlant {
				leaning++
			}
		}
		whole := len(ink.slants) > 0 && leaning*10 >= len(ink.slants)*7
		for index := range italic {
			italic[index] = whole
		}
		return textLine{words: words, italic: italic}
	}
	known := make([]bool, len(words))
	for index, word := range words {
		known[index] = strings.ContainsAny(word, stemLetters)
		italic[index] = ink.slants[index] >= minItalicSlant
	}
	for index := range words {
		if !known[index] {
			italic[index] = nearestKnown(italic, known, index)
		}
	}
	return textLine{words: words, italic: italic}
}

// nearestKnown returns the slant of the closest word whose slant is
// known, preferring the one before; false when no word is known.
func nearestKnown(italic, known []bool, index int) bool {
	for distance := 1; distance < len(italic); distance++ {
		if before := index - distance; before >= 0 && known[before] {
			return italic[before]
		}
		if after := index + distance; after < len(italic) && known[after] {
			return italic[after]
		}
	}
	return false
}

// soundPattern matches a line that only describes a sound or music,
// after an optional dash and speaker label.
var soundPattern = regexp.MustCompile(
	`^-?\s*(?:[A-Z0-9 .'’]+:\s*)?(?:\(.*\)|\[.*\]|♪.*)$`)

// soundOnly reports whether the captions only describe sounds: the track
// of a film whose dialogue is subtitled in the picture (The Passion of
// the Christ's English track holds "[sharp thud]" and the like).
func soundOnly(captions []textCaption) bool {
	sounds, total := 0, 0
	for _, caption := range captions {
		total++
		allSound := true
		for _, line := range caption.lines {
			if !soundPattern.MatchString(strings.Join(line.words, " ")) {
				allSound = false
				break
			}
		}
		if allSound {
			sounds++
		}
	}
	return total > 0 && float64(sounds) >= soundShare*float64(total)
}

// writeSRT writes captions as a SubRip (SRT) track: numbered captions,
// italics kept as <i>...</i>. SRT has no fonts or positions of its own,
// so every player draws it with its own fonts (which have symbols like
// ♪) at the bottom centre.
func writeSRT(captions []textCaption) string {
	var script strings.Builder
	number := 0
	for _, caption := range captions {
		text := srtText(caption.lines)
		if text == "" {
			continue
		}
		number++
		fmt.Fprintf(&script, "%d\n%s --> %s\n%s\n\n", number,
			srtStamp(caption.start), srtStamp(caption.end), text)
	}
	return script.String()
}

// srtText joins the lines with line breaks and wraps italic words in
// <i>...</i>. Angle brackets the disc shows are kept out of the markup.
func srtText(lines []textLine) string {
	cleaner := strings.NewReplacer("<", "‹", ">", "›")
	var out []string
	for _, line := range lines {
		var text strings.Builder
		inItalic := false
		for index, word := range line.words {
			// Italics end before the space and start after it.
			if inItalic && !line.italic[index] {
				text.WriteString("</i>")
				inItalic = false
			}
			if index > 0 {
				text.WriteByte(' ')
			}
			if !inItalic && line.italic[index] {
				text.WriteString("<i>")
				inItalic = true
			}
			text.WriteString(cleaner.Replace(word))
		}
		if inItalic {
			text.WriteString("</i>")
		}
		if text.Len() > 0 {
			out = append(out, text.String())
		}
	}
	return strings.Join(out, "\n")
}

// srtStamp formats a time as hh:mm:ss,mmm.
func srtStamp(at time.Duration) string {
	millis := at.Milliseconds()
	return fmt.Sprintf("%02d:%02d:%02d,%03d", millis/3600000,
		millis/60000%60, millis/1000%60, millis%1000)
}
