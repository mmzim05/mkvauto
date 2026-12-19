package hub

import (
	"time"

	"github.com/mmzim/mkvauto/internal/sysstats"
	"github.com/mmzim/mkvauto/internal/update"
)

// Settings are what the window can change about a worker.
type Settings struct {
	Name    string `json:"name"`
	Color   string `json:"color"`   // "#rrggbb"
	Threads int    `json:"threads"` // cores per encode; 0 = the worker's default
	Enabled bool   `json:"enabled"` // false: paused (running encode frozen, no new jobs)
	// AutoEncode: the worker takes queued encodes by itself.
	AutoEncode bool `json:"auto_encode"`
	// EncodeFirst: it encodes queued movies before detecting settings.
	EncodeFirst bool `json:"encode_first"`
	// Adaptive: its encodes and detections run at idle priority, so they
	// step aside for other programs (internal/proc).
	Adaptive bool `json:"adaptive"`
}

// Info is a worker as the UI shows it.
type Info struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	LastSeen time.Time `json:"last_seen"`
	Online   bool      `json:"online"`
	Job      string    `json:"job,omitempty"`
	Color    string    `json:"color"`
	Threads  int       `json:"threads"`
	Enabled  bool      `json:"enabled"`
	Cores    int       `json:"cores"`
	Local    bool      `json:"local,omitempty"` // this machine's own encoder
	// AutoEncode: it takes queued encodes by itself.
	AutoEncode bool `json:"auto_encode"`
	// Adaptive: its encodes and detections run at idle priority.
	Adaptive bool `json:"adaptive"`
	// EncodeFirst: it encodes queued movies before detecting settings.
	EncodeFirst bool `json:"encode_first"`
	// Version is what it runs ("" for a worker too old to say); Outdated
	// when that is not this app's version. Updating: it was asked to
	// update and has not yet; UpdateError: why its last update failed.
	Version     string `json:"version,omitempty"`
	Outdated    bool   `json:"outdated,omitempty"`
	Updating    bool   `json:"updating,omitempty"`
	UpdateError string `json:"update_error,omitempty"`
	// UpdateProgress is the step its update is at once it has started
	// (nil while it still finishes its job).
	UpdateProgress *update.Progress `json:"update_progress,omitempty"`
	// Stats is how busy a remote worker's machine is, while it is online.
	// The page reads this machine's own from GetSystemStats.
	Stats *sysstats.Stats `json:"stats,omitempty"`
}
