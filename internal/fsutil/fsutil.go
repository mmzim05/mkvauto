// Package fsutil holds small file helpers the packages share.
package fsutil

import "os"

// WriteFileAtomic writes data to path through a temporary file, so a crash
// never leaves half a file there.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
