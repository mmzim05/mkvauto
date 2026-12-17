package logs

import (
	"bufio"
	"encoding/json"
	"os"
	"sync"
)

// Journal keeps the warnings and errors on disk, one JSON entry a line, so
// they outlive a restart and a crash. When the file passes maxBytes it is
// moved to <path>.1 (replacing the older one).
type Journal struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
}

// NewJournal is a journal in the file at path.
func NewJournal(path string, maxBytes int64) *Journal {
	return &Journal{path: path, maxBytes: maxBytes}
}

// Append writes the entry when it is a warning or an error; the rest are
// not kept. A failed write is returned for the caller to show somewhere
// else: the journal cannot log its own failure.
func (j *Journal) Append(entry Entry) error {
	if entry.Level == Info || j.path == "" {
		return nil
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if info, err := os.Stat(j.path); err == nil && info.Size() > j.maxBytes {
		if err := os.Rename(j.path, j.path+".1"); err != nil {
			return err
		}
	}
	file, err := os.OpenFile(j.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(append(line, '\n'))
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	return err
}

// Last reads the last n entries, the older file first; lines that do not
// parse are skipped.
func (j *Journal) Last(n int) []Entry {
	j.mu.Lock()
	defer j.mu.Unlock()
	var entries []Entry
	for _, path := range []string{j.path + ".1", j.path} {
		file, err := os.Open(path)
		if err != nil {
			continue
		}
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
		for scanner.Scan() {
			var entry Entry
			if json.Unmarshal(scanner.Bytes(), &entry) == nil {
				entries = append(entries, entry)
			}
		}
		file.Close()
	}
	if len(entries) > n {
		entries = entries[len(entries)-n:]
	}
	return entries
}
