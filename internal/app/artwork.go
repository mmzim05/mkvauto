package app

import (
	"fmt"
	"os"
	"path/filepath"
)

// artworkExts are the image types DownloadArtwork saves.
var artworkExts = []string{".jpg", ".png", ".webp"}

// ArtworkFile returns the saved cover (poster) or backdrop of a movie.
// folder is the movie's library folder name (as stored on rips and queue
// items); anything that could leave the library is rejected.
func (a *App) ArtworkFile(folder, kind string) (string, error) {
	return artworkIn(a.lib().Dir(folder), folder, kind)
}

// ArchiveArtworkFile is ArtworkFile for a movie on the network storage.
func (a *App) ArchiveArtworkFile(folder, kind string) (string, error) {
	archive, err := a.archive()
	if err != nil {
		return "", err
	}
	return artworkIn(archive.Dir(folder), folder, kind)
}

// artworkIn finds the artwork file of kind in dir, the folder of the
// movie called folder.
func artworkIn(dir, folder, kind string) (string, error) {
	// The page asks for "cover"; Jellyfin names it poster.
	file := map[string]string{"cover": "poster", "backdrop": "backdrop"}[kind]
	if file == "" {
		return "", fmt.Errorf("unknown artwork kind %q", kind)
	}
	if folder == "" || folder == "." || folder == ".." ||
		filepath.Base(folder) != folder {
		return "", fmt.Errorf("invalid artwork folder %q", folder)
	}
	for _, ext := range artworkExts {
		path := filepath.Join(dir, file+ext)
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path, nil
		}
	}
	return "", os.ErrNotExist
}
