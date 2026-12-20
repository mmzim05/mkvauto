package ui

// ConfigInfo holds all config fields exposed to the frontend (settings form + preset manager).
type ConfigInfo struct {
	// Directories
	RawDir     string `json:"rawDir"`
	EncodedDir string `json:"encodedDir"`
	// Recovery of damaged discs: its work folder and how long bad areas
	// are retried (0 = the default).
	RecoveryDir          string `json:"recoveryDir"`
	RecoveryRetryMinutes int    `json:"recoveryRetryMinutes"`
	RecoveryAuto         bool   `json:"recoveryAuto"`

	// HandBrake
	HBBinary     string `json:"hbBinary"`
	HBPresetsDir string `json:"hbPresetsDir"`
	HBThreads    int    `json:"hbThreads"` // CPU cores for encoding (0 = all)
	MaxCores     int    `json:"maxCores"`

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

	// Auto transcode per disc type (requires preset to be set)

	// MakeMKV
	MKVBinary string `json:"mkvBinary"`

	// Thresholds
	MovieMinMins   int     `json:"movieMinMins"`
	EpisodeMinMins int     `json:"episodeMinMins"`
	SizeTolerance  float64 `json:"sizeTolerance"`

	// Subtitles read into text (OCR) and the vision model
	SubtitleOCR  bool   `json:"subtitleOCR"`
	Vision       string `json:"vision"`
	VisionURL    string `json:"visionURL"`
	VisionModel  string `json:"visionModel"`
	VisionAPIKey string `json:"visionAPIKey"`

	// ClipsDir is where the encoder test clips are kept.
	ClipsDir string `json:"clipsDir"`
	// The tuned pipeline (tune_*).
	TunePipeline bool   `json:"tunePipeline"`
	TunePreset   string `json:"tunePreset"`
	TuneParallel bool   `json:"tuneParallel"`
	// Encoder tuning before each encode (handbrake.tuning)
	TuningSpots     int     `json:"tuningSpots"`
	TuningPasses    int     `json:"tuningPasses"`
	TuningTolerance float64 `json:"tuningTolerance"` // 0.1 = 10%
	// The loop's attempts, thresholds and minimum size saving.
	TuningAttempts    int     `json:"tuningAttempts"`
	TuningVMAFMean    float64 `json:"tuningVMAFMean"`
	TuningVMAFLow     float64 `json:"tuningVMAFLow"`
	TuningCambiMargin float64 `json:"tuningCambiMargin"`
	TuningDetailLoss  float64 `json:"tuningDetailLoss"`
	TuningSoftness    float64 `json:"tuningSoftness"`
	TuningMinSaving   float64 `json:"tuningMinSaving"`
	TuningCapHours    float64 `json:"tuningCapHours"`
	TuningTargetHours float64 `json:"tuningTargetHours"`

	// Notifications
	DiscordWebhook string `json:"discordWebhook"`
	NtfyURL        string `json:"ntfyURL"`

	// TMDB
	TMDBEnabled bool   `json:"tmdbEnabled"`
	TMDBAPIKey  string `json:"tmdbAPIKey"`
}
