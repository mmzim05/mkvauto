package detach

import (
	"io"
	"os"
	"time"
)

// TailPoll is how often a followed log is read for new output.
const TailPoll = 500 * time.Millisecond

// Tail sends the lines of the log at path from offset on (split at
// carriage returns too, as HandBrake redraws its progress) until stop is
// closed; then it reads what is left and returns.
func Tail(path string, offset int64, lines chan<- string, stop <-chan struct{}) {
	var file *os.File
	defer func() {
		if file != nil {
			file.Close()
		}
	}()
	var line []byte
	buf := make([]byte, 32<<10)
	for {
		stopping := false
		select {
		case <-stop:
			stopping = true
		default:
		}
		if file == nil {
			if f, err := os.Open(path); err == nil {
				if _, err := f.Seek(offset, io.SeekStart); err == nil {
					file = f
				} else {
					f.Close()
				}
			}
		}
		for file != nil {
			n, err := file.Read(buf)
			for _, b := range buf[:n] {
				if b == '\n' || b == '\r' {
					if len(line) > 0 {
						lines <- string(line)
						line = line[:0]
					}
					continue
				}
				line = append(line, b)
			}
			if err != nil || n == 0 {
				break
			}
		}
		if stopping {
			if len(line) > 0 {
				lines <- string(line)
			}
			return
		}
		select {
		case <-stop:
		case <-time.After(TailPoll):
		}
	}
}
