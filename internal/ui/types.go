package ui

// PresetEntry represents a HandBrake preset available for assignment.
type PresetEntry struct {
	Name      string `json:"name"`
	File      string `json:"file"`
	IsBuiltin bool   `json:"isBuiltin"`
}

// PresetData holds available preset lists returned to the frontend.
type PresetData struct {
	Custom  []PresetEntry `json:"custom"`
	Builtin []PresetEntry `json:"builtin"`
}

// ConfigInfo holds all config fields exposed to the frontend (settings form + preset manager).
type ConfigInfo struct {
	// Directories
	RawDir     string `json:"rawDir"`
	EncodedDir string `json:"encodedDir"`

	// Drives (one or more paths)
	Drives     []string `json:"drives"`
	DriveCount int      `json:"driveCount"`

	// HandBrake
	HBBinary     string `json:"hbBinary"`
	HBPresetsDir string `json:"hbPresetsDir"`
	HBThreads    int    `json:"hbThreads"`

	// Per-disc language settings (comma-separated ISO 639-2 codes)
	BlurayAudio    string `json:"blurayAudio"`
	BluraySubtitle string `json:"bluraySubtitle"`
	DVDAudio       string `json:"dvdAudio"`
	DVDSubtitle    string `json:"dvdSubtitle"`
	UHD4KAudio     string `json:"uhd4kAudio"`
	UHD4KSubtitle  string `json:"uhd4kSubtitle"`

	// Preset assignments (for preset manager display)
	BlurayPreset string `json:"blurayPreset"`
	DVDPreset    string `json:"dvdPreset"`
	UHD4KPreset  string `json:"uhd4kPreset"`

	// MakeMKV
	MKVBinary string `json:"mkvBinary"`

	// Thresholds
	MovieMinMins   int     `json:"movieMinMins"`
	EpisodeMinMins int     `json:"episodeMinMins"`
	SizeTolerance  float64 `json:"sizeTolerance"`

	// Skip Encoding per disc type
	SkipBluray bool `json:"skipBluray"`
	SkipDVD    bool `json:"skipDVD"`
	SkipUHD4K  bool `json:"skipUHD4K"`

	// Transcode prompt
	SkipPrompt       bool `json:"skipPrompt"`
	DefaultTranscode bool `json:"defaultTranscode"`

	// Notifications
	DiscordWebhook string `json:"discordWebhook"`
	NtfyURL        string `json:"ntfyURL"`

	// TMDB
	TMDBEnabled bool   `json:"tmdbEnabled"`
	TMDBAPIKey  string `json:"tmdbAPIKey"`
}
