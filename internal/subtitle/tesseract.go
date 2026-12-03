package subtitle

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"strings"

	"github.com/mmzim/mkvauto/internal/proc"
)

// imageBorder is the white margin put around a line before OCR: both
// engines read letters that touch the edge poorly.
const imageBorder = 8

// readTesseract reads one line of text with Tesseract's LSTM engine.
func readTesseract(ctx context.Context, ink *image.Gray) (string, error) {
	var picture bytes.Buffer
	if err := png.Encode(&picture, withBorder(ink, imageBorder)); err != nil {
		return "", fmt.Errorf("tesseract: %w", err)
	}
	cmd := proc.Command(ctx, "tesseract", "stdin", "stdout",
		"--psm", "7", "--oem", "1", "-l", "eng", "tsv")
	cmd.Stdin = &picture
	// One line is too small to share out: keep Tesseract to one thread,
	// since mkvauto runs one process per thread.
	cmd.Env = append(os.Environ(), "OMP_THREAD_LIMIT=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("tesseract: %w: %s", err,
			strings.TrimSpace(stderr.String()))
	}
	return tesseractWords(out), nil
}

// tesseractWords joins the words (level 5 rows) of Tesseract's TSV
// output with single spaces. The rows are split by hand: a word may hold
// a quote mark, which a CSV reader would take for quoting.
func tesseractWords(tsv []byte) string {
	const wordLevel, textColumn = "5", 11
	var words []string
	for _, row := range strings.Split(string(tsv), "\n") {
		fields := strings.Split(row, "\t")
		if len(fields) <= textColumn || fields[0] != wordLevel {
			continue
		}
		if text := strings.TrimSpace(fields[textColumn]); text != "" {
			words = append(words, text)
		}
	}
	return strings.Join(words, " ")
}

// tesseractVersion returns Tesseract's version, or an error when it is
// not installed.
func tesseractVersion() (string, error) {
	out, err := exec.Command("tesseract", "--version").Output()
	if err != nil {
		return "", fmt.Errorf("tesseract not found: %w", err)
	}
	first, _, _ := strings.Cut(string(out), "\n")
	return strings.TrimSpace(first), nil
}

// withBorder returns ink on a white canvas with border pixels of margin
// on every side.
func withBorder(ink *image.Gray, border int) *image.Gray {
	bounds := ink.Bounds()
	canvas := image.NewGray(image.Rect(0, 0, bounds.Dx()+2*border,
		bounds.Dy()+2*border))
	for index := range canvas.Pix {
		canvas.Pix[index] = 255
	}
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		from := ink.PixOffset(bounds.Min.X, y)
		to := canvas.PixOffset(border, y-bounds.Min.Y+border)
		copy(canvas.Pix[to:to+bounds.Dx()], ink.Pix[from:from+bounds.Dx()])
	}
	return canvas
}
