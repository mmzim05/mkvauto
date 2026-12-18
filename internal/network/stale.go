package network

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// A GVFS mount can go stale: gio still lists it and the host answers, but
// every read through its FUSE path fails with an input/output error. Only
// unmounting it and mounting it again (with the saved login) brings it back,
// so Resolve does that by itself, and Remounting does it between the tries
// of a long job such as a send.

// probeTimeout bounds reading a mount's folder: a hung server is slow, not
// stale, and is left alone.
const probeTimeout = 10 * time.Second

// gio runs the gio command; tests replace it.
var gio = func(ctx context.Context, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, "gio", args...).Output()
}

// probe reads the first entry of the folder at path; tests replace it.
var probe = func(path string) error {
	done := make(chan error, 1)
	go func() {
		dir, err := os.Open(path)
		if err != nil {
			done <- err
			return
		}
		defer dir.Close()
		if _, err := dir.Readdirnames(1); err != nil && !errors.Is(err, io.EOF) {
			done <- err
			return
		}
		done <- nil
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(probeTimeout):
		return fmt.Errorf("%s did not answer in %s", path, probeTimeout)
	}
}

// Stale reports whether err is what a dead mount gives: an input/output
// error, a lost connection or a stale handle.
func Stale(err error) bool {
	for _, errno := range []syscall.Errno{syscall.EIO, syscall.ENOTCONN,
		syscall.ESTALE, syscall.ENODEV} {
		if errors.Is(err, errno) {
			return true
		}
	}
	return false
}

// Mounted reports whether address is mounted and answers: gio knows it and
// its folder can be read.
func Mounted(address string) bool {
	local, err := localPath(address)
	return err == nil && !Stale(probe(local))
}

// unmount drops the mount that holds address.
func unmount(address string) error {
	ctx, cancel := context.WithTimeout(context.Background(), mountTimeout)
	defer cancel()
	if out, err := gio(ctx, "mount", "--unmount", address); err != nil {
		return fmt.Errorf("unmount %s: %w: %s", address, err, out)
	}
	return nil
}

// Remounting runs work. While it fails and address is no longer mounted
// (or went stale), it mounts the address again, waits a moment and runs
// work once more, at most tries more times: one dropped connection must
// not fail a whole queue of sends. again is told about each new try. Other
// failures, and a work that fails with the mount healthy, end it.
func Remounting(ctx context.Context, address string, tries int,
	wait time.Duration, again func(try int, cause error), work func() error) error {
	err := work()
	if !IsRemote(address) {
		return err
	}
	for try := 1; err != nil && try <= tries && ctx.Err() == nil &&
		!Mounted(address); try++ {
		again(try, err)
		select {
		case <-ctx.Done():
			return err
		case <-time.After(wait):
		}
		if _, mountErr := Resolve(address); mountErr != nil {
			return fmt.Errorf("%w; mounting it again: %w", err, mountErr)
		}
		err = work()
	}
	return err
}
