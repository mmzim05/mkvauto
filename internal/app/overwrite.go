package app

import (
	"context"

	"github.com/mmzim/mkvauto/internal/logs"
)

// askIfRippedBefore checks the library for an earlier rip of this disc:
// the same TMDB movie when the disc was identified (by the lookup or the
// user), else a rip with the same disc label that was never named after a
// movie (discs of different films can share a label). If there is one, the
// user chooses: overwrite replaces its raw rip, skip keeps it and rips
// nothing. Without an answer the earlier rip is kept.
func (a *App) askIfRippedBefore(ctx context.Context, device, discName string,
	match movieMatch, logCh chan<- logs.Entry) (overwrite, skip bool) {
	movies, err := a.lib().FindDuplicates(discName, match.tmdbID)
	if err != nil {
		logCh <- logs.Errorf(device, "Could not check the library: %v", err)
		return false, false
	}
	if len(movies) == 0 {
		return false, false
	}
	folders := make([]string, len(movies))
	for i, movie := range movies {
		folders[i] = movie.ID
	}

	answer, answered := askUser(ctx, a, device, "rip:exists",
		map[string]interface{}{
			"driveID":  device,
			"discName": discName,
			"files":    folders,
		}, a.overwriteCh)
	if answered && answer {
		logCh <- logs.Infof(device, "Ripping again over %v", folders)
		return true, false
	}
	logCh <- logs.Infof(device, "Already ripped as %v; keeping it", folders)
	return false, true
}

// SendOverwriteChoice answers a "rip:exists" question.
func (a *App) SendOverwriteChoice(overwrite bool) {
	select {
	case a.overwriteCh <- overwrite:
	default:
	}
}
