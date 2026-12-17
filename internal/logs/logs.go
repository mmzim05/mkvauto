// Package logs is the log entry every part of the app reports with: where
// it came from, how serious it is, and what happened.
package logs

import (
	"fmt"
	"time"
)

// Level is how serious an entry is.
type Level string

// The levels an entry has.
const (
	Info  Level = "info"
	Warn  Level = "warn"
	Error Level = "error"
)

// Entry is one thing that happened. Source says whose it is: a drive
// ("/dev/sr0"), an encode ("encode:<item id>"), or "" for the app.
type Entry struct {
	Time    time.Time `json:"time"`
	Source  string    `json:"source"`
	Level   Level     `json:"level"`
	Message string    `json:"message"`
}

// New is an entry of the given level made now.
func New(source string, level Level, format string, args ...interface{}) Entry {
	return Entry{Time: time.Now(), Source: source, Level: level,
		Message: fmt.Sprintf(format, args...)}
}

// Infof is an informational entry.
func Infof(source, format string, args ...interface{}) Entry {
	return New(source, Info, format, args...)
}

// Warnf is an entry about something that went wrong but did not stop the work.
func Warnf(source, format string, args ...interface{}) Entry {
	return New(source, Warn, format, args...)
}

// Errorf is an entry about something that failed.
func Errorf(source, format string, args ...interface{}) Entry {
	return New(source, Error, format, args...)
}

// Line is the entry as a line of text for a log file: "[source] message".
func (e Entry) Line() string {
	if e.Source == "" {
		return e.Message
	}
	return "[" + e.Source + "] " + e.Message
}
