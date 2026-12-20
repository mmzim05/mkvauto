package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/mmzim/mkvauto/internal/network"
	"github.com/mmzim/mkvauto/internal/proc"
	"github.com/spf13/viper"
)

type Config struct {
	RawDir         string                `mapstructure:"raw_dir"`
	EncodedDir     string                `mapstructure:"encoded_dir"`
	DiscordWebhook string                `mapstructure:"discord_webhook"`
	NtfyURL        string                `mapstructure:"ntfy_url"`
	Thresholds     Thresholds            `mapstructure:"thresholds"`
	MakeMKV        MakeMKVConfig         `mapstructure:"makemkv"`
	HandBrake      HandBrakeConfig       `mapstructure:"handbrake"`
	TMDB           TMDBConfig            `mapstructure:"tmdb"`
	Mounts         []network.MountConfig `mapstructure:"mounts"`
	Subtitles      SubtitlesConfig       `mapstructure:"subtitles"`
	Target         TargetConfig          `mapstructure:"archive"`
	Recovery       RecoveryConfig        `mapstructure:"recovery"`
	// WorkerListen is where encode workers connect (default ":8081",
	// "off" to turn the worker API off).
	WorkerListen string `mapstructure:"worker_listen"`
	// WebListen is where the web UI is served (default "127.0.0.1:8080", "off" in
	// the desktop app to serve only the window). The desktop app serves it
	// too, so the window and every browser show the same app and workers.
	// MKVAUTO_LISTEN wins over it.
	WebListen string `mapstructure:"web_listen"`
	// ClipsDir is where the encoder test clips of each film are kept (#106);
	// "" is ~/.local/share/mkvauto/clips.
	ClipsDir string `mapstructure:"clips_dir"`
}

// RecoveryConfig is how a damaged disc is recovered (internal/rescue).
type RecoveryConfig struct {
	// Dir is the work folder: the disc image, its extracted files and the
	// segment rips take about six times the film's size. Empty: a hidden
	// folder in the library. Pick a fast disk that is not encrypted.
	Dir string `mapstructure:"dir" json:"dir"`
	// RetryMinutes is how long the bad areas are retried after the first
	// pass; 0 uses DefaultRetryMinutes, a negative value turns it off.
	RetryMinutes int `mapstructure:"retry_minutes" json:"retry_minutes"`
	// Auto starts the recovery by itself when a rip fails with read errors.
	Auto bool `mapstructure:"auto" json:"auto"`
}

// DefaultRetryMinutes is how long a recovery retries the bad areas.
const DefaultRetryMinutes = 120

// WorkDir is where recoveries work.
func (c RecoveryConfig) WorkDir(encodedDir string) string {
	if c.Dir != "" {
		return c.Dir
	}
	return filepath.Join(encodedDir, ".mkvauto-recovery")
}

// RetrySeconds is the retry time in seconds (0: no retry).
func (c RecoveryConfig) RetrySeconds() int {
	switch {
	case c.RetryMinutes < 0:
		return 0
	case c.RetryMinutes == 0:
		return DefaultRetryMinutes * 60
	}
	return c.RetryMinutes * 60
}

// TargetConfig is what happens to a movie once it is encoded: its raw
// rip deleted after the encode checks out, and the movie moved to network
// storage (set in the network storage card).
type TargetConfig struct {
	// Dir is the folder that holds the movie folders on the network
	// storage, e.g. a Jellyfin movie library: a local path or a network address (smb://, nfs://, sftp:// ...).
	Dir string `mapstructure:"dir" json:"dir"`
	// AutoSend sends each movie there once it is encoded.
	AutoSend bool `mapstructure:"auto_send" json:"auto_send"`
	// DeleteRaw deletes the raw rip after encoding, once the encode has
	// the raw's length and decodes cleanly from start to end.
	DeleteRaw bool `mapstructure:"delete_raw" json:"delete_raw"`
	// Overwrite sends a movie over the same film already on the target
	// drive without asking; off, the user is asked and no answer keeps
	// the film there.
	Overwrite bool `mapstructure:"overwrite" json:"overwrite"`
}

// SubtitlesConfig says how picture subtitles are read into text tracks
// (internal/subtitle).
type SubtitlesConfig struct {
	// OCR reads English picture subtitles into text tracks (default on).
	OCR bool `mapstructure:"ocr"`
	// Vision is the vision model that settles the lines the OCR engines
	// read differently: VisionOff, VisionLocal (GLM-OCR, downloaded from
	// the settings) or VisionServer (an OpenAI-compatible server).
	Vision       string `mapstructure:"vision"`
	VisionURL    string `mapstructure:"vision_url"`
	VisionModel  string `mapstructure:"vision_model"`
	VisionAPIKey string `mapstructure:"vision_api_key"`
}

// Vision model choices (SubtitlesConfig.Vision); empty means off.
const (
	VisionOff    = "off"
	VisionLocal  = "local"
	VisionServer = "server"
)

type TMDBConfig struct {
	APIKey  string `mapstructure:"api_key"`
	Enabled bool   `mapstructure:"enabled"`
}

type Thresholds struct {
	MovieMinMinutes            int     `mapstructure:"movie_min_minutes"`
	EpisodeMinMinutes          int     `mapstructure:"episode_min_minutes"`
	MainFeatureSizeToleranceGB float64 `mapstructure:"main_feature_size_tolerance_gb"` // Titles within this many GB of the largest are considered equal; lowest source file number wins
}

type MakeMKVConfig struct {
	BinaryPath string `mapstructure:"binary_path"`
}

// Limits are how this machine's encodes and detections run.
func (h HandBrakeConfig) Limits() proc.Limits {
	return proc.Limits{Cores: h.Threads, Adaptive: h.Adaptive}
}

type HandBrakeConfig struct {
	BinaryPath string `mapstructure:"binary_path"`
	PresetsDir string `mapstructure:"presets_dir"`
	Threads    int    `mapstructure:"threads"` // CPU cores HandBrake is pinned to (0 = all)
	// Adaptive runs encodes and detections at idle CPU and I/O priority,
	// so they step aside for whatever else runs (see internal/proc).
	Adaptive bool `mapstructure:"adaptive"`
	// NoLocalEncode makes this machine a pure main server: it queues and
	// serves jobs but never encodes itself; only encode workers do.
	NoLocalEncode bool `mapstructure:"no_local_encode"`
	// EncoderPreset overrides the encoder speed the profile selector picks
	// (SVT-AV1 preset, 0 slowest to 13 fastest); empty keeps its choice.
	EncoderPreset string `mapstructure:"encoder_preset"`
	// AutoProfile picks encoder settings per movie from an inspection of
	// the rip. It is also used for any disc type with no preset set.
	AutoProfile bool `mapstructure:"auto_profile"`
	// Tuning: how many spots and passes tune the grain before an encode,
	// and the mean error that is good enough (profile.Tuning).
	Tuning TuningConfig `mapstructure:"tuning"`
	// The tuned pipeline (#121, #128) encodes each film scene by scene with
	// its own denoise, CRF and grain, in place of the selector + HandBrake
	// path. TunePipeline turns it on (default; films only, never extras or
	// loose clips; when a tool it needs is missing the old path is used
	// and the log says why). TunePreset is "quality", "balanced" (default)
	// or "saver", or "ask" to ask after tuning. TuneParallel tunes the
	// grain at the same time as the encoder sweeps. TuneDir is where its
	// work folders go (default ~/.local/share/mkvauto/tune).
	TunePipeline bool             `mapstructure:"tune_pipeline"`
	TunePreset   string           `mapstructure:"tune_preset"`
	TuneParallel bool             `mapstructure:"tune_parallel"`
	TuneDir      string           `mapstructure:"tune_dir"`
	BluRay       HandBrakeProfile `mapstructure:"bluray"`
	DVD          HandBrakeProfile `mapstructure:"dvd"`
	UHD4K        HandBrakeProfile `mapstructure:"uhd4k"`
}

type TuningConfig struct {
	Spots     int     `mapstructure:"spots"`
	Passes    int     `mapstructure:"passes"`
	Tolerance float64 `mapstructure:"tolerance"` // 0.1 = 10%
	// The encoder tuning loop: trial encodes it may spend, the quality it
	// aims for and the size a step up must save (internal/profile).
	Attempts    int     `mapstructure:"attempts"`
	VMAFMean    float64 `mapstructure:"vmaf_mean"`
	VMAFLow     float64 `mapstructure:"vmaf_low"`
	CambiMargin float64 `mapstructure:"cambi_margin"`
	DetailLoss  float64 `mapstructure:"detail_loss"`
	Softness    float64 `mapstructure:"softness"`
	MinSaving   float64 `mapstructure:"min_saving"`
	// Time budget per film in hours (internal/profile/budget.go).
	CapHours    float64 `mapstructure:"cap_hours"`
	TargetHours float64 `mapstructure:"target_hours"`
}

type HandBrakeProfile struct {
	PresetFile        string   `mapstructure:"preset_file"`        // Filename in presets_dir
	PresetName        string   `mapstructure:"preset_name"`        // Name of preset within the file
	AudioLanguages    []string `mapstructure:"audio_languages"`    // Audio languages to include (e.g., ["eng"])
	SubtitleLanguages []string `mapstructure:"subtitle_languages"` // Subtitle languages to include (e.g., ["eng"])
}

// Load reads the configuration from the config file
func Load(configPath string) (*Config, error) {
	v := viper.New()

	if configPath != "" {
		v.SetConfigFile(configPath)
	} else {
		// Look for config in home directory or current directory
		home, err := os.UserHomeDir()
		if err == nil {
			v.AddConfigPath(filepath.Join(home, ".config", "mkvauto"))
		}
		v.AddConfigPath(".")
		v.SetConfigName("config")
		v.SetConfigType("yaml")
	}

	// Set defaults
	v.SetDefault("drive.path", "/dev/sr0")
	v.SetDefault("thresholds.movie_min_minutes", 60)
	v.SetDefault("thresholds.episode_min_minutes", 18)
	v.SetDefault("thresholds.main_feature_size_tolerance_gb", 0.1)
	v.SetDefault("makemkv.binary_path", "makemkvcon")
	v.SetDefault("handbrake.binary_path", "HandBrakeCLI")
	v.SetDefault("handbrake.adaptive", true)
	v.SetDefault("handbrake.tune_pipeline", true)
	v.SetDefault("handbrake.tune_preset", "balanced")
	v.SetDefault("handbrake.tuning.spots", 8)
	v.SetDefault("handbrake.tuning.passes", 3)
	v.SetDefault("handbrake.tuning.tolerance", 0.1)
	v.SetDefault("handbrake.tuning.attempts", 6)
	v.SetDefault("handbrake.tuning.vmaf_mean", 96.0)
	v.SetDefault("handbrake.tuning.vmaf_low", 92.0)
	v.SetDefault("handbrake.tuning.cambi_margin", 0.5)
	v.SetDefault("handbrake.tuning.detail_loss", 0.02)
	v.SetDefault("handbrake.tuning.softness", 0.10)
	v.SetDefault("handbrake.tuning.min_saving", 0.35)
	v.SetDefault("subtitles.ocr", true)

	if err := v.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("failed to read config: %w", err)
	}
	// What the app saved wins over the file people edit.
	saved, err := readSettings(SettingsPath(v.ConfigFileUsed()))
	if err != nil {
		return nil, err
	}
	if err := v.MergeConfigMap(saved); err != nil {
		return nil, fmt.Errorf("merge %s: %w", SettingsFile, err)
	}

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("failed to parse config: %w", err)
	}

	// Expand ~ in directory paths
	cfg.RawDir = expandHome(cfg.RawDir)
	cfg.EncodedDir = expandHome(cfg.EncodedDir)
	cfg.Target.Dir = expandHome(cfg.Target.Dir)
	for i := range cfg.Mounts {
		cfg.Mounts[i].MountPoint = expandHome(cfg.Mounts[i].MountPoint)
	}

	// Validate configuration
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	return &cfg, nil
}

// Validate checks if the configuration is valid.
// Binary existence is checked separately by setup.RunChecks.
func (c *Config) Validate() error {
	if c.EncodedDir == "" {
		return fmt.Errorf("encoded_dir is required")
	}
	// discord_webhook is optional; omit to disable Discord notifications.
	// Optical drives are found automatically (disk.Drives); an old
	// drive: section is ignored.
	return nil
}

// SettingsFile is what the app saves its settings in, next to the config
// file. config.yaml is for people and is never rewritten; settings.json
// wins over it.
const SettingsFile = "settings.json"

// SettingsPath is where the settings of the config file at configPath are
// saved.
func SettingsPath(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), SettingsFile)
}

// readSettings reads the saved settings; none saved yet is an empty map.
func readSettings(path string) (map[string]interface{}, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return map[string]interface{}{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	saved := map[string]interface{}{}
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return saved, nil
}

// configForWrite reads the saved settings before some keys are changed and
// written back to settings.json. A missing file starts empty; a file that
// cannot be read or parsed is an error, so writing never replaces it with
// only the new keys.
func configForWrite(configPath string) (*viper.Viper, error) {
	path := SettingsPath(configPath)
	saved, err := readSettings(path)
	if err != nil {
		return nil, err
	}
	v := viper.New()
	v.SetConfigFile(path)
	v.SetConfigType("json")
	if err := v.MergeConfigMap(saved); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return v, nil
}

// WritePresetsDir persists handbrake.presets_dir to the config file.
func WritePresetsDir(configPath, dir string) error {
	v, err := configForWrite(configPath)
	if err != nil {
		return err
	}
	v.Set("handbrake.presets_dir", dir)
	return v.WriteConfig()
}

// AllSettings is the flat struct used to read/write all editable config fields via the UI.
type AllSettings struct {
	RawDir     string `json:"rawDir"`
	EncodedDir string `json:"encodedDir"`
	// Recovery of damaged discs (recovery.*)
	RecoveryDir          string   `json:"recoveryDir"`
	RecoveryRetryMinutes int      `json:"recoveryRetryMinutes"`
	RecoveryAuto         bool     `json:"recoveryAuto"`
	HBBinary             string   `json:"hbBinary"`
	HBThreads            int      `json:"hbThreads"`
	BlurayAudio          []string `json:"blurayAudio"`
	BluraySubtitle       []string `json:"bluraySubtitle"`
	DVDAudio             []string `json:"dvdAudio"`
	DVDSubtitle          []string `json:"dvdSubtitle"`
	UHD4KAudio           []string `json:"uhd4kAudio"`
	UHD4KSubtitle        []string `json:"uhd4kSubtitle"`
	MKVBinary            string   `json:"mkvBinary"`
	MovieMinMins         int      `json:"movieMinMins"`
	EpisodeMinMins       int      `json:"episodeMinMins"`
	SizeTolerance        float64  `json:"sizeTolerance"`
	DiscordWebhook       string   `json:"discordWebhook"`
	NtfyURL              string   `json:"ntfyURL"`
	TMDBEnabled          bool     `json:"tmdbEnabled"`
	TMDBAPIKey           string   `json:"tmdbAPIKey"`
	SubtitleOCR          bool     `json:"subtitleOCR"`
	Vision               string   `json:"vision"`
	VisionURL            string   `json:"visionURL"`
	VisionModel          string   `json:"visionModel"`
	VisionAPIKey         string   `json:"visionAPIKey"`
	// ClipsDir is where the encoder test clips are kept.
	ClipsDir string `json:"clipsDir"`
	// The tuned pipeline (tune_*): on or off, the preset ("quality",
	// "balanced", "saver" or "ask") and whether grain tuning runs beside
	// the encoder sweeps.
	TunePipeline bool   `json:"tunePipeline"`
	TunePreset   string `json:"tunePreset"`
	TuneParallel bool   `json:"tuneParallel"`
	// Encoder tuning before each encode (handbrake.tuning)
	TuningSpots     int     `json:"tuningSpots"`
	TuningPasses    int     `json:"tuningPasses"`
	TuningTolerance float64 `json:"tuningTolerance"` // 0.1 = 10%
	// The loop's attempts, the thresholds it aims for and the minimum
	// size saving of a step up (0.05 = 5%).
	TuningAttempts    int     `json:"tuningAttempts"`
	TuningVMAFMean    float64 `json:"tuningVMAFMean"`
	TuningVMAFLow     float64 `json:"tuningVMAFLow"`
	TuningCambiMargin float64 `json:"tuningCambiMargin"`
	TuningDetailLoss  float64 `json:"tuningDetailLoss"`
	TuningSoftness    float64 `json:"tuningSoftness"`
	TuningMinSaving   float64 `json:"tuningMinSaving"`
	// The time budget of a film: the hard cap and the soft target, in hours.
	TuningCapHours    float64 `json:"tuningCapHours"`
	TuningTargetHours float64 `json:"tuningTargetHours"`
}

// WriteTarget saves the network storage settings (archive.*).
func WriteTarget(configPath string, target TargetConfig) error {
	v, err := configForWrite(configPath)
	if err != nil {
		return err
	}
	v.Set("archive.dir", target.Dir)
	v.Set("archive.auto_send", target.AutoSend)
	v.Set("archive.delete_raw", target.DeleteRaw)
	v.Set("archive.overwrite", target.Overwrite)
	return v.WriteConfig()
}

// WriteDiscTypePreset sets the preset file and name of a disc type in the
// config. discType is "bluray", "dvd" or "uhd4k".
func WriteDiscTypePreset(configPath, discType, presetFile, presetName string) error {
	switch discType {
	case "bluray", "dvd", "uhd4k":
	default:
		return fmt.Errorf("unknown disc type %q", discType)
	}
	v, err := configForWrite(configPath)
	if err != nil {
		return err
	}
	v.Set("handbrake."+discType+".preset_file", presetFile)
	v.Set("handbrake."+discType+".preset_name", presetName)
	return v.WriteConfig()
}

// WriteLocalLimits saves how many cores this machine's encoder uses
// (handbrake.threads) and whether at adaptive priority (handbrake.adaptive).
func WriteLocalLimits(configPath string, threads int, adaptive bool) error {
	v, err := configForWrite(configPath)
	if err != nil {
		return err
	}
	v.Set("handbrake.threads", threads)
	v.Set("handbrake.adaptive", adaptive)
	return v.WriteConfig()
}

// WriteTuningThreshold saves one threshold of the encoder tuning
// (handbrake.tuning.<key>, such as vmaf_mean).
func WriteTuningThreshold(configPath, key string, value float64) error {
	v, err := configForWrite(configPath)
	if err != nil {
		return err
	}
	v.Set("handbrake.tuning."+key, value)
	return v.WriteConfig()
}

// WriteAllSettings persists all editable settings to the YAML config file using Viper.
// Existing keys not managed here (e.g. mounts, preset assignments) are preserved.
func WriteAllSettings(configPath string, s AllSettings) error {
	v, err := configForWrite(configPath)
	if err != nil {
		return err
	}

	v.Set("raw_dir", s.RawDir)
	v.Set("encoded_dir", s.EncodedDir)
	v.Set("recovery.dir", s.RecoveryDir)
	v.Set("recovery.retry_minutes", s.RecoveryRetryMinutes)
	v.Set("recovery.auto", s.RecoveryAuto)
	v.Set("handbrake.binary_path", s.HBBinary)
	v.Set("handbrake.threads", s.HBThreads)
	v.Set("handbrake.bluray.audio_languages", s.BlurayAudio)
	v.Set("handbrake.bluray.subtitle_languages", s.BluraySubtitle)
	v.Set("handbrake.dvd.audio_languages", s.DVDAudio)
	v.Set("handbrake.dvd.subtitle_languages", s.DVDSubtitle)
	v.Set("handbrake.uhd4k.audio_languages", s.UHD4KAudio)
	v.Set("handbrake.uhd4k.subtitle_languages", s.UHD4KSubtitle)
	v.Set("makemkv.binary_path", s.MKVBinary)
	v.Set("thresholds.movie_min_minutes", s.MovieMinMins)
	v.Set("thresholds.episode_min_minutes", s.EpisodeMinMins)
	v.Set("thresholds.main_feature_size_tolerance_gb", s.SizeTolerance)
	v.Set("discord_webhook", s.DiscordWebhook)
	v.Set("ntfy_url", s.NtfyURL)
	v.Set("tmdb.enabled", s.TMDBEnabled)
	v.Set("tmdb.api_key", s.TMDBAPIKey)
	v.Set("subtitles.ocr", s.SubtitleOCR)
	v.Set("subtitles.vision", s.Vision)
	v.Set("subtitles.vision_url", s.VisionURL)
	v.Set("subtitles.vision_model", s.VisionModel)
	v.Set("subtitles.vision_api_key", s.VisionAPIKey)
	v.Set("clips_dir", s.ClipsDir)
	v.Set("handbrake.tune_pipeline", s.TunePipeline)
	v.Set("handbrake.tune_preset", s.TunePreset)
	v.Set("handbrake.tune_parallel", s.TuneParallel)
	v.Set("handbrake.tuning.spots", s.TuningSpots)
	v.Set("handbrake.tuning.passes", s.TuningPasses)
	v.Set("handbrake.tuning.tolerance", s.TuningTolerance)
	v.Set("handbrake.tuning.attempts", s.TuningAttempts)
	v.Set("handbrake.tuning.vmaf_mean", s.TuningVMAFMean)
	v.Set("handbrake.tuning.vmaf_low", s.TuningVMAFLow)
	v.Set("handbrake.tuning.cambi_margin", s.TuningCambiMargin)
	v.Set("handbrake.tuning.detail_loss", s.TuningDetailLoss)
	v.Set("handbrake.tuning.softness", s.TuningSoftness)
	v.Set("handbrake.tuning.min_saving", s.TuningMinSaving)
	v.Set("handbrake.tuning.cap_hours", s.TuningCapHours)
	v.Set("handbrake.tuning.target_hours", s.TuningTargetHours)

	return v.WriteConfig()
}

// expandHome replaces a leading ~ with the user's home directory.
func expandHome(path string) string {
	if path == "" || path[0] != '~' {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, path[1:])
}
