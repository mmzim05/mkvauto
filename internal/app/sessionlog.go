package app

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// Files in the state folder the problem report reads.
const (
	sessionLogFile = "mkvauto.log"
	stderrFile     = "stderr.log"
	errorsFile     = "errors.log"
)

// openSessionLog starts this session's log. The last session's log stays
// as mkvauto.log.1, and what the program writes to stderr (a crash's stack
// trace, for one) goes to stderr.log, the last one kept as stderr.log.1,
// so a crash can still be looked at after the restart.
func openSessionLog(dir string) (*os.File, error) {
	path := filepath.Join(dir, sessionLogFile)
	if err := os.Rename(path, path+".1"); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("keep the last session's log: %w", err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, fmt.Errorf("failed to open log file: %w", err)
	}
	if err := captureStderr(filepath.Join(dir, stderrFile)); err != nil {
		fmt.Fprintf(file, "stderr is not kept: %v\n", err)
	}
	return file, nil
}

// captureStderr points file descriptor 2 at path, keeping the last one as
// path.1. A Go crash writes its trace there, whatever started the program.
func captureStderr(path string) error {
	if err := os.Rename(path, path+".1"); err != nil && !os.IsNotExist(err) {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	return syscall.Dup3(int(file.Fd()), int(os.Stderr.Fd()), 0)
}
