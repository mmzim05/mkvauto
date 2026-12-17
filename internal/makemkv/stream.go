package makemkv

import (
	"bufio"
	"context"
	"io"
)

// maxLine is the longest line of makemkvcon output that is read.
const maxLine = 1 << 20

// forEachLine calls handle with each line of r until r ends or ctx is
// done.
func forEachLine(ctx context.Context, r io.Reader, handle func(line string)) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64<<10), maxLine)
	for scanner.Scan() {
		if ctx.Err() != nil {
			return
		}
		handle(scanner.Text())
	}
}

// offer sends value on ch unless the receiver is not ready or ch is nil:
// output of a program must never wait for whoever shows it.
func offer[T any](ch chan<- T, value T) {
	if ch == nil {
		return
	}
	select {
	case ch <- value:
	default:
	}
}
