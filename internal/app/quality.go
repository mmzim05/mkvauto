package app

import (
	"fmt"

	"github.com/mmzim/mkvauto/internal/profile"
)

// GetQuality returns what the last check of a movie's encode against its
// raw measured (profile.Quality), or nil for a movie checked before the
// data was saved: the page then shows the text report only.
func (a *App) GetQuality(id string) (*profile.Quality, error) {
	if _, err := a.lib().Get(id); err != nil {
		return nil, err
	}
	return profile.LoadQuality(a.lib().Dir(id))
}

// MeasureQuality checks a movie's encode against its raw again on the
// sections the selector worked on, as a movie task (one at a time, at idle
// priority, cancelable like the others). The page hears of the new data
// with rips:update.
func (a *App) MeasureQuality(id string) error {
	movie, err := a.lib().Get(id)
	if err != nil {
		return err
	}
	if movie.Path == "" || movie.EncodedPath == "" {
		return fmt.Errorf("%s needs its raw rip and its encode to be compared", id)
	}
	a.tasks.Add(id, taskReport)
	return nil
}
