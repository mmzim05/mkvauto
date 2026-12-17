package app

import (
	"fmt"
	"strings"
	"sync"

	"github.com/mmzim/mkvauto/internal/logs"
)

const (
	maxLogLines       = 5000 // all entries
	maxSourceLogLines = 3000 // per drive or encode
)

// logStore keeps recent log entries, overall and per source (a drive or an
// encode), for the log popups of the cards.
type logStore struct {
	mu       sync.Mutex
	all      []logs.Entry
	bySource map[string][]logs.Entry
}

func newLogStore() *logStore {
	return &logStore{bySource: map[string][]logs.Entry{}}
}

// add records an entry.
func (s *logStore) add(entry logs.Entry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.all = appendCapped(s.all, entry, maxLogLines)
	if entry.Source != "" {
		s.bySource[entry.Source] = appendCapped(s.bySource[entry.Source],
			entry, maxSourceLogLines)
	}
}

// entries returns the entries of one source, or all of them for "".
func (s *logStore) entries(source string) []logs.Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	src := s.all
	if source != "" {
		src = s.bySource[source]
	}
	return append([]logs.Entry{}, src...)
}

// lines returns the entries of one source as lines of text.
func (s *logStore) lines(source string) []string {
	var lines []string
	for _, entry := range s.entries(source) {
		lines = append(lines, entry.Line())
	}
	return lines
}

// sourceText is the last n entries of a source as lines of text, each with
// its time.
func (s *logStore) sourceText(source string, n int) string {
	entries := s.entries(source)
	if len(entries) > n {
		entries = entries[len(entries)-n:]
	}
	var text strings.Builder
	for _, entry := range entries {
		fmt.Fprintf(&text, "%s %-5s %s\n", entry.Time.Format("15:04:05"), entry.Level, entry.Line())
	}
	return text.String()
}

// reset forgets a source's entries, e.g. when a drive starts a new disc.
func (s *logStore) reset(source string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.bySource, source)
}

func appendCapped(entries []logs.Entry, entry logs.Entry, max int) []logs.Entry {
	entries = append(entries, entry)
	if len(entries) > max {
		entries = entries[len(entries)-max:]
	}
	return entries
}

// GetLogs returns recent log entries of a drive ("/dev/sr0"), an encode
// ("encode:<item id>"), or all of them for "".
func (a *App) GetLogs(source string) []logs.Entry {
	return a.logs.entries(source)
}
