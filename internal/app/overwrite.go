package app

import (
	"context"
	"fmt"
)

// askIfRippedBefore checks the library for movies ripped from a disc with
// this label. If there are any, the user chooses: overwrite replaces their
// raw rip, skip keeps it and rips nothing. Without an answer the earlier
// rip is kept.
func (a *App) askIfRippedBefore(ctx context.Context, device, discName string,
	logCh chan<- string) (overwrite, skip bool) {
	movies, err := a.lib().FindByDisc(discName)
	if err != nil {
		logCh <- fmt.Sprintf("[%s] Could not check the library: %v", device, err)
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
		logCh <- fmt.Sprintf("[%s] Ripping again over %v", device, folders)
		return true, false
	}
	logCh <- fmt.Sprintf("[%s] Already ripped as %v; keeping it", device, folders)
	return false, true
}

// SendOverwriteChoice answers a "rip:exists" question.
func (a *App) SendOverwriteChoice(overwrite bool) {
	select {
	case a.overwriteCh <- overwrite:
	default:
	}
}
