package subtitle

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Options says how Convert reads subtitles.
type Options struct {
	// Cache is the folder for downloaded engines and models; empty uses
	// mkvauto's folder in the user's cache.
	Cache string
	// Threads limits the CPU threads (0: all).
	Threads int
	// Vision, when set, lends a vision model to settle the lines the two
	// engines read differently, and returns how to give it back.
	Vision func(ctx context.Context) (Vision, func() error, error)
}

// Result is a subtitle track turned into text.
type Result struct {
	// ASS holds every caption; ForcedASS only those the disc flags
	// forced (empty when none are).
	ASS       string
	ForcedASS string
	Captions  int
	Forced    int
	// Starts is when each caption starts.
	Starts []time.Duration
	// SoundOnly: the captions only describe sounds (see soundOnly).
	SoundOnly bool
	// Engines names what read the text; Notes says what was missing.
	Engines string
	Notes   []string
	// Disputed counts the lines the engines read differently, Settled
	// those of them the vision model decided.
	Disputed int
	Settled  int
	// Symbols counts the lines nOCR added symbols to.
	Symbols int
}

// straightQuotes undoes curly quotes: the engines disagree on which
// they see, and subtitle fonts draw plain ones.
var straightQuotes = strings.NewReplacer("\u2018", "'", "\u2019", "'",
	"\u201c", "\"", "\u201d", "\"")

// Progress reports how much of a conversion is done (0 to 1).
type Progress func(done float64)

// Convert reads a PGS stream and turns its captions into text. Both OCR
// engines read every line; where they differ the merge rules decide, or
// the vision model when one is lent. A missing engine leaves the other on
// its own; with neither, Convert fails.
func Convert(ctx context.Context, sup io.Reader, opts Options,
	progress Progress) (Result, error) {
	pgs, err := io.ReadAll(sup)
	if err != nil {
		return Result{}, fmt.Errorf("read subtitles: %w", err)
	}
	captions, err := ReadPGS(bytes.NewReader(pgs))
	if err != nil {
		return Result{}, err
	}
	if opts.Cache == "" {
		cache, err := os.UserCacheDir()
		if err != nil {
			return Result{}, fmt.Errorf("find the cache folder: %w", err)
		}
		opts.Cache = filepath.Join(cache, "mkvauto")
	}
	result := Result{Captions: len(captions)}
	var lines []line
	var owners []int // the caption of each line
	lineCount := make([]int, len(captions))
	for index, caption := range captions {
		result.Starts = append(result.Starts, caption.Start)
		if caption.Forced {
			result.Forced++
		}
		for _, ink := range splitLines(caption) {
			lines = append(lines, ink)
			owners = append(owners, index)
			lineCount[index]++
		}
	}
	threads := opts.Threads
	if threads <= 0 {
		threads = runtime.NumCPU()
	}
	readings, err := readAll(ctx, lines, opts, threads, &result, progress)
	if err != nil {
		return result, err
	}
	addAllSymbols(ctx, pgs, captions, owners, lineCount, readings, opts,
		&result)
	texts := make([]textCaption, len(captions))
	for index, caption := range captions {
		texts[index] = textCaption{start: caption.Start, end: caption.End,
			forced: caption.Forced, screenWidth: caption.ScreenWidth,
			screenHeight: caption.ScreenHeight}
	}
	for index, ink := range lines {
		owner := &texts[owners[index]]
		owner.lines = append(owner.lines,
			newTextLine(straightQuotes.Replace(readings[index]), ink))
	}
	result.SoundOnly = soundOnly(texts)
	result.ASS = writeASS(texts)
	var forced []textCaption
	for _, caption := range texts {
		if caption.forced {
			forced = append(forced, caption)
		}
	}
	if len(forced) > 0 {
		result.ForcedASS = writeASS(forced)
	}
	return result, nil
}

// readAll reads every line with both engines (Tesseract on threads
// processes beside PP-OCR) and settles where they differ.
func readAll(ctx context.Context, lines []line, opts Options, threads int,
	result *Result, progress Progress) ([]string, error) {
	report := newProgress(progress, 2*len(lines))
	var tesseract, ppocrText []string
	var tesseractErr, ppocrErr error
	if _, err := tesseractVersion(); err != nil {
		tesseractErr = err
	}
	engine, err := loadPPOCR(ctx, opts.Cache, threads, nil)
	if err != nil {
		ppocrErr = err
	}
	var wait sync.WaitGroup
	if tesseractErr == nil {
		wait.Go(func() {
			tesseract, tesseractErr = readTesseractAll(ctx, lines, threads,
				report)
		})
	}
	if ppocrErr == nil {
		wait.Go(func() {
			ppocrText, ppocrErr = readPPOCRAll(engine, lines, report)
			ppocrErr = errors.Join(ppocrErr, engine.close())
		})
	}
	wait.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch {
	case tesseractErr != nil && ppocrErr != nil:
		return nil, fmt.Errorf("no OCR engine: %w",
			errors.Join(tesseractErr, ppocrErr))
	case tesseractErr != nil:
		result.Engines = "PP-OCR"
		result.Notes = append(result.Notes, "Tesseract not used: "+
			tesseractErr.Error())
		return ppocrText, nil
	case ppocrErr != nil:
		result.Engines = "Tesseract"
		result.Notes = append(result.Notes, "PP-OCR not used: "+
			ppocrErr.Error())
		return tesseract, nil
	}
	result.Engines = "Tesseract + PP-OCR"
	return settle(ctx, lines, tesseract, ppocrText, opts, result), nil
}

// settle merges the two readings of each line; the lines they read
// differently go to the vision model when there is one.
func settle(ctx context.Context, lines []line, tesseract, ppocrText []string,
	opts Options, result *Result) []string {
	merged := make([]string, len(lines))
	var disputed []int
	for index := range lines {
		merged[index] = mergeReadings(tesseract[index], ppocrText[index])
		if tesseract[index] != ppocrText[index] {
			disputed = append(disputed, index)
		}
	}
	result.Disputed = len(disputed)
	if len(disputed) == 0 || opts.Vision == nil {
		return merged
	}
	vision, release, err := opts.Vision(ctx)
	if err != nil {
		result.Notes = append(result.Notes, "vision model not used: "+
			err.Error())
		return merged
	}
	result.Engines += " + vision model"
	for _, index := range disputed {
		reading, err := vision.read(ctx, lines[index].ink)
		if err != nil {
			result.Notes = append(result.Notes, fmt.Sprintf(
				"vision model stopped after %d of %d lines: %v",
				result.Settled, len(disputed), err))
			break
		}
		merged[index] = pipesToI(closestReading(reading, merged[index],
			ppocrText[index], tesseract[index]))
		result.Settled++
	}
	if err := release(); err != nil {
		result.Notes = append(result.Notes, err.Error())
	}
	return merged
}

// readTesseractAll reads the lines with Tesseract, threads at a time.
func readTesseractAll(ctx context.Context, lines []line, threads int,
	report func()) ([]string, error) {
	texts := make([]string, len(lines))
	jobs := make(chan int)
	var wait sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	for range threads {
		wait.Go(func() {
			for index := range jobs {
				text, err := readTesseract(ctx, lines[index].ink)
				if err != nil {
					mu.Lock()
					firstErr = firstError(firstErr, err)
					mu.Unlock()
				}
				texts[index] = text
				report()
			}
		})
	}
	for index := range lines {
		if ctx.Err() != nil {
			break
		}
		jobs <- index
	}
	close(jobs)
	wait.Wait()
	return texts, firstErr
}

// readPPOCRAll reads the lines with PP-OCR.
func readPPOCRAll(engine *ppocr, lines []line,
	report func()) ([]string, error) {
	texts := make([]string, len(lines))
	for index, ink := range lines {
		text, err := engine.read(ink.ink)
		if err != nil {
			return nil, err
		}
		texts[index] = text
		report()
	}
	return texts, nil
}

// newProgress returns a counter that reports done steps of total.
func newProgress(progress Progress, total int) func() {
	var mu sync.Mutex
	done := 0
	return func() {
		if progress == nil || total == 0 {
			return
		}
		mu.Lock()
		done++
		value := float64(done) / float64(total)
		mu.Unlock()
		progress(value)
	}
}

// firstError keeps the first error.
func firstError(first, next error) error {
	if first != nil {
		return first
	}
	return next
}

// Describe sums a result up for the settings reasons.
func (r Result) Describe() string {
	text := fmt.Sprintf("%d captions read with %s", r.Captions, r.Engines)
	if r.Disputed > 0 {
		text += fmt.Sprintf("; %d lines read differently", r.Disputed)
		if r.Settled > 0 {
			text += fmt.Sprintf(", %d settled by the vision model", r.Settled)
		}
	}
	if r.Symbols > 0 {
		text += fmt.Sprintf("; symbols added to %d lines", r.Symbols)
	}
	if len(r.Notes) > 0 {
		text += " (" + strings.Join(r.Notes, "; ") + ")"
	}
	return text
}

// addAllSymbols reads the track with nOCR and puts the symbols it sees
// (♪ and the like) into the readings. Without nOCR the readings stay.
func addAllSymbols(ctx context.Context, pgs []byte, captions []Caption,
	owners, lineCount []int, readings []string, opts Options, result *Result) {
	seconv, db, err := loadNOCR(ctx, opts.Cache)
	var nocr []srtCaption
	if err == nil {
		nocr, err = readNOCR(ctx, seconv, db, pgs)
	}
	if err != nil {
		result.Notes = append(result.Notes, "symbols not read (nOCR): "+
			err.Error())
		return
	}
	result.Engines += " + nOCR symbols"
	for index, other := range symbolLines(captions, owners, lineCount, nocr) {
		if symbols := addSymbols(readings[index], other); symbols != readings[index] {
			readings[index] = symbols
			result.Symbols++
		}
	}
}
