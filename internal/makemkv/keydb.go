package makemkv

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

// MaxKeyDBBytes caps a KEYDB.cfg, also when extracted from a zip. Full
// community key files are about 70 MB, more than fits in one headless call
// after base64, so they are uploaded zipped (keydb_eng.zip, about 25 MB).
const MaxKeyDBBytes = 128 << 20

// KeyDBSourceURL is where users get an updated key file (keydb_eng.zip).
// mkvauto only links to it; the user downloads the file themselves.
const KeyDBSourceURL = "http://fvonline-db.bplaced.net/"

// keyDBEntry matches a disc entry: "0x<40 hex digit disc ID> = ...".
var keyDBEntry = regexp.MustCompile(`(?m)^\s*0x[0-9A-Fa-f]{40}\s*=`)

// KeyDBPath returns where MakeMKV looks for its key file (KEYDB.cfg in the
// MakeMKV data directory). UHD discs need their AACS 2.0 key from it unless
// MakeMKV already knows the key.
func KeyDBPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot determine home directory: %w", err)
	}
	return filepath.Join(home, ".MakeMKV", "KEYDB.cfg"), nil
}

// HasKeyDB reports whether a non-empty KEYDB.cfg is installed.
func HasKeyDB() bool {
	path, err := KeyDBPath()
	if err != nil {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

// InstallKeyDB checks that data is a KEYDB.cfg, or a zip holding one, and
// saves it where MakeMKV reads it, replacing any previous file.
func InstallKeyDB(data []byte) error {
	if bytes.HasPrefix(data, []byte("PK\x03\x04")) {
		extracted, err := keyDBFromZip(data)
		if err != nil {
			return err
		}
		data = extracted
	}
	if len(data) > MaxKeyDBBytes {
		return fmt.Errorf("key file is %d MB; the limit is %d MB",
			len(data)>>20, MaxKeyDBBytes>>20)
	}
	if !utf8.Valid(data) || !keyDBEntry.Match(data) {
		return fmt.Errorf("not a KEYDB.cfg: expected lines like " +
			"\"0x<disc ID> = TITLE | ...\"")
	}
	path, err := KeyDBPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return fmt.Errorf("create MakeMKV directory: %w", err)
	}
	tmpPath := path + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0644); err != nil {
		return fmt.Errorf("write key file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("replace key file: %w", err)
	}
	return nil
}

// keyDBFromZip returns the keydb.cfg inside a zip (any case, any folder).
// Reading stops past MaxKeyDBBytes, so a zip bomb cannot exhaust memory.
func keyDBFromZip(data []byte) ([]byte, error) {
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("read zip: %w", err)
	}
	for _, file := range archive.File {
		if !strings.EqualFold(filepath.Base(file.Name), "keydb.cfg") {
			continue
		}
		rc, err := file.Open()
		if err != nil {
			return nil, fmt.Errorf("open %s in zip: %w", file.Name, err)
		}
		defer rc.Close()
		return io.ReadAll(io.LimitReader(rc, MaxKeyDBBytes+1))
	}
	return nil, fmt.Errorf("zip has no keydb.cfg")
}
