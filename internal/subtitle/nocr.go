package subtitle

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/mmzim/mkvauto/internal/tools"
)

// Symbols (♪, ♫, ♥, ★ ...) are what Tesseract and PP-OCR read worst:
// they are trained on text, so KPop Demon Hunters' ♪ beside its lyrics
// came out as J, &, 5, s or nothing (the vision model did no better).
// Subtitle Edit's nOCR is trained on subtitle fonts and reads them (731
// notes in KPop, both of the -♪♪ pairs), but it misreads letters (goIden,
// Iike, l don't). So nOCR reads each track once more and only its symbols
// are taken (addSymbols); the letters stay those of the two engines.

// seconvVersion is the Subtitle Edit release whose command line
// converter (seconv) runs nOCR.
const seconvVersion = "5.4.0"

var seconvArchive = tools.Remote{
	Name: "SeConv-" + seconvVersion + "-Linux-x64.tar.gz",
	URL: "https://github.com/SubtitleEdit/subtitleedit/releases/download/v" +
		seconvVersion + "/SeConv-Linux-x64.tar.gz",
	Size:   41745126,
	SHA256: "6d640b4e4dcb49cf8e5b85ecd276d9603b7513178dbbc7ab5c1bec5e44aeda16",
}

// latinNOCR is nOCR's database for Latin scripts, pinned to a commit.
var latinNOCR = tools.Remote{
	Name: "Latin.nocr",
	URL: "https://raw.githubusercontent.com/SubtitleEdit/subtitleedit/" +
		"ab00feee7d03bbe9d92508f3f062e90068c947ed/Ocr/Latin.nocr",
	Size:   537165,
	SHA256: "ecfd38393c8a08ce85ab148e10607c0ff517d0db49876ee6dc2f94c43ec666b2",
}

// nocrTimeout bounds reading one track (KPop's 1,920 captions: 4 s).
const nocrTimeout = 5 * time.Minute

// loadNOCR downloads seconv and the database when missing and returns
// their paths.
func loadNOCR(ctx context.Context, cache string) (seconv, db string, err error) {
	dir := filepath.Join(cache, "ocr")
	seconv = filepath.Join(dir, "seconv-"+seconvVersion, "seconv")
	if _, err := os.Stat(seconv); err != nil {
		archive, err := tools.Fetch(ctx, seconvArchive, dir, nil)
		if err != nil {
			return "", "", err
		}
		err = tools.ExtractTarGz(archive, filepath.Dir(seconv))
		if err := errors.Join(err, os.Remove(archive)); err != nil {
			return "", "", fmt.Errorf("unpack seconv: %w", err)
		}
	}
	db, err = tools.Fetch(ctx, latinNOCR, dir, nil)
	if err != nil {
		return "", "", err
	}
	return seconv, db, nil
}

// readNOCR reads a PGS stream with nOCR and returns each caption's lines,
// in order, with their start times.
func readNOCR(ctx context.Context, seconv, db string, pgs []byte) ([]srtCaption, error) {
	dir, err := os.MkdirTemp("", "mkvauto-nocr-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	sup := filepath.Join(dir, "track.sup")
	if err := os.WriteFile(sup, pgs, 0o600); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, nocrTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, seconv, sup, "subrip",
		"--ocr-engine:nocr", "--ocr-db:"+db, "--outputfolder:"+dir)
	// .NET needs ICU for culture data, which a container may lack.
	cmd.Env = append(os.Environ(), "DOTNET_SYSTEM_GLOBALIZATION_INVARIANT=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("seconv: %w: %s", err, lastLine(out))
	}
	srt, err := os.ReadFile(filepath.Join(dir, "track.srt"))
	if err != nil {
		return nil, fmt.Errorf("seconv output: %w", err)
	}
	return parseSRT(string(srt)), nil
}

func lastLine(out []byte) string {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	return lines[len(lines)-1]
}

// srtCaption is one caption of an SRT file.
type srtCaption struct {
	start time.Duration
	lines []string
}

var (
	srtTime = regexp.MustCompile(`^(\d+):(\d\d):(\d\d),(\d\d\d) -->`)
	srtTags = regexp.MustCompile(`</?[a-zA-Z][^>]*>|\{\\[^}]*\}`)
)

// parseSRT reads the captions of an SRT file, formatting tags removed.
func parseSRT(srt string) []srtCaption {
	var captions []srtCaption
	srt = strings.ReplaceAll(strings.TrimPrefix(srt, "\ufeff"), "\r\n", "\n")
	for _, block := range strings.Split(srt, "\n\n") {
		lines := strings.Split(strings.TrimSpace(block), "\n")
		for index, line := range lines {
			match := srtTime.FindStringSubmatch(line)
			if match == nil {
				continue
			}
			var parts [4]int
			for part := range parts {
				parts[part], _ = strconv.Atoi(match[part+1])
			}
			caption := srtCaption{start: time.Duration(parts[0])*time.Hour +
				time.Duration(parts[1])*time.Minute +
				time.Duration(parts[2])*time.Second +
				time.Duration(parts[3])*time.Millisecond}
			for _, text := range lines[index+1:] {
				caption.lines = append(caption.lines,
					strings.TrimSpace(srtTags.ReplaceAllString(text, "")))
			}
			captions = append(captions, caption)
			break
		}
	}
	return captions
}

// symbolLines pairs nOCR's lines with ours: the lines of the caption
// starting within 50 ms of ours, when it has as many lines. Captions nOCR
// read differently get "".
func symbolLines(captions []Caption, owners []int, lineCount []int,
	nocr []srtCaption) []string {
	matched := make([][]string, len(captions))
	next := 0
	for index, caption := range captions {
		for next < len(nocr) && nocr[next].start < caption.Start-50*time.Millisecond {
			next++
		}
		if next < len(nocr) && nocr[next].start <= caption.Start+50*time.Millisecond &&
			len(nocr[next].lines) == lineCount[index] {
			matched[index] = nocr[next].lines
		}
	}
	result := make([]string, len(owners))
	seen := make([]int, len(captions))
	for line, owner := range owners {
		if matched[owner] != nil {
			result[line] = matched[owner][seen[owner]]
		}
		seen[owner]++
	}
	return result
}

// isSymbol reports whether char is a symbol the engines miss: not a
// letter, digit, space or plain ASCII punctuation.
func isSymbol(char rune) bool {
	return char > unicode.MaxASCII && !unicode.IsLetter(char) &&
		!unicode.IsDigit(char) && !unicode.IsSpace(char) &&
		!strings.ContainsRune("‘’“”", char)
}

// addSymbols puts the symbols of nOCR's reading of a line into ours.
// Where the readings differ and nOCR's side holds a symbol, its symbols
// (and spaces) replace what we read there when that is one or two
// characters (the engines' misreading of it: J, &, s), except as many of
// our characters as nOCR read letters there (Nightmare: our "I" against
// nOCR's "♪ l" is "♪ I", not "♪"); a longer stretch keeps our text and
// gets the symbols beside it.
func addSymbols(ours, nocr string) string {
	if ours == "" || nocr == "" || !strings.ContainsFunc(nocr, isSymbol) {
		return ours
	}
	var merged []rune
	for _, part := range diffRunes([]rune(ours), []rune(nocr)) {
		if part.same || !containsSymbol(part.second) {
			merged = append(merged, part.first...)
			continue
		}
		var symbols []rune
		for _, char := range part.second {
			if isSymbol(char) || unicode.IsSpace(char) {
				symbols = append(symbols, char)
			}
		}
		switch {
		case len(part.first) <= 2:
			// Our characters beyond nOCR's letters misread the symbol;
			// they sit on its side.
			kept := part.first
			drop := max(0, len(kept)-len(part.second)+len(symbols))
			before := startsWithSymbol(part.second)
			if before {
				kept = kept[drop:]
			} else {
				kept = kept[:len(kept)-drop]
			}
			if len(kept) > 0 {
				// A letter kept beside the symbol is a word of its own.
				if before {
					symbols = append(symbols, ' ')
				} else {
					kept = append(slices.Clone(kept), ' ')
				}
			}
			if before {
				merged = append(append(merged, symbols...), kept...)
			} else {
				merged = append(append(merged, kept...), symbols...)
			}
		case startsWithSymbol(part.second):
			merged = append(append(append(merged, symbols...), ' '),
				part.first...)
		default:
			merged = append(append(append(merged, part.first...), ' '),
				symbols...)
		}
	}
	return strings.Join(strings.Fields(string(merged)), " ")
}

// startsWithSymbol reports whether the first symbol of text sits in its
// first half.
func startsWithSymbol(text []rune) bool {
	for index, char := range text {
		if isSymbol(char) {
			return index < len(text)/2
		}
	}
	return false
}

func containsSymbol(text []rune) bool {
	for _, char := range text {
		if isSymbol(char) {
			return true
		}
	}
	return false
}
