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
