// Package model holds shared data types used by both internal/app and internal/ui.
// It must not import either of those packages.
package model

import "github.com/mmzim/mkvauto/internal/disk"

// Title represents a rippable title on a disc, sent to the frontend for selection.
type Title struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Duration string `json:"duration"`
	Size     string `json:"size"`
	Selected bool   `json:"selected"`
}

// PresetAssignment carries a preset assignment from the UI to app.go.
type PresetAssignment struct {
	DiscType disk.DiscType
	File     string
	Name     string
}

// TranscodeSettingsMsg carries settings changes from the UI to app.go.
type TranscodeSettingsMsg struct {
	SkipPrompt bool
	Default    bool
}

// MovieCandidate is one TMDB search result offered for a disc.
type MovieCandidate struct {
	ID        int    `json:"id"`
	Title     string `json:"title"`
	Year      string `json:"year"`
	Overview  string `json:"overview"`
	PosterURL string `json:"posterURL"`
}

// ArtworkOption is one TMDB image offered for a movie: Path identifies it,
// URL is a thumbnail to show.
type ArtworkOption struct {
	Path string `json:"path"`
	URL  string `json:"url"`
}

// ArtworkChoice is the cover and backdrop the user picked: a TMDB path, or
// the user's own image (an upload wins over a path).
type ArtworkChoice struct {
	Poster         string `json:"poster"`
	Backdrop       string `json:"backdrop"`
	PosterUpload   []byte `json:"posterUpload"`
	BackdropUpload []byte `json:"backdropUpload"`
}
