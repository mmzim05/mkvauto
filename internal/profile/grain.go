package profile

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"sort"
	"strconv"
	"time"
)

// Grain is measured where the eye sees it: in dark, plain areas. Each
// frame is split into blocks; a block counts when its mean brightness is
// above black (grain is clipped there) but below mid grey, and when it is
// among the flattest of those (little detail at a coarse scale). In such a
// block, what is left after removing each pixel's 3x3 neighbourhood mean
// is grain, as a robust spread (see residualStd).
//
// Two numbers come out, both the median standard deviation over the
// counted blocks in 10-bit code values: fine, at the frame's own size, and
// coarse, after binning 2x2 pixels. Values are full-range 10-bit (0 is
// black, 1023 white) whatever the source bit depth. Clumpy grain keeps more of its
// strength at the coarse scale, so the pair describes both the amount and
// the size of the grain, which is what grain synthesis has to match.
const (
	grainBlock     = 16
	grainDarkMin   = 100 // full-range 10-bit values (ffmpeg gray10le): black 0, white 1023
	grainDarkMax   = 400
	grainFlatShare = 0.25 // flattest share of the dark blocks that is used
	grainMinBlocks = 20   // dark blocks a frame needs to count
)

// blockShape returns a block's mean and its detail: the spread of the
// means of its 4x4-pixel cells (grain averages out in a cell, edges and
// texture do not).
func blockShape(frame []uint16, width, left, top int) (luma, detail float64) {
	const cell = grainBlock / 4
	var cells [16]float64
	sum := 0.0
	for cellRow := 0; cellRow < 4; cellRow++ {
		for cellCol := 0; cellCol < 4; cellCol++ {
			cellSum := 0.0
			for dy := 0; dy < cell; dy++ {
				start := (top+cellRow*cell+dy)*width + left + cellCol*cell
				for dx := 0; dx < cell; dx++ {
					cellSum += float64(frame[start+dx])
				}
			}
			cells[cellRow*4+cellCol] = cellSum / (cell * cell)
			sum += cellSum
		}
	}
	luma = sum / (grainBlock * grainBlock)
	variance := 0.0
	for _, cellMean := range cells {
		variance += (cellMean - luma) * (cellMean - luma)
	}
	return luma, math.Sqrt(variance / 16)
}

// residualStd is the spread, over a size x size block at (left, top), of
// each pixel minus the mean of its 3x3 neighbourhood. It is a robust
// standard deviation (1.4826 times the median absolute residual): grain
// touches every pixel, while the steps of an 8-bit gradient and stray
// edges touch few, so they do not count as grain. It returns -1 when the
// block does not fit with a one-pixel border.
func residualStd(frame []uint16, width, height, left, top, size int) float64 {
	if left < 1 || top < 1 || left+size+1 > width || top+size+1 > height {
		return -1
	}
	residuals := make([]int, 0, size*size)
	for py := top; py < top+size; py++ {
		for px := left; px < left+size; px++ {
			neighbourhood := 0
			for dy := -1; dy <= 1; dy++ {
				start := (py + dy) * width
				for dx := -1; dx <= 1; dx++ {
					neighbourhood += int(frame[start+px+dx])
				}
			}
			// Nine times the residual, kept whole.
			residual := 9*int(frame[py*width+px]) - neighbourhood
			if residual < 0 {
				residual = -residual
			}
			residuals = append(residuals, residual)
		}
	}
	sort.Ints(residuals)
	mid := len(residuals) / 2
	middle := float64(residuals[mid])
	if len(residuals)%2 == 0 {
		middle = float64(residuals[mid-1]+residuals[mid]) / 2
	}
	return 1.4826 * middle / 9
}

// bin2 averages 2x2 pixels.
func bin2(frame []uint16, width, height int) []uint16 {
	halfWidth, halfHeight := width/2, height/2
	out := make([]uint16, halfWidth*halfHeight)
	for py := 0; py < halfHeight; py++ {
		for px := 0; px < halfWidth; px++ {
			i := 2*py*width + 2*px
			sum := uint32(frame[i]) + uint32(frame[i+1]) +
				uint32(frame[i+width]) + uint32(frame[i+width+1])
			out[py*halfWidth+px] = uint16((sum + 2) / 4)
		}
	}
	return out
}

// frameReader reads the luma of a video as 10-bit frames from ffmpeg.
type frameReader struct {
	cmd           *exec.Cmd
	reader        *bufio.Reader
	width, height int
}

// openFrames starts decoding seconds of path from at, fps frames a second.
func openFrames(ctx context.Context, path string, at, seconds float64,
	fps int) (*frameReader, error) {
	return openFramesWith(ctx, path, []string{
		"-ss", strconv.FormatFloat(at, 'f', 2, 64),
		"-t", strconv.FormatFloat(seconds, 'f', 2, 64)}, fmt.Sprintf("fps=%d", fps))
}

// openFramesWith starts decoding path with ffmpeg's input options before
// it and the filter (frames to take) before the conversion to 10 bits.
func openFramesWith(ctx context.Context, path string, input []string,
	filter string) (*frameReader, error) {
	width, height, err := frameSize(ctx, path)
	if err != nil {
		return nil, err
	}
	return openFramesSized(ctx, path, input, filter, width, height)
}

// openFramesSized is openFramesWith for frames the filter gives another size
// (a chroma plane).
func openFramesSized(ctx context.Context, path string, input []string,
	filter string, width, height int) (*frameReader, error) {
	args := append([]string{"-v", "error"}, input...)
	args = append(args, "-i", path, "-an", "-sn", "-dn",
		"-fps_mode", "passthrough", "-vf", filter+",format=gray10le",
		"-f", "rawvideo", "-")
	cmd := command(ctx, "ffmpeg", args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("ffmpeg pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start ffmpeg: %w", err)
	}
	return &frameReader{cmd: cmd, reader: bufio.NewReaderSize(stdout, 1<<20),
		width: width, height: height}, nil
}

// next returns the next frame, or nil at the end.
func (f *frameReader) next() ([]uint16, error) {
	frame := make([]uint16, f.width*f.height)
	err := binary.Read(f.reader, binary.LittleEndian, frame)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return frame, nil
}

// close waits for ffmpeg after the last frame.
func (f *frameReader) close() error {
	if err := f.cmd.Wait(); err != nil {
		return fmt.Errorf("ffmpeg: %w", err)
	}
	return nil
}

// fail stops ffmpeg after a read error, which is the one to report;
// ffmpeg's own end is added for context.
func (f *frameReader) fail(err error) error {
	killErr := f.cmd.Process.Kill()
	waitErr := f.cmd.Wait()
	return fmt.Errorf("read frames: %w", errors.Join(err, killErr, waitErr))
}

// frameSize reads the first video stream's size.
func frameSize(ctx context.Context, path string) (width, height int, err error) {
	out, err := run(ctx, 30*time.Second, "ffprobe", "-v", "error",
		"-select_streams", "v:0", "-show_entries", "stream=width,height",
		"-of", "csv=p=0:s=x", path)
	if err != nil {
		return 0, 0, err
	}
	_, err = fmt.Sscanf(string(out), "%dx%d", &width, &height)
	if err != nil || width < 2 || height < 2 {
		return 0, 0, fmt.Errorf("no video size in %q", out)
	}
	return width, height, nil
}
