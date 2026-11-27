package app

import (
	"regexp"
	"sync"
)

// Log lines are tagged with where they came from: "[/dev/sr0] ..." for a
// drive, "[encode:<item id>] ..." for an encode. The tag selects the log a
// card shows.
var logSourcePattern = regexp.MustCompile(`^\[([^\]]+)\] ?`)

const (
	maxLogLines       = 5000 // all lines
	maxSourceLogLines = 3000 // per drive or encode
)

// logStore keeps recent log lines, overall and per source.
type logStore struct {
	mu       sync.Mutex
	all      []string
	bySource map[string][]string
}

func newLogStore() *logStore {
	return &logStore{bySource: map[string][]string{}}
}

// add records a line and returns its source ("" when untagged).
func (s *logStore) add(line string) string {
	source := ""
	if m := logSourcePattern.FindStringSubmatch(line); m != nil {
		source = m[1]
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.all = appendCapped(s.all, line, maxLogLines)
	if source != "" {
		s.bySource[source] = appendCapped(s.bySource[source], line,
			maxSourceLogLines)
	}
	return source
}

// lines returns the lines of one source, or all lines for "".
func (s *logStore) lines(source string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	src := s.all
	if source != "" {
		src = s.bySource[source]
	}
	return append([]string{}, src...)
}

// reset forgets a source's lines, e.g. when a drive starts a new disc.
func (s *logStore) reset(source string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.bySource, source)
}

func appendCapped(lines []string, line string, max int) []string {
	lines = append(lines, line)
	if len(lines) > max {
		lines = lines[len(lines)-max:]
	}
	return lines
}

// GetLogs returns recent log lines of a drive ("/dev/sr0"), an encode
// ("encode:<item id>"), or all lines for "".
func (a *App) GetLogs(source string) []string {
	return a.logs.lines(source)
}
