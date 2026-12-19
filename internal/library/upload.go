package library

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// An upload is Send cut in three, so the copying can run in a process of
// its own (mkvauto upload PLAN, see internal/app/upload.go) that an update
// restart leaves running: SendPlan says what goes where, RunUpload copies
// it (resuming a .part file an earlier run left), and FinishSend does the
// rest here once every file arrived.

// UploadPlan is what one Send copies, written to a file for the upload
// process.
type UploadPlan struct {
	// Name is the library movie; Dest its folder on the target drive.
	Name  string       `json:"name"`
	Dest  string       `json:"dest"`
	Files []UploadFile `json:"files"`
	// Progress is where RunUpload's caller keeps its progress (the upload
	// process writes UploadProgress there).
	Progress string `json:"progress,omitempty"`
}

// UploadFile is one file of an upload, by absolute paths.
type UploadFile struct {
	Src  string `json:"src"`
	Dest string `json:"dest"`
	Size int64  `json:"size"`
}

// UploadProgress is how far an upload got.
type UploadProgress struct {
	Step  string `json:"step"`
	Done  int64  `json:"done"`
	Total int64  `json:"total"`
}

// SendPlan lists what Send copies of the movie called name into the
// target drive folder dest.
func (l *Library) SendPlan(name string, target *Target, dest string) (UploadPlan, error) {
	movie, err := l.Get(name)
	if err != nil {
		return UploadPlan{}, err
	}
	if movie.EncodedPath == "" {
		return UploadPlan{}, fmt.Errorf("%s has no encode to send", name)
	}
	if err := validName(dest); err != nil {
		return UploadPlan{}, err
	}
	files, err := l.sendFiles(movie)
	if err != nil {
		return UploadPlan{}, err
	}
	// The encode takes the name of the folder it goes into.
	files[0].rel = dest + filepath.Ext(files[0].rel)
	plan := UploadPlan{Name: name, Dest: target.Dir(dest)}
	for _, f := range files {
		plan.Files = append(plan.Files, UploadFile{Src: f.src,
			Dest: filepath.Join(plan.Dest, f.rel), Size: f.size})
	}
	return plan, nil
}

// RunUpload copies every file of the plan, each checked by size and
// SHA-256 read back (copyChecked). progress gets the step and the bytes
// done so far and in all.
func RunUpload(plan UploadPlan, progress func(step string, done, total int64)) error {
	var total, done int64
	for _, f := range plan.Files {
		total += f.Size
	}
	for _, f := range plan.Files {
		base := done
		err := copyChecked(f.Src, f.Dest, func(step string, n int64) {
			progress(step, base+n, total)
		})
		if err != nil {
			return err
		}
		done += f.Size
	}
	progress("Sent", total, total)
	return nil
}

// FinishSend ends a Send once RunUpload copied the plan: the disc details
// go along, an earlier version of the film there is deleted, and the local
// copies go (artwork stays while the raw rip does).
func (l *Library) FinishSend(plan UploadPlan) (removed bool, err error) {
	movie, err := l.Get(plan.Name)
	if err != nil {
		return false, err
	}
	info := movie.Info
	info.ArchivedTo = ""
	if err := writeInfo(plan.Dest, info); err != nil {
		return false, err
	}
	if err := removeOldVersions(plan.Dest, filepath.Base(plan.Files[0].Dest)); err != nil {
		return false, err
	}
	dir := l.Dir(plan.Name)
	for _, f := range plan.Files {
		rel, err := filepath.Rel(dir, f.Src)
		if err != nil {
			return false, err
		}
		if movie.Path != "" && artworkFile(rel) {
			continue
		}
		if err := os.Remove(f.Src); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, fmt.Errorf("remove sent %s: %w", rel, err)
		}
	}
	// Only when it is empty: an extra encoded since the plan was made
	// stays (the send waits for the extras, so this is a safeguard).
	os.Remove(filepath.Join(dir, extrasDir))
	if movie.Path == "" {
		if removed, err := l.removeSent(plan.Name); removed || err != nil {
			return removed, err
		}
	}
	info.ArchivedTo = plan.Dest
	return false, writeInfo(dir, info)
}

// WriteUploadProgress records progress at path, through a temporary file.
func WriteUploadProgress(path string, progress UploadProgress) error {
	data, err := json.Marshal(progress)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ReadUploadProgress reads what WriteUploadProgress recorded.
func ReadUploadProgress(path string) (UploadProgress, error) {
	var progress UploadProgress
	data, err := os.ReadFile(path)
	if err != nil {
		return progress, err
	}
	return progress, json.Unmarshal(data, &progress)
}

// copyChecked copies src to dest through dest.part, reads the part back
// and renames it into place only when its size and SHA-256 match what was
// read from src. A .part an earlier, stopped run left is continued: the
// bytes it holds are hashed from src (local, fast) and only the rest is
// sent; the read-back still checks the whole file. written gets the step
// ("Sending", "Checking") and the bytes of src handled.
func copyChecked(src, dest string, written func(step string, n int64)) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(dest), err)
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	part := dest + ".part"
	sum := sha256.New()
	var have int64
	if partInfo, err := os.Stat(part); err == nil && partInfo.Size() <= info.Size() {
		have = partInfo.Size()
		if _, err := io.CopyBuffer(sum, onlyReader{io.LimitReader(in, have)},
			make([]byte, copyBuffer)); err != nil {
			return err
		}
	}
	out, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		return fmt.Errorf("create %s: %w", part, err)
	}
	if err := out.Truncate(have); err != nil {
		out.Close()
		return err
	}
	if _, err := out.Seek(have, io.SeekStart); err != nil {
		out.Close()
		return err
	}
	sending := &counter{n: have, report: func(n int64) { written("Sending", n) }}
	written("Sending", have)
	n, copyErr := io.CopyBuffer(io.MultiWriter(out, sum, sending),
		onlyReader{in}, make([]byte, copyBuffer))
	closeErr := out.Close()
	if err := errors.Join(copyErr, closeErr); err != nil {
		// The part stays: a later run continues it.
		return fmt.Errorf("copy %s: %w", filepath.Base(src), err)
	}
	size := have + n
	written("Checking", 0)
	got, gotSize, err := fileSum(part, func(n int64) { written("Checking", n) })
	if err != nil {
		return fmt.Errorf("read back %s: %w", filepath.Base(dest), err)
	}
	if gotSize != size || !bytes.Equal(got, sum.Sum(nil)) {
		os.Remove(part)
		return fmt.Errorf("%s did not arrive intact (size or SHA-256 differs)",
			filepath.Base(dest))
	}
	return os.Rename(part, dest)
}

func fileSum(path string, read func(int64)) ([]byte, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	sum := sha256.New()
	n, err := io.CopyBuffer(io.MultiWriter(sum, &counter{report: read}),
		onlyReader{f}, make([]byte, copyBuffer))
	return sum.Sum(nil), n, err
}

// copyBuffer is how much an upload writes and reads at a time. Through a
// GVFS mount every write is a network round trip: 32 KiB writes (io.Copy's)
// sent an SMB share over a VPN at 91 KiB/s, 4 MiB writes at 1.6 MB/s.
const copyBuffer = 4 << 20

// onlyReader hides an *os.File's WriteTo, which io.CopyBuffer would
// otherwise use with its own 32 KiB buffer.
type onlyReader struct{ io.Reader }

// counter reports how many bytes went through it.
type counter struct {
	n      int64
	report func(int64)
}

func (c *counter) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	c.report(c.n)
	return len(p), nil
}
