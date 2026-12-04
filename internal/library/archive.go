package library

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// The archive is the network storage finished movies are sent to: the
// folder of a Jellyfin movie library, with one folder per movie and no
// Movies/ level of its own:
//
//	<archive>/<Name>/<Name>.mkv       the encode (Jellyfin's only version)
//	<archive>/<Name>/extras/...       other titles from the disc
//	<archive>/<Name>/poster.jpg, backdrop.jpg, logo.png, movie.txt
//	<archive>/<Name>/.mkvauto.json    disc details
const logFile = ".mkvauto.log"

// ArchiveMovie is one movie folder on the network storage.
type ArchiveMovie struct {
	Info
	// ID is the folder name.
	ID string `json:"id"`
	// Path is the movie file, "" if the folder holds none.
	Path string `json:"path"`
	Size int64  `json:"size"`
	// Artwork is the folder name when a poster or backdrop is saved.
	Artwork string    `json:"artwork,omitempty"`
	AddedAt time.Time `json:"added_at"`
}

// Archive is the movie folders under a network storage folder.
type Archive struct {
	root  string
	index *ArchiveIndex
	times ModTimes
}

// ModTimes gives the modification time of every folder in the archive
// root at once, by name: a network folder answers that in one request,
// where asking folder by folder takes about 100 ms each.
type ModTimes func() (map[string]time.Time, error)

// NewArchive is the archive in root. index (may be nil) remembers its
// movie folders between listings; times (may be nil: each folder is
// asked) gives their modification times.
func NewArchive(root string, index *ArchiveIndex, times ModTimes) *Archive {
	return &Archive{root: root, index: index, times: times}
}

// ArchiveIndex remembers what Movies read from each movie folder, with the
// folder's modification time, so a listing reads again only the folders
// that changed: an SMB share over a VPN listed 61 movies in 25 s, and in
// under a second from the index. It is kept on this machine, never on the
// target drive, where other programs add movies.
// A folder's time changes whenever a file in it is added, removed or
// renamed, which is how mkvauto and Jellyfin tools write.
type ArchiveIndex struct {
	mu   sync.Mutex
	path string
	data indexData
	read bool
}

type indexData struct {
	Root    string                `json:"root"`
	Folders map[string]indexEntry `json:"folders"`
}

type indexEntry struct {
	ModTime time.Time    `json:"mod_time"`
	Movie   ArchiveMovie `json:"movie"`
}

// NewArchiveIndex keeps the index in the file at path.
func NewArchiveIndex(path string) *ArchiveIndex {
	return &ArchiveIndex{path: path}
}

// folders loads the index for root: one for another root starts empty.
// Callers hold mu.
func (x *ArchiveIndex) folders(root string) map[string]indexEntry {
	if !x.read {
		x.read = true
		if data, err := os.ReadFile(x.path); err == nil {
			_ = json.Unmarshal(data, &x.data)
		}
	}
	if x.data.Root != root || x.data.Folders == nil {
		x.data = indexData{Root: root, Folders: map[string]indexEntry{}}
	}
	return x.data.Folders
}

// save writes the index through a temporary file. Callers hold mu.
func (x *ArchiveIndex) save() error {
	data, err := json.Marshal(x.data)
	if err != nil {
		return err
	}
	temp := x.path + ".new"
	if err := os.WriteFile(temp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(temp, x.path)
}

// Dir is the folder of the movie called name.
func (a *Archive) Dir(name string) string {
	return filepath.Join(a.root, name)
}

// Get reads the movie folder called name.
func (a *Archive) Get(name string) (ArchiveMovie, error) {
	if err := validName(name); err != nil {
		return ArchiveMovie{}, err
	}
	dir := a.Dir(name)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ArchiveMovie{}, err
	}
	movie := ArchiveMovie{ID: name}
	if data, err := os.ReadFile(filepath.Join(dir, infoFile)); err == nil {
		if err := json.Unmarshal(data, &movie.Info); err != nil {
			return ArchiveMovie{}, fmt.Errorf("read %s: %w", infoFile, err)
		}
	}
	for _, entry := range entries {
		file := entry.Name()
		switch {
		case entry.IsDir():
		case strings.EqualFold(filepath.Ext(file), ".mkv") &&
			(movie.Path == "" || file == name+".mkv"):
			movie.Path = filepath.Join(dir, file)
			if info, err := entry.Info(); err == nil {
				movie.Size = info.Size()
				movie.AddedAt = info.ModTime()
			}
		case isArtwork(file):
			movie.Artwork = name
		}
	}
	return movie, nil
}

// Movies lists the movie folders, by name.
func (a *Archive) Movies() ([]ArchiveMovie, error) {
	entries, err := os.ReadDir(a.root)
	if err != nil {
		return nil, err
	}
	var known map[string]indexEntry
	if a.index != nil {
		a.index.mu.Lock()
		defer a.index.mu.Unlock()
		known = a.index.folders(a.root)
	}
	var times map[string]time.Time
	if a.times != nil && known != nil {
		times, _ = a.times() // without them each folder is asked
	}
	// Folders are read one by one: reading several at once through a
	// GVFS mount was four times slower.
	movies := []ArchiveMovie{}
	changed := false
	seen := map[string]bool{}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || strings.HasPrefix(name, ".") || name == "lost+found" {
			continue
		}
		modTime, ok := times[name]
		if !ok && known != nil {
			info, err := os.Stat(a.Dir(name))
			if err != nil {
				continue
			}
			modTime = info.ModTime()
		}
		if saved, ok := known[name]; ok && saved.ModTime.Equal(modTime) {
			movies = append(movies, saved.Movie)
			seen[name] = true
			continue
		}
		movie, err := a.Get(name)
		if err != nil {
			continue
		}
		movies = append(movies, movie)
		seen[name] = true
		if known != nil {
			known[name] = indexEntry{ModTime: modTime, Movie: movie}
			changed = true
		}
	}
	for name := range known {
		if !seen[name] {
			delete(known, name)
			changed = true
		}
	}
	if changed {
		// A lost index only makes the next listing slower.
		_ = a.index.save()
	}
	sort.Slice(movies, func(i, j int) bool {
		return strings.ToLower(movies[i].ID) < strings.ToLower(movies[j].ID)
	})
	return movies, nil
}

// Rename moves the movie called oldName to newName: its folder, and the
// files named after it ("<old>.mkv", "<old> - ..."). It records info.
func (a *Archive) Rename(oldName, newName string, info Info) (ArchiveMovie, error) {
	if err := validName(oldName); err != nil {
		return ArchiveMovie{}, err
	}
	if err := validName(newName); err != nil {
		return ArchiveMovie{}, err
	}
	if newName != oldName {
		if exists(a.Dir(newName)) {
			return ArchiveMovie{}, fmt.Errorf("a movie folder %q already exists", newName)
		}
		if err := os.Rename(a.Dir(oldName), a.Dir(newName)); err != nil {
			return ArchiveMovie{}, fmt.Errorf("rename movie folder: %w", err)
		}
		dir := a.Dir(newName)
		entries, err := os.ReadDir(dir)
		if err != nil {
			return ArchiveMovie{}, err
		}
		for _, entry := range entries {
			file := entry.Name()
			if entry.IsDir() {
				continue
			}
			rest, ok := strings.CutPrefix(file, oldName)
			if !ok || !strings.HasPrefix(rest, ".") && !strings.HasPrefix(rest, " - ") {
				continue
			}
			if err := os.Rename(filepath.Join(dir, file),
				filepath.Join(dir, newName+rest)); err != nil {
				return ArchiveMovie{}, fmt.Errorf("rename %s: %w", file, err)
			}
		}
	}
	if err := writeInfo(a.Dir(newName), info); err != nil {
		return ArchiveMovie{}, err
	}
	return a.Get(newName)
}

// RemoveRaw deletes the raw rip of the movie called name. When the movie
// was sent to the network storage and nothing of it but mkvauto's notes
// and the artwork (sent too) is left here, the folder goes too; removed
// says so.
func (l *Library) RemoveRaw(name string) (removed bool, err error) {
	movie, err := l.Get(name)
	if err != nil {
		return false, err
	}
	if movie.Path == "" {
		return false, fmt.Errorf("%s has no raw rip", name)
	}
	if err := os.Remove(movie.Path); err != nil {
		return false, fmt.Errorf("delete raw rip: %w", err)
	}
	if movie.ArchivedTo == "" {
		return false, nil
	}
	return l.removeSent(name)
}

// removeSent deletes the folder of the movie called name, which was sent
// to the network storage, when it holds nothing but .mkvauto.json,
// .mkvauto.log and artwork (which went along).
func (l *Library) removeSent(name string) (bool, error) {
	dir := l.Dir(name)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		file := entry.Name()
		if entry.IsDir() || file != infoFile && file != logFile && !artworkFile(file) {
			return false, nil
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		return false, fmt.Errorf("remove %s: %w", name, err)
	}
	return true, nil
}

// sendFile is one file Send copies: from src to rel in the archive folder.
type sendFile struct {
	src, rel string
	size     int64
}

// Send moves the movie called name to the archive: the encode (as
// "<name>.mkv"), artwork, extras and disc details. Each file is copied to
// a .part file, checked by size and SHA-256 against what was read, and
// only then renamed into place; the local copies go once all of them
// arrived (artwork stays while the raw rip does). The raw rip stays. When
// nothing of the movie but mkvauto's notes is left here, its folder goes
// too (removed). progress gets the bytes copied so far and in all.
func (l *Library) Send(name string, archive *Archive,
	progress func(done, total int64)) (removed bool, err error) {
	movie, err := l.Get(name)
	if err != nil {
		return false, err
	}
	if movie.EncodedPath == "" {
		return false, fmt.Errorf("%s has no encode to send", name)
	}
	files, err := l.sendFiles(movie)
	if err != nil {
		return false, err
	}
	var total, done int64
	for _, f := range files {
		total += f.size
	}
	dest := archive.Dir(name)
	for _, f := range files {
		base := done
		err := copyChecked(f.src, filepath.Join(dest, f.rel), func(n int64) {
			progress(base+n, total)
		})
		if err != nil {
			return false, err
		}
		done += f.size
	}
	info := movie.Info
	info.ArchivedTo = ""
	if err := writeInfo(dest, info); err != nil {
		return false, err
	}
	// While the raw rip stays, so does a copy of the artwork: the movie
	// keeps its card here.
	for _, f := range files {
		if movie.Path != "" && artworkFile(f.rel) {
			continue
		}
		if err := os.Remove(f.src); err != nil {
			return false, fmt.Errorf("remove sent %s: %w", f.rel, err)
		}
	}
	os.RemoveAll(filepath.Join(l.Dir(name), extrasDir)) // now empty
	if movie.Path == "" {
		if removed, err := l.removeSent(name); removed || err != nil {
			return removed, err
		}
	}
	info.ArchivedTo = dest
	return false, writeInfo(l.Dir(name), info)
}

// SendSize is how many bytes Send would copy of the movie called name.
func (l *Library) SendSize(name string) (int64, error) {
	movie, err := l.Get(name)
	if err != nil {
		return 0, err
	}
	if movie.EncodedPath == "" {
		return 0, fmt.Errorf("%s has no encode to send", name)
	}
	files, err := l.sendFiles(movie)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, f := range files {
		total += f.size
	}
	return total, nil
}

// sendFiles lists what Send copies of movie, the encode first.
func (l *Library) sendFiles(movie Movie) ([]sendFile, error) {
	dir := l.Dir(movie.ID)
	stat := func(src, rel string) (sendFile, error) {
		info, err := os.Stat(src)
		if err != nil {
			return sendFile{}, err
		}
		return sendFile{src: src, rel: rel, size: info.Size()}, nil
	}
	encode, err := stat(movie.EncodedPath, movie.ID+filepath.Ext(movie.EncodedPath))
	if err != nil {
		return nil, err
	}
	files := []sendFile{encode}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() || !artworkFile(entry.Name()) {
			continue
		}
		f, err := stat(filepath.Join(dir, entry.Name()), entry.Name())
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	extras := filepath.Join(dir, extrasDir)
	err = filepath.WalkDir(extras, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && path == extras {
			return filepath.SkipDir
		}
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		f, err := stat(path, rel)
		files = append(files, f)
		return err
	})
	return files, err
}

// copyChecked copies src to dest through dest.part, then reads the copy
// back and renames it into place only when its size and SHA-256 match
// what was read from src. written gets the bytes copied so far.
func copyChecked(src, dest string, written func(int64)) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(dest), err)
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	part := dest + ".part"
	out, err := os.Create(part)
	if err != nil {
		return fmt.Errorf("create %s: %w", part, err)
	}
	sum := sha256.New()
	size, copyErr := io.Copy(io.MultiWriter(out, sum, &counter{report: written}), in)
	closeErr := out.Close()
	if err := errors.Join(copyErr, closeErr); err != nil {
		os.Remove(part)
		return fmt.Errorf("copy %s: %w", filepath.Base(src), err)
	}
	got, gotSize, err := fileSum(part)
	if err != nil {
		os.Remove(part)
		return fmt.Errorf("read back %s: %w", filepath.Base(dest), err)
	}
	if gotSize != size || !bytes.Equal(got, sum.Sum(nil)) {
		os.Remove(part)
		return fmt.Errorf("%s did not arrive intact (size or SHA-256 differs)",
			filepath.Base(dest))
	}
	return os.Rename(part, dest)
}

func fileSum(path string) ([]byte, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	sum := sha256.New()
	n, err := io.Copy(sum, f)
	return sum.Sum(nil), n, err
}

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
