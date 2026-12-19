// Package library lays out ripped and encoded movies the way Jellyfin
// expects, and lists them from disk:
//
//	<root>/Movies/<Name>/<Name> - Raw.mkv       the MakeMKV rip
//	<root>/Movies/<Name>/<Name> - Encoded.mkv   the HandBrake encode
//	<root>/Movies/<Name>/extras/<Extra>.mkv     encoded other titles (Jellyfin's extras)
//	<root>/Movies/<Name>/.raw-extras/<Extra>.mkv  their raw rips, hidden from Jellyfin
//	<root>/Movies/<Name>/poster.jpg, backdrop.jpg, logo.png
//	<root>/Movies/<Name>/.mkvauto.json          disc details (mkvauto's own)
//
// <Name> is "Title (Year) [tmdbid-N]", or the cleaned disc label when no
// movie was matched. Jellyfin shows Raw and Encoded as two versions of one
// movie because both file names are the folder name followed by " - ".
package library

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/mmzim/mkvauto/internal/disk"
)

const (
	moviesDir = "Movies"
	extrasDir = "extras"
	// rawExtrasDir holds the raw rips of the extras. Jellyfin skips
	// folders that start with a dot, and it shows a raw and an encoded copy
	// of an extra as two extras (only the film's own "- Raw"/"- Encoded"
	// pair is grouped as versions), so only the encodes are in extras/.
	rawExtrasDir = ".raw-extras"
	infoFile     = ".mkvauto.json"

	rawLabel     = "Raw"
	encodedLabel = "Encoded"
)

// Info is what mkvauto records about a ripped disc in its movie folder.
type Info struct {
	DiscName   string        `json:"disc_name"`
	DiscType   disk.DiscType `json:"disc_type"`
	Drive      string        `json:"drive"`
	TitleName  string        `json:"title_name"`
	MovieTitle string        `json:"movie_title,omitempty"`
	TMDBID     int           `json:"tmdb_id,omitempty"`
	RippedAt   time.Time     `json:"ripped_at"`
	// ArchivedTo is the movie's folder on the network storage once it was
	// sent there (Send); the raw rip may still be here.
	ArchivedTo string `json:"archived_to,omitempty"`
	// Recovery is set on a raw rip rescued from a damaged disc
	// (internal/rescue); the recovery report beside the rip tells more.
	Recovery *Recovery `json:"recovery,omitempty"`
}

// Recovery is the film a rescued rip lost, in seconds on the film's own
// clock: enough for a card to draw where.
type Recovery struct {
	Length float64       `json:"length"`
	Lost   float64       `json:"lost"`
	Gaps   []RecoveryGap `json:"gaps"`
}

// RecoveryGap is film the disc could not give.
type RecoveryGap struct {
	At      float64 `json:"at"`
	Lost    float64 `json:"lost"`
	Chapter int     `json:"chapter"`
}

// Movie is one movie folder in the library.
type Movie struct {
	Info
	// ID is the folder name, which is also the Jellyfin name.
	ID string `json:"id"`
	// Path is the raw rip, "" once it was deleted after a checked encode;
	// EncodedPath is the encode, "" if there is none (or it was sent).
	Path        string `json:"path"`
	EncodedPath string `json:"encoded_path,omitempty"`
	// Artwork is the folder name when a poster or backdrop is saved.
	Artwork string `json:"artwork,omitempty"`
	// Extras are the other titles ripped from the disc.
	Extras []Extra `json:"extras,omitempty"`
	// Ripping is set (not stored) while the disc it came from is still
	// being ripped: the title lives on the drive's card until the whole
	// disc is done.
	Ripping bool `json:"ripping,omitempty"`
	// Clips is set (not stored) when the film's test clips are saved.
	Clips bool `json:"clips,omitempty"`
}

// Extra is one other title of a disc. Raw is its rip in the hidden folder
// ("" for an extra an earlier version kept in extras/ as it was ripped),
// Encoded its encode in extras/ ("" until the encode is done).
type Extra struct {
	Name    string `json:"name"`
	Raw     string `json:"raw,omitempty"`
	Encoded string `json:"encoded,omitempty"`
}

// Library is the movie tree under a root directory (encoded_dir).
type Library struct {
	root string
}

// New is the library under root.
func New(root string) *Library {
	return &Library{root: root}
}

// Dir is the folder of the movie called name.
func (l *Library) Dir(name string) string {
	return filepath.Join(l.root, moviesDir, name)
}

// EncodedPath is where the encode of the movie called name goes.
func (l *Library) EncodedPath(name string) string {
	return filepath.Join(l.Dir(name), name+" - "+encodedLabel+".mkv")
}

var (
	unsafeChars = strings.NewReplacer(
		":", " -", "/", "-", "\\", "-", "*", "", "?", "", "\"", "",
		"<", "", ">", "", "|", "")
	spaces = regexp.MustCompile(`\s+`)
)

// FolderName is the Jellyfin folder name for a movie:
// "Title (Year) [tmdbid-N]", leaving out the parts that are unknown.
func FolderName(title, year string, tmdbID int) string {
	name := cleanName(title)
	if year != "" {
		name += " (" + year + ")"
	}
	if tmdbID > 0 {
		name += fmt.Sprintf(" [tmdbid-%d]", tmdbID)
	}
	return name
}

// LabelFolderName names a movie folder after a disc label, for discs that
// were not matched to a movie ("NIGHTMARE_BEFORE_XMAS" -> "NIGHTMARE BEFORE
// XMAS").
func LabelFolderName(label string) string {
	name := cleanName(strings.NewReplacer("_", " ", ".", " ").Replace(label))
	if name == "" {
		return "Unknown disc"
	}
	return name
}

func cleanName(name string) string {
	name = spaces.ReplaceAllString(unsafeChars.Replace(name), " ")
	return strings.Trim(name, " .")
}

// validName rejects names that are not a single folder name.
func validName(name string) error {
	if name == "" || name == "." || name == ".." ||
		filepath.Base(name) != name {
		return fmt.Errorf("invalid movie folder name %q", name)
	}
	return nil
}

// AddRaw moves a ripped file into the folder of the movie called name as
// "<name> - Raw.<ext>" and records info. An existing raw file is only
// replaced when overwrite is set; otherwise the new file gets a numbered
// label ("Raw 2"), so no rip is ever lost.
func (l *Library) AddRaw(name, src string, info Info,
	overwrite bool) (Movie, error) {
	if err := validName(name); err != nil {
		return Movie{}, err
	}
	dir := l.Dir(name)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return Movie{}, fmt.Errorf("create movie folder: %w", err)
	}
	ext := filepath.Ext(src)
	dest := filepath.Join(dir, name+" - "+rawLabel+ext)
	for n := 2; !overwrite && exists(dest); n++ {
		dest = filepath.Join(dir, fmt.Sprintf("%s - %s %d%s", name, rawLabel, n, ext))
	}
	if err := moveFile(src, dest); err != nil {
		return Movie{}, err
	}
	if err := writeInfo(dir, info); err != nil {
		return Movie{}, err
	}
	return l.Get(name)
}

// AddExtra moves another title from the disc into the movie's hidden raw
// extras, named after title (the disc's own name for it) or, when that
// says nothing, "Extra N". The returned Extra names where its encode goes:
// extras/<name>.mkv, which exists once the encode is done.
func (l *Library) AddExtra(name, src, title string) (Extra, error) {
	if err := validName(name); err != nil {
		return Extra{}, err
	}
	dir := l.Dir(name)
	for _, folder := range []string{rawExtrasDir, extrasDir} {
		if err := os.MkdirAll(filepath.Join(dir, folder), 0755); err != nil {
			return Extra{}, fmt.Errorf("create %s: %w", folder, err)
		}
	}
	base := l.extraName(dir, title)
	extra := Extra{Name: base,
		Raw:     filepath.Join(dir, rawExtrasDir, base+filepath.Ext(src)),
		Encoded: l.ExtraEncodedPath(name, base)}
	if err := moveFile(src, extra.Raw); err != nil {
		return Extra{}, err
	}
	return extra, nil
}

// ExtraEncodedPath is where the encode of the extra called extraName of
// the movie called name goes.
func (l *Library) ExtraEncodedPath(name, extraName string) string {
	return filepath.Join(l.Dir(name), extrasDir, extraName+".mkv")
}

// extraName is a file name for an extra that no extra of the movie in dir
// has: title cleaned for a file name, else "Extra N", with a number added
// when it is taken.
func (l *Library) extraName(dir, title string) string {
	taken := func(base string) bool {
		for _, folder := range []string{rawExtrasDir, extrasDir} {
			matches, _ := filepath.Glob(filepath.Join(dir, folder, globEscape(base)+".*"))
			if len(matches) > 0 {
				return true
			}
		}
		return false
	}
	base := cleanName(title)
	if base == "" {
		base = "Extra"
	}
	if base != "Extra" && !taken(base) {
		return base
	}
	// "Extra 1", "Extra 2"; a taken name goes on from its 2.
	first := 1
	if base != "Extra" {
		first = 2
	}
	for n := first; ; n++ {
		if candidate := fmt.Sprintf("%s %d", base, n); !taken(candidate) {
			return candidate
		}
	}
}

// globEscape makes name match itself in filepath.Glob.
func globEscape(name string) string {
	return strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`).Replace(name)
}

// extrasOf lists the extras of the movie folder dir: each raw rip with its
// encode if there is one, then what extras/ holds beyond that.
func extrasOf(dir string) []Extra {
	var extras []Extra
	known := map[string]bool{}
	raws, _ := os.ReadDir(filepath.Join(dir, rawExtrasDir))
	for _, entry := range raws {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		base := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
		extra := Extra{Name: base, Raw: filepath.Join(dir, rawExtrasDir, entry.Name())}
		encoded := filepath.Join(dir, extrasDir, base+".mkv")
		if exists(encoded) {
			extra.Encoded = encoded
		}
		known[base+".mkv"] = true
		extras = append(extras, extra)
	}
	kept, _ := os.ReadDir(filepath.Join(dir, extrasDir))
	for _, entry := range kept {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") || known[entry.Name()] {
			continue
		}
		extras = append(extras, Extra{
			Name:    strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name())),
			Encoded: filepath.Join(dir, extrasDir, entry.Name())})
	}
	return extras
}

// Get reads the movie folder called name.
func (l *Library) Get(name string) (Movie, error) {
	if err := validName(name); err != nil {
		return Movie{}, err
	}
	dir := l.Dir(name)
	movie := Movie{ID: name}
	if data, err := os.ReadFile(filepath.Join(dir, infoFile)); err == nil {
		if err := json.Unmarshal(data, &movie.Info); err != nil {
			return Movie{}, fmt.Errorf("read %s: %w", infoFile, err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return Movie{}, err
	}
	rawPrefix := name + " - " + rawLabel
	encodedPrefix := name + " - " + encodedLabel
	for _, entry := range entries {
		file := entry.Name()
		switch {
		case entry.IsDir():
		case strings.HasPrefix(file, rawPrefix+"."):
			// "<name> - Raw.mkv" wins over numbered extra rips ("Raw 2").
			movie.Path = filepath.Join(dir, file)
		case strings.HasPrefix(file, rawPrefix) && movie.Path == "":
			movie.Path = filepath.Join(dir, file)
		case strings.HasPrefix(file, encodedPrefix):
			movie.EncodedPath = filepath.Join(dir, file)
		case strings.HasPrefix(file, "poster.") ||
			strings.HasPrefix(file, "backdrop."):
			movie.Artwork = name
		}
	}
	if movie.Path == "" && movie.EncodedPath == "" {
		return Movie{}, fmt.Errorf("%s has no raw rip or encode", name)
	}
	movie.Extras = extrasOf(dir)
	if movie.RippedAt.IsZero() {
		file := movie.Path
		if file == "" {
			file = movie.EncodedPath
		}
		if info, err := os.Stat(file); err == nil {
			movie.RippedAt = info.ModTime()
		}
	}
	return movie, nil
}

// Movies lists every movie folder that holds a raw rip or an encode,
// oldest first.
func (l *Library) Movies() ([]Movie, error) {
	entries, err := os.ReadDir(filepath.Join(l.root, moviesDir))
	if errors.Is(err, os.ErrNotExist) {
		return []Movie{}, nil
	}
	if err != nil {
		return nil, err
	}
	movies := []Movie{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if movie, err := l.Get(entry.Name()); err == nil {
			movies = append(movies, movie)
		}
	}
	sort.SliceStable(movies, func(i, j int) bool {
		return movies[i].RippedAt.Before(movies[j].RippedAt)
	})
	return movies, nil
}

// FindDuplicates returns earlier rips of a disc. With a TMDB ID they are
// the movies named after that film. Without one, they are rips with this
// disc label that were never named after a film: discs of different films
// can share a label, and a named rip is told apart by its film.
func (l *Library) FindDuplicates(discName string, tmdbID int) ([]Movie, error) {
	movies, err := l.Movies()
	if err != nil {
		return nil, err
	}
	found := []Movie{}
	for _, movie := range movies {
		switch {
		case tmdbID > 0 && movie.TMDBID == tmdbID,
			tmdbID <= 0 && discName != "" && movie.TMDBID == 0 && movie.DiscName == discName:
			found = append(found, movie)
		}
	}
	return found, nil
}

// artworkFile reports whether a file name is one of the artwork files saved
// for a movie (poster, backdrop, logo in any image format, movie.txt).
// ArtworkNames are the file names (without extension) a movie folder's
// cover and backdrop go by: mkvauto and Jellyfin write poster and
// backdrop; Kodi, Plex and others use cover, folder, fanart, background.
var ArtworkNames = map[string][]string{
	"cover":    {"poster", "cover", "folder"},
	"backdrop": {"backdrop", "fanart", "background"},
}

// isArtwork reports whether file is a cover or backdrop (ArtworkNames).
func isArtwork(file string) bool {
	base := strings.ToLower(strings.TrimSuffix(file, filepath.Ext(file)))
	for _, names := range ArtworkNames {
		for _, name := range names {
			if base == name {
				return true
			}
		}
	}
	return false
}

func artworkFile(name string) bool {
	if name == "movie.txt" {
		return true
	}
	base := strings.TrimSuffix(name, filepath.Ext(name))
	return base == "poster" || base == "backdrop" || base == "logo"
}

// RemoveArtworkOnly deletes the movie folder called name when it holds
// nothing but artwork: what is left when a disc's movie was changed before
// its rip arrived. A folder with anything else in it is kept.
func (l *Library) RemoveArtworkOnly(name string) error {
	if err := validName(name); err != nil {
		return err
	}
	dir := l.Dir(name)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", name, err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !artworkFile(entry.Name()) {
			return nil
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("remove %s: %w", name, err)
	}
	return nil
}

// Rename moves the movie called oldName to newName (folder and the files
// named after it) and records info.
func (l *Library) Rename(oldName, newName string, info Info) (Movie, error) {
	if err := validName(oldName); err != nil {
		return Movie{}, err
	}
	if err := validName(newName); err != nil {
		return Movie{}, err
	}
	if newName != oldName {
		if exists(l.Dir(newName)) {
			return Movie{}, fmt.Errorf("a movie folder %q already exists", newName)
		}
		if err := os.Rename(l.Dir(oldName), l.Dir(newName)); err != nil {
			return Movie{}, fmt.Errorf("rename movie folder: %w", err)
		}
		dir := l.Dir(newName)
		entries, err := os.ReadDir(dir)
		if err != nil {
			return Movie{}, err
		}
		for _, entry := range entries {
			file := entry.Name()
			if rest, ok := strings.CutPrefix(file, oldName+" - "); ok &&
				!entry.IsDir() {
				err := os.Rename(filepath.Join(dir, file),
					filepath.Join(dir, newName+" - "+rest))
				if err != nil {
					return Movie{}, fmt.Errorf("rename %s: %w", file, err)
				}
			}
		}
	}
	if err := writeInfo(l.Dir(newName), info); err != nil {
		return Movie{}, err
	}
	return l.Get(newName)
}

func writeInfo(dir string, info Info) error {
	data, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, infoFile+".tmp")
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return fmt.Errorf("write %s: %w", infoFile, err)
	}
	return os.Rename(tmp, filepath.Join(dir, infoFile))
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// moveFile renames src to dest, copying when they are on different file
// systems.
func moveFile(src, dest string) error {
	err := os.Rename(src, dest)
	if err == nil || !errors.Is(err, syscall.EXDEV) {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dest + ".part"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if err := errors.Join(copyErr, closeErr); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("copy %s: %w", filepath.Base(src), err)
	}
	if err := os.Rename(tmp, dest); err != nil {
		return err
	}
	return os.Remove(src)
}
