package subtitle

import (
	"strings"
	"unicode"
)

// The two engines fail differently. Measured on Avatar's 2,131 captions:
// Tesseract misreads letters (I as | or /, NA'VI as NAVI, kill as Kill,
// CHUCKLES as CHUCKLEYS) while PP-OCR drops punctuation and spaces (the
// last dot of "...", a final ".", the space after "!"). So where they
// differ, letters come from PP-OCR and punctuation and spaces from
// Tesseract, except punctuation inside a word (the apostrophe of NA'VI),
// which PP-OCR keeps more reliably.

// mergeReadings combines Tesseract's and PP-OCR's reading of one line.
func mergeReadings(tesseract, ppocr string) string {
	if tesseract == ppocr || tesseract == "" {
		return fixLetters(ppocr)
	}
	if ppocr == "" {
		return fixLetters(tesseract)
	}
	first, second := []rune(tesseract), []rune(ppocr)
	var merged []rune
	for _, part := range diffRunes(first, second) {
		if part.same {
			merged = append(merged, part.first...)
			continue
		}
		// Tesseract reads a double quote as a single one at times
		// (KPop's ['Soda Pop"]), never the other way round.
		takeTesseract := onlyPunctuation(part.first) &&
			onlyPunctuation(part.second) &&
			!insideWord(merged, second, part.secondEnd) &&
			!(string(part.first) == "'" && string(part.second) == "\"")
		if takeTesseract && len(part.second) == 0 &&
			doubledQuote(merged, part.first, second, part.secondEnd) {
			continue
		}
		if takeTesseract {
			merged = append(merged, part.first...)
		} else {
			merged = append(merged, part.second...)
		}
	}
	return fixLetters(strings.Join(strings.Fields(string(merged)), " "))
}

// fixLetters reads the letters both engines take for one another by
// where they stand in a word. A | standing as a word (or before 'm, 'll
// ...) is the I both engines at times take it for: Nightmare Before
// Christmas' sung lines came out as "♪ | am the who". So is a lone l
// (Polar Express' "l-- I believe"): neither is ever a word in subtitles.
// In a sans-serif font I and l are one glyph, and PP-OCR reads the l of
// All as I ("AIl right"): an I between a capital and a small letter is l.
func fixLetters(text string) string {
	words := strings.Fields(text)
	for index, word := range words {
		chars := []rune(word)
		first := strings.IndexFunc(word, func(char rune) bool {
			return char == '|' || unicode.IsLetter(char)
		})
		if first >= 0 {
			first = len([]rune(word[:first]))
			if (chars[first] == '|' || chars[first] == 'l') &&
				(first+1 == len(chars) || !unicode.IsLetter(chars[first+1])) {
				chars[first] = 'I'
			}
		}
		for at := 1; at+1 < len(chars); at++ {
			if chars[at] == 'I' && unicode.IsUpper(chars[at-1]) &&
				unicode.IsLower(chars[at+1]) {
				chars[at] = 'l'
			}
		}
		words[index] = string(chars)
	}
	return strings.Join(words, " ")
}

// doubledQuote reports whether quote marks only Tesseract reads stand
// next to another quote mark: it reads one quote as two at times (Polar
// Express' "rebicycling."” and ["'WINTER).
func doubledQuote(merged, extra, second []rune, end int) bool {
	for _, char := range extra {
		if !isQuote(char) {
			return false
		}
	}
	return (len(merged) > 0 && isQuote(merged[len(merged)-1])) ||
		(end < len(second) && isQuote(second[end]))
}

func isQuote(char rune) bool {
	return strings.ContainsRune("\"'“”‘’", char)
}

// onlyPunctuation reports whether text holds no letter or digit (an empty
// text included).
func onlyPunctuation(text []rune) bool {
	for _, char := range text {
		if unicode.IsLetter(char) || unicode.IsDigit(char) {
			return false
		}
	}
	return true
}

// insideWord reports whether a change sits between two letters: what is
// merged so far ends with one and the second reading goes on with one.
func insideWord(merged, second []rune, end int) bool {
	return len(merged) > 0 && unicode.IsLetter(merged[len(merged)-1]) &&
		end < len(second) && unicode.IsLetter(second[end])
}

// diffPart is a stretch of two texts: equal, or what differs.
type diffPart struct {
	same          bool
	first, second []rune
	secondEnd     int // where the part ends in the second text
}

// diffRunes aligns two texts on their longest common subsequence.
func diffRunes(first, second []rune) []diffPart {
	// common[i][j] is the length of the longest common subsequence of
	// first[i:] and second[j:].
	common := make([][]int, len(first)+1)
	for i := range common {
		common[i] = make([]int, len(second)+1)
	}
	for i := len(first) - 1; i >= 0; i-- {
		for j := len(second) - 1; j >= 0; j-- {
			if first[i] == second[j] {
				common[i][j] = common[i+1][j+1] + 1
			} else {
				common[i][j] = max(common[i+1][j], common[i][j+1])
			}
		}
	}
	var parts []diffPart
	add := func(same bool, a, b []rune, end int) {
		if len(parts) > 0 && parts[len(parts)-1].same == same {
			last := &parts[len(parts)-1]
			last.first = append(last.first, a...)
			last.second = append(last.second, b...)
			last.secondEnd = end
			return
		}
		parts = append(parts, diffPart{same: same,
			first: append([]rune(nil), a...), second: append([]rune(nil), b...),
			secondEnd: end})
	}
	i, j := 0, 0
	for i < len(first) || j < len(second) {
		switch {
		case i < len(first) && j < len(second) && first[i] == second[j]:
			add(true, first[i:i+1], second[j:j+1], j+1)
			i, j = i+1, j+1
		case j < len(second) &&
			(i == len(first) || common[i][j+1] >= common[i+1][j]):
			add(false, nil, second[j:j+1], j+1)
			j++
		default:
			add(false, first[i:i+1], nil, j)
			i++
		}
	}
	return parts
}
