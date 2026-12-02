package tools

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// Remote is a file mkvauto downloads on first use instead of carrying it:
// a pinned URL, its size and its SHA-256.
type Remote struct {
	Name   string
	URL    string
	Size   int64
	SHA256 string
}

// Progress reports a download: bytes done of total.
type Progress func(done, total int64)

// Fetch downloads remote into dir unless a copy with the right size is
// already there, and returns its path. The file is checked against its
// SHA-256 before it takes its name, so a cut download is never used.
func Fetch(ctx context.Context, remote Remote, dir string,
	progress Progress) (string, error) {
	path := filepath.Join(dir, remote.Name)
	if info, err := os.Stat(path); err == nil && info.Size() == remote.Size {
		return path, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create %s: %w", dir, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, remote.URL, nil)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", remote.Name, err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", remote.Name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download %s: %s", remote.Name, resp.Status)
	}
	tmp, err := os.CreateTemp(dir, remote.Name+"-*.part")
	if err != nil {
		return "", fmt.Errorf("download %s: %w", remote.Name, err)
	}
	fail := func(err error) (string, error) {
		return "", errors.Join(fmt.Errorf("download %s: %w", remote.Name, err),
			os.Remove(tmp.Name()))
	}
	hash := sha256.New()
	counter := &countingWriter{total: remote.Size, progress: progress}
	_, err = io.Copy(io.MultiWriter(tmp, hash, counter), resp.Body)
	if err := errors.Join(err, tmp.Close()); err != nil {
		return fail(err)
	}
	if sum := hex.EncodeToString(hash.Sum(nil)); sum != remote.SHA256 {
		return fail(fmt.Errorf("damaged download (SHA-256 %s, want %s)",
			sum, remote.SHA256))
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fail(err)
	}
	return path, nil
}

// countingWriter reports how much of a download has arrived.
type countingWriter struct {
	done, total int64
	progress    Progress
}

func (w *countingWriter) Write(data []byte) (int, error) {
	w.done += int64(len(data))
	if w.progress != nil {
		w.progress(w.done, w.total)
	}
	return len(data), nil
}

// ExtractZipFile writes the zip member named member to path, replacing it
// through a rename.
func ExtractZipFile(archive, member, path string) error {
	files, err := zip.OpenReader(archive)
	if err != nil {
		return fmt.Errorf("open %s: %w", filepath.Base(archive), err)
	}
	defer files.Close()
	for _, file := range files.File {
		if file.Name != member {
			continue
		}
		reader, err := file.Open()
		if err != nil {
			return fmt.Errorf("read %s: %w", member, err)
		}
		defer reader.Close()
		return writeAtomically(path, reader, 0o755)
	}
	return fmt.Errorf("%s has no %s", filepath.Base(archive), member)
}

// ExtractTarGz unpacks a .tar.gz archive into dir, dropping the first
// path element (the archive's own folder). Every entry must stay inside
// dir, links included.
func ExtractTarGz(archive, dir string) error {
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer file.Close()
	unzipped, err := gzip.NewReader(file)
	if err != nil {
		return fmt.Errorf("read %s: %w", filepath.Base(archive), err)
	}
	defer unzipped.Close()
	entries := tar.NewReader(unzipped)
	for {
		header, err := entries.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read %s: %w", filepath.Base(archive), err)
		}
		_, name, _ := strings.Cut(filepath.ToSlash(header.Name), "/")
		if name == "" {
			continue
		}
		target := filepath.Join(dir, filepath.FromSlash(name))
		if !inside(dir, target) {
			return fmt.Errorf("%s leaves the folder", header.Name)
		}
		switch header.Typeflag {
		case tar.TypeDir:
			err = os.MkdirAll(target, 0o755)
		case tar.TypeReg:
			err = writeAtomically(target, entries, header.FileInfo().Mode())
		case tar.TypeSymlink:
			if !inside(dir, filepath.Join(filepath.Dir(target),
				header.Linkname)) {
				return fmt.Errorf("%s links outside the folder", header.Name)
			}
			err = errors.Join(removeIfExists(target),
				os.Symlink(header.Linkname, target))
		default:
			return fmt.Errorf("unexpected entry %s", header.Name)
		}
		if err != nil {
			return fmt.Errorf("unpack %s: %w", header.Name, err)
		}
	}
}

// inside reports whether path lies in dir.
func inside(dir, path string) bool {
	relative, err := filepath.Rel(dir, path)
	return err == nil && relative != ".." &&
		!strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

// removeIfExists removes path, and is fine with it not being there.
func removeIfExists(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// writeAtomically writes from into path through a file beside it, so a
// running program never sees half a file.
func writeAtomically(path string, from io.Reader, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	_, err = io.Copy(tmp, from)
	err = errors.Join(err, tmp.Close(), os.Chmod(tmp.Name(), mode.Perm()))
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		return errors.Join(err, removeIfExists(tmp.Name()))
	}
	return nil
}
