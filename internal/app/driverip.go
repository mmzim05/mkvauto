package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/mmzim/mkvauto/internal/library"
	"github.com/mmzim/mkvauto/internal/logs"
	"github.com/mmzim/mkvauto/internal/model"
	"github.com/mmzim/mkvauto/internal/rescue"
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
	known        chan struct{} // closed once the movie is known (artwork may follow)
	knownOnce    sync.Once
	knownMatch   movieMatch
	cancelLookup context.CancelFunc
	placed       string // library folder of the rip, once moved there
}

func newDriveRip(cancelLookup context.CancelFunc) *driveRip {
	return &driveRip{settled: make(chan struct{}), known: make(chan struct{}),
		cancelLookup: cancelLookup}
}

// identified records the movie the lookup settled on, before its artwork
// is saved; only the first report counts.
func (d *driveRip) identified(match movieMatch) {
	d.knownOnce.Do(func() {
		d.mu.Lock()
		if !d.edited {
			d.knownMatch = match
		}
		d.mu.Unlock()
		close(d.known)
	})
}

// awaitIdentity waits until the movie is known (or ctx ends): the user's
// choice when they edited the drive card, else the lookup's.
func (d *driveRip) awaitIdentity(ctx context.Context) movieMatch {
	select {
	case <-d.known:
	case <-ctx.Done():
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.edited {
		return d.match
	}
	return d.knownMatch
}

// lookupDone records the TMDB lookup's result unless the user already
// chose a movie. It returns the lookup's folder when the user's choice
// replaced it, so its artwork can be cleared away.
func (d *driveRip) lookupDone(match movieMatch) (discarded string) {
	d.mu.Lock()
	if !d.edited {
		d.match = match
	} else if match.folder != d.match.folder {
		discarded = match.folder
	}
	d.mu.Unlock()
	d.settleOnce.Do(func() { close(d.settled) })
	d.identified(match)
	return discarded
}

// currentFolder is the movie folder the disc is headed for so far: the
// settled movie, else the one identified before its artwork was saved.
func (d *driveRip) currentFolder() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.match.folder != "" {
		return d.match.folder
	}
	return d.knownMatch.folder
}

// current is the movie as far as it is known: the settled one, else the
// one identified before its artwork was saved.
func (d *driveRip) current() movieMatch {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.match.folder != "" || d.match.title != "" {
		return d.match
	}
	return d.knownMatch
}

// isSettled reports that the movie is final: no lookup or question is left.
func (d *driveRip) isSettled() bool {
	select {
	case <-d.settled:
		return true
	default:
		return false
	}
}

// setByUser replaces the movie with the user's choice and ends the lookup.
func (d *driveRip) setByUser(match movieMatch) {
	d.cancelLookup()
	d.mu.Lock()
	d.match = match
	d.edited = true
	d.mu.Unlock()
	d.settleOnce.Do(func() { close(d.settled) })
	d.knownOnce.Do(func() { close(d.known) })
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
	previous := rip.currentFolder()
	match := movieMatch{
		title:  movieTitle(info.Title, info.Year),
		folder: folder,
		tmdbID: info.ID,
	}
	saved, err := client.DownloadArtwork(info, a.lib().Dir(folder), cover,
		backdrop)
	if err != nil {
		a.recordLog(logs.Errorf(device, "Some artwork failed: %v", err))
	}
	if saved > 0 {
		match.artwork = folder
	}
	rip.setByUser(match)
	if previous != "" && previous != folder {
		a.removeArtworkOnly(device, previous)
	}
	a.emit("drive:movie", map[string]interface{}{"driveID": device, "title": match.title})
	if match.artwork != "" {
		a.emit("drive:artwork", map[string]interface{}{"driveID": device, "artwork": folder})
	}
	return nil
}

// removeArtworkOnly clears away a movie folder that only holds artwork
// for a movie the disc turned out not to be.
func (a *App) removeArtworkOnly(device, folder string) {
	if err := a.lib().RemoveArtworkOnly(folder); err != nil {
		a.recordLog(logs.Errorf(device, "Could not remove the artwork of %s: %v", folder, err))
	}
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
		a.recordLog(logs.Errorf(device, "Could not save the rip log: %v", err))
	}
}

// legacyReportFile is the encode report earlier versions saved in a movie's
// folder; it is shown when it is there.
const legacyReportFile = ".mkvauto-report.txt"

// GetMovieLog returns the rip log saved in a movie's library folder.
func (a *App) GetMovieLog(id string) ([]string, error) {
	if _, err := a.lib().Get(id); err != nil {
		return nil, err
	}
	// The recovery report of a rescued disc comes first, then the encode
	// report an earlier version saved (legacyReportFile), then the rip log.
	var lines []string
	for _, name := range []string{rescue.ReportText, legacyReportFile} {
		report, err := os.ReadFile(filepath.Join(a.lib().Dir(id), name))
		if err == nil {
			lines = append(lines, strings.Split(strings.TrimRight(string(report), "\n"), "\n")...)
			lines = append(lines, "")
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	data, err := os.ReadFile(filepath.Join(a.lib().Dir(id), ".mkvauto.log"))
	if os.IsNotExist(err) {
		return append(lines, "No rip log was saved for this movie."), nil
	}
	if err != nil {
		return nil, err
	}
	return append(lines, strings.Split(strings.TrimRight(string(data), "\n"), "\n")...), nil
}
