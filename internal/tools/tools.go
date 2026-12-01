// Package tools holds helper programs built into the mkvauto binary, so a
// user installs nothing extra. They are built from pinned sources by
// scripts/ (go generate ./internal/tools) before go build; a build without
// them falls back to a copy on the PATH.
package tools

//go:generate bash ../../scripts/build-grav1synth.sh

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
)

//go:embed all:bin
var bundled embed.FS

var (
	grav1synthOnce sync.Once
	grav1synthPath string
	grav1synthErr  error
)

// Grav1synth returns the path of a grav1synth binary (AV1 grain tables):
// the one built into mkvauto, unpacked into the user's cache folder, else
// one on the PATH.
func Grav1synth() (string, error) {
	grav1synthOnce.Do(func() {
		grav1synthPath, grav1synthErr = unpack("grav1synth")
		if errors.Is(grav1synthErr, fs.ErrNotExist) {
			grav1synthPath, grav1synthErr = exec.LookPath("grav1synth")
		}
	})
	return grav1synthPath, grav1synthErr
}

// unpack writes a bundled program to the cache folder under a name that
// carries its hash, so an upgraded mkvauto never runs an older copy.
func unpack(name string) (string, error) {
	data, err := bundled.ReadFile("bin/" + name)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("find cache folder: %w", err)
	}
	dir := filepath.Join(cache, "mkvauto", "bin")
	path := filepath.Join(dir, name+"-"+hex.EncodeToString(sum[:6]))
	if info, err := os.Stat(path); err == nil && info.Size() == int64(len(data)) {
		return path, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create %s: %w", dir, err)
	}
	// Write beside it and rename, so a concurrent start never runs a
	// half-written file.
	tmp, err := os.CreateTemp(dir, name+"-*.tmp")
	if err != nil {
		return "", fmt.Errorf("unpack %s: %w", name, err)
	}
	// fail reports err, plus any trouble removing the half-written file.
	fail := func(err error) (string, error) {
		return "", errors.Join(fmt.Errorf("unpack %s: %w", name, err),
			os.Remove(tmp.Name()))
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(errors.Join(err, tmp.Close()))
	}
	if err := tmp.Close(); err != nil {
		return fail(err)
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		return fail(err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fail(err)
	}
	return path, nil
}
