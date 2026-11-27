package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/mmzim/mkvauto/internal/library"
	"github.com/mmzim/mkvauto/internal/model"
)

// driveRip is the movie side of a disc being ripped: what the TMDB lookup
// (or the user, by editing the drive card) settled on, and where the rip
// went in the library.
type driveRip struct {
	mu           sync.Mutex
	match        movieMatch
	edited       bool          // the user chose the movie; the lookup is moot
	settled      chan struct{} // closed once match is final
	settleOnce   sync.Once
	cancelLookup context.CancelFunc
	placed       string // library folder of the rip, once moved there
}

func newDriveRip(cancelLookup context.CancelFunc) *driveRip {
	return &driveRip{settled: make(chan struct{}), cancelLookup: cancelLookup}
}

// lookupDone records the TMDB lookup's result unless the user already
// chose a movie.
func (d *driveRip) lookupDone(match movieMatch) {
	d.mu.Lock()
	if !d.edited {
		d.match = match
	}
	d.mu.Unlock()
	d.settleOnce.Do(func() { close(d.settled) })
}

// setByUser replaces the movie with the user's choice and ends the lookup.
func (d *driveRip) setByUser(match movieMatch) {
	d.cancelLookup()
	d.mu.Lock()
	d.match = match
	d.edited = true
	d.mu.Unlock()
	d.settleOnce.Do(func() { close(d.settled) })
}

// await waits until the movie is settled (or ctx ends) and returns it.
func (d *driveRip) await(ctx context.Context) movieMatch {
	select {
	case <-d.settled:
	case <-ctx.Done():
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.match
}

func (d *driveRip) setPlaced(folder string) {
	d.mu.Lock()
	d.placed = folder
	d.mu.Unlock()
}

func (d *driveRip) placedFolder() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.placed
}

func (a *App) startDriveRip(device string,
	cancelLookup context.CancelFunc) *driveRip {
	rip := newDriveRip(cancelLookup)
	a.driveRipsMu.Lock()
	a.driveRips[device] = rip
	a.driveRipsMu.Unlock()
	return rip
}

func (a *App) endDriveRip(device string, rip *driveRip) {
	a.driveRipsMu.Lock()
	defer a.driveRipsMu.Unlock()
	if a.driveRips[device] == rip {
		delete(a.driveRips, device)
	}
}

// SetDriveMovie names the disc being ripped on device after a TMDB movie
// and saves the chosen artwork. Before the rip reaches the library it
// replaces whatever the lookup would have chosen; afterwards it renames the
// library folder like editing a Ripped card.
func (a *App) SetDriveMovie(device string, movieID int,
	choice model.ArtworkChoice) error {
	a.driveRipsMu.Lock()
	rip := a.driveRips[device]
	a.driveRipsMu.Unlock()
	if rip == nil {
		return fmt.Errorf("nothing is ripping on %s", device)
	}
	if folder := rip.placedFolder(); folder != "" {
		// The rip is already in the library: rename it there, and keep
		// further titles from this disc going to the new folder.
		movie, err := a.setRipMovie(folder, movieID, choice)
		if err != nil {
			return err
		}
		rip.setByUser(movieMatch{title: movie.MovieTitle, folder: movie.ID,
			tmdbID: movie.TMDBID, artwork: movie.Artwork})
		rip.setPlaced(movie.ID)
		a.emit("drive:movie", map[string]interface{}{"driveID": device, "title": movie.MovieTitle})
		a.emit("drive:artwork", map[string]interface{}{"driveID": device, "artwork": movie.Artwork})
		return nil
	}
	client := a.tmdbClient
	if client == nil {
		return fmt.Errorf("TMDB is not enabled")
	}
	info, cover, backdrop, err := a.resolveArtwork(client, movieID, choice)
	if err != nil {
		return err
	}
	folder := library.FolderName(info.Title, info.Year, info.ID)
	match := movieMatch{
		title:  movieTitle(info.Title, info.Year),
		folder: folder,
		tmdbID: info.ID,
	}
	saved, err := client.DownloadArtwork(info, a.lib().Dir(folder), cover,
		backdrop)
	if err != nil {
		a.recordLog(fmt.Sprintf("[%s] Some artwork failed: %v", device, err))
	}
	if saved > 0 {
		match.artwork = folder
	}
	rip.setByUser(match)
	a.emit("drive:movie", map[string]interface{}{"driveID": device, "title": match.title})
	if match.artwork != "" {
		a.emit("drive:artwork", map[string]interface{}{"driveID": device, "artwork": folder})
	}
	return nil
}

// writeRipLog saves a drive's log for this disc into the movie folder, so
// the Ripped card can show it later.
func (a *App) writeRipLog(device, folder string) {
	lines := a.logs.lines(device)
	if folder == "" || len(lines) == 0 {
		return
	}
	path := filepath.Join(a.lib().Dir(folder), ".mkvauto.log")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"),
		0644); err != nil {
		a.recordLog(fmt.Sprintf("[%s] Could not save the rip log: %v", device, err))
	}
}

// GetMovieLog returns the rip log saved in a movie's library folder.
func (a *App) GetMovieLog(id string) ([]string, error) {
	if _, err := a.lib().Get(id); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(a.lib().Dir(id), ".mkvauto.log"))
	if os.IsNotExist(err) {
		return []string{"No rip log was saved for this movie."}, nil
	}
	if err != nil {
		return nil, err
	}
	return strings.Split(strings.TrimRight(string(data), "\n"), "\n"), nil
}
