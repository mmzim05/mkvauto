package rescue

import (
	"bytes"
	"fmt"
	"io"
	"os"
)

// UnitSize is the size of an AACS aligned unit: 32 source packets of 192
// bytes. Encrypted film data is never all zero, so a zero unit is a place
// the disc could not be read.
const UnitSize = 6144

// readChunk is a whole number of units read at once.
const readChunk = 170 * UnitSize

// FindDamage returns the stretches of the stream file that are all zero,
// neighbouring units joined.
func FindDamage(path string) ([]Range, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("find damage: %w", err)
	}
	defer file.Close()
	var damage []Range
	buffer := make([]byte, readChunk)
	zero := make([]byte, UnitSize)
	var offset int64
	for {
		count, err := io.ReadFull(file, buffer)
		for at := 0; at+UnitSize <= count; at += UnitSize {
			if bytes.Equal(buffer[at:at+UnitSize], zero) {
				damage = joinRange(damage, Range{
					Start: offset + int64(at),
					End:   offset + int64(at) + UnitSize,
				})
			}
		}
		offset += int64(count)
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return damage, nil
		}
		if err != nil {
			return nil, fmt.Errorf("find damage in %s: %w", path, err)
		}
	}
}

// joinRange appends next, or extends the last range when they touch.
func joinRange(ranges []Range, next Range) []Range {
	last := len(ranges) - 1
	if last >= 0 && ranges[last].End == next.Start {
		ranges[last].End = next.End
		return ranges
	}
	return append(ranges, next)
}
