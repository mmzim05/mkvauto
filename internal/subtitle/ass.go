package subtitle

import (
	"fmt"
	"image"
	"regexp"
	"slices"
	"strings"
	"time"
)

// stemLetters have upright strokes, so their words show clearly whether
// they lean; words of only round or diagonal letters (was, We, VA) take
// the slant of the words around them.
const stemLetters = "bdfhiklmnprtuBDEFHIJKLNPRTU"

// minItalicSlant: a word whose slant reaches this leans (see slant).
const minItalicSlant = 1.0

// ascentShare is the share of an Arial-like font's size a line's ink
// spans from the top of its capitals to the bottom of its descenders.
const ascentShare = 0.93

// soundShare: a track whose captions are at least this share of sound
// descriptions ("[sharp thud]", "(SPEAKING NA'VI)") carries no dialogue.
const soundShare = 0.9

// textLine is one read line of a caption, with the italic words marked.
type textLine struct {
	words  []string
	italic []bool
	bounds image.Rectangle
}

// textCaption is a caption turned into text.
type textCaption struct {
	start, end   time.Duration
	forced       bool
	lines        []textLine
	screenWidth  int
	screenHeight int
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
		return textLine{words: words, italic: italic, bounds: ink.bounds}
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
	return textLine{words: words, italic: italic, bounds: ink.bounds}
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

// writeASS writes captions as an Advanced SubStation Alpha script: one
// plain style sized like the disc's letters, italics kept, and captions
// that sit away from the bottom centre kept where the disc put them.
func writeASS(captions []textCaption) string {
	width, height := 1920, 1080
	var lineHeights, margins []int
	for _, caption := range captions {
		if caption.screenWidth > 0 && caption.screenHeight > 0 {
			width, height = caption.screenWidth, caption.screenHeight
		}
		for _, line := range caption.lines {
			lineHeights = append(lineHeights, line.bounds.Dy())
		}
		if bottom, ok := bottomCentre(caption); ok {
			margins = append(margins, bottom)
		}
	}
	fontSize := int(float64(median(lineHeights, 54)) / ascentShare)
	margin := median(margins, height/20)
	var script strings.Builder
	fmt.Fprintf(&script, "[Script Info]\nScriptType: v4.00+\n"+
		"PlayResX: %d\nPlayResY: %d\nWrapStyle: 0\n"+
		"ScaledBorderAndShadow: yes\n\n", width, height)
	script.WriteString("[V4+ Styles]\nFormat: Name, Fontname, Fontsize, " +
		"PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, " +
		"Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, " +
		"BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, " +
		"MarginV, Encoding\n")
	fmt.Fprintf(&script, "Style: Default,Arial,%d,&H00FFFFFF,&H000000FF,"+
		"&H00000000,&H80000000,0,0,0,0,100,100,0,0,1,%d,1,2,%d,%d,%d,1\n\n",
		fontSize, max(1, fontSize/20), width/20, width/20, margin)
	script.WriteString("[Events]\nFormat: Layer, Start, End, Style, Name, " +
		"MarginL, MarginR, MarginV, Effect, Text\n")
	for _, caption := range captions {
		fmt.Fprintf(&script, "Dialogue: 0,%s,%s,Default,,0,0,0,,%s%s\n",
			assTime(caption.start), assTime(caption.end),
			positionTags(caption, width, height), assText(caption.lines))
	}
	return script.String()
}

// bottomCentre returns the caption's distance from the bottom of the
// screen when it sits in the usual place: low and centred.
func bottomCentre(caption textCaption) (int, bool) {
	area := captionBounds(caption)
	if caption.screenWidth == 0 || area.Empty() {
		return 0, false
	}
	centre := (area.Min.X + area.Max.X) / 2
	offCentre := abs(centre-caption.screenWidth/2) > caption.screenWidth/10
	low := area.Min.Y > caption.screenHeight/2
	return caption.screenHeight - area.Max.Y, low && !offCentre
}

// positionTags returns the override tags that keep a caption where the
// disc shows it, unless that is the usual bottom centre.
func positionTags(caption textCaption, width, height int) string {
	if _, usual := bottomCentre(caption); usual {
		return ""
	}
	area := captionBounds(caption)
	if area.Empty() || caption.screenWidth == 0 {
		return ""
	}
	// Scale to the script's resolution, in case discs mix them.
	x := (area.Min.X + area.Max.X) / 2 * width / caption.screenWidth
	if area.Min.Y < caption.screenHeight/2 {
		return fmt.Sprintf(`{\an8\pos(%d,%d)}`, x,
			area.Min.Y*height/caption.screenHeight)
	}
	return fmt.Sprintf(`{\an2\pos(%d,%d)}`, x,
		area.Max.Y*height/caption.screenHeight)
}

// captionBounds is the rectangle all lines of a caption cover.
func captionBounds(caption textCaption) image.Rectangle {
	var area image.Rectangle
	for _, line := range caption.lines {
		area = area.Union(line.bounds)
	}
	return area
}

// assText joins the lines with line breaks and wraps italic words in
// {\i1}...{\i0}.
func assText(lines []textLine) string {
	cleaner := strings.NewReplacer(`\`, "", "{", "(", "}", ")")
	var out []string
	for _, line := range lines {
		var text strings.Builder
		inItalic := false
		for index, word := range line.words {
			// Italics end before the space and start after it.
			if inItalic && !line.italic[index] {
				text.WriteString(`{\i0}`)
				inItalic = false
			}
			if index > 0 {
				text.WriteByte(' ')
			}
			if !inItalic && line.italic[index] {
				text.WriteString(`{\i1}`)
				inItalic = true
			}
			text.WriteString(cleaner.Replace(word))
		}
		if inItalic {
			text.WriteString(`{\i0}`)
		}
		out = append(out, text.String())
	}
	return strings.Join(out, `\N`)
}

// assTime formats a time as h:mm:ss.cc.
func assTime(at time.Duration) string {
	centis := at.Milliseconds() / 10
	return fmt.Sprintf("%d:%02d:%02d.%02d", centis/360000,
		centis/6000%60, centis/100%60, centis%100)
}

// median returns the middle value, or fallback for none.
func median(values []int, fallback int) int {
	if len(values) == 0 {
		return fallback
	}
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	return sorted[len(sorted)/2]
}

func abs(value int) int {
	if value < 0 {
		return -value
	}
	return value
}
