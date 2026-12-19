package app

import (
	"fmt"
	"github.com/mmzim/mkvauto/internal/library"
	"github.com/mmzim/mkvauto/internal/profile"
	"os"
	"path/filepath"
	"regexp"
)

// artworkExts are the image types DownloadArtwork saves.
var artworkExts = []string{".jpg", ".jpeg", ".png", ".webp"}

// ArtworkFile returns the saved cover (poster) or backdrop of a movie.
// folder is the movie's library folder name (as stored on rips and queue
// items); anything that could leave the library is rejected.
func (a *App) ArtworkFile(folder, kind string) (string, error) {
	if qualityThumb.MatchString(kind) {
		return thumbIn(a.lib().Dir(folder), folder, kind)
	}
	return artworkIn(a.lib().Dir(folder), folder, kind)
}

// qualityThumb is the name of a picture of a section the quality check
// kept (profile.QualityThumbs), asked for like artwork.
var qualityThumb = regexp.MustCompile(`^section-\d+\.jpg$`)

// thumbIn is the picture called name in the quality pictures of the movie
// folder dir.
func thumbIn(dir, folder, name string) (string, error) {
	if folder == "" || folder == "." || folder == ".." ||
		filepath.Base(folder) != folder {
		return "", fmt.Errorf("invalid folder %q", folder)
	}
	return filepath.Join(dir, profile.QualityThumbs, name), nil
}

// TargetArtworkFile is ArtworkFile for a movie on the network storage.
func (a *App) TargetArtworkFile(folder, kind string) (string, error) {
	target, err := a.target()
	if err != nil {
		return "", err
	}
	return artworkIn(target.Dir(folder), folder, kind)
}

// artworkIn finds the artwork file of kind in dir, the folder of the
// movie called folder.
func artworkIn(dir, folder, kind string) (string, error) {
	// The page asks for "cover" or "backdrop"; libraries name them
	// several ways (library.ArtworkNames).
	names := library.ArtworkNames[kind]
	if names == nil {
		return "", fmt.Errorf("unknown artwork kind %q", kind)
	}
	if folder == "" || folder == "." || folder == ".." ||
		filepath.Base(folder) != folder {
		return "", fmt.Errorf("invalid artwork folder %q", folder)
	}
	for _, name := range names {
		for _, ext := range artworkExts {
			path := filepath.Join(dir, name+ext)
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
				return path, nil
			}
		}
	}
	return "", os.ErrNotExist
}
