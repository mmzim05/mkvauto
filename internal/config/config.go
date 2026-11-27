package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mmzim/mkvauto/internal/network"
	"github.com/spf13/viper"
)

type Config struct {
	RawDir         string                `mapstructure:"raw_dir"`
	EncodedDir     string                `mapstructure:"encoded_dir"`
	DiscordWebhook string                `mapstructure:"discord_webhook"`
	NtfyURL        string                `mapstructure:"ntfy_url"`
	Drive          DriveConfig           `mapstructure:"drive"`
	Thresholds     Thresholds            `mapstructure:"thresholds"`
	MakeMKV        MakeMKVConfig         `mapstructure:"makemkv"`
	HandBrake      HandBrakeConfig       `mapstructure:"handbrake"`
	TMDB           TMDBConfig            `mapstructure:"tmdb"`
	SkipEncoding   SkipEncodingConfig    `mapstructure:"skip_encoding"`
	Transcode      TranscodePromptConfig `mapstructure:"transcode"`
	Mounts         []network.MountConfig `mapstructure:"mounts"`
	// WorkerListen is where encode workers connect (default ":8081",
	// "off" to turn the worker API off).
	WorkerListen string `mapstructure:"worker_listen"`
}

// TranscodePromptConfig controls whether the Y/N transcode question is shown.
type TranscodePromptConfig struct {
	SkipPrompt bool `mapstructure:"skip_prompt"` // When true, skips the transcode Y/N question
	Default    bool `mapstructure:"default"`     // Value used when skip_prompt is true (true=transcode, false=rip-only)
}

// SkipEncodingConfig controls whether ripped files are added to the encoding queue per disc type.
type SkipEncodingConfig struct {
	BluRay bool `mapstructure:"bluray"`
	DVD    bool `mapstructure:"dvd"`
	UHD4K  bool `mapstructure:"uhd4k"`
}

type TMDBConfig struct {
	APIKey  string `mapstructure:"api_key"`
	Enabled bool   `mapstructure:"enabled"`
}

type DriveConfig struct {
	Path  string   `mapstructure:"path"`  // Single drive path (backwards compat)
	Paths []string `mapstructure:"paths"` // Multiple drive paths
}

// GetPaths returns the effective list of drive paths.
// If Paths is set it takes priority; otherwise falls back to Path.
func (d DriveConfig) GetPaths() []string {
	if len(d.Paths) > 0 {
		return d.Paths
	}
	if d.Path != "" {
		return []string{d.Path}
	}
	return nil
}

type Thresholds struct {
	MovieMinMinutes            int     `mapstructure:"movie_min_minutes"`
	EpisodeMinMinutes          int     `mapstructure:"episode_min_minutes"`
	MainFeatureSizeToleranceGB float64 `mapstructure:"main_feature_size_tolerance_gb"` // Titles within this many GB of the largest are considered equal; lowest source file number wins
}

type MakeMKVConfig struct {
	BinaryPath string `mapstructure:"binary_path"`
}

type HandBrakeConfig struct {
	BinaryPath string `mapstructure:"binary_path"`
	PresetsDir string `mapstructure:"presets_dir"`
	Threads    int    `mapstructure:"threads"` // CPU cores HandBrake is pinned to (0 = all)
	// CPUs is an explicit core list for taskset (e.g. "10-19"); it wins
	// over threads, and lets several workers on one machine use separate cores.
	CPUs string `mapstructure:"cpus"`
	// NoLocalEncode makes this machine a pure main server: it queues and
	// serves jobs but never encodes itself; only encode workers do.
	NoLocalEncode bool `mapstructure:"no_local_encode"`
	// EncoderPreset overrides the encoder speed the profile selector picks
	// (SVT-AV1 preset, 0 slowest to 13 fastest); empty keeps its choice.
	EncoderPreset string `mapstructure:"encoder_preset"`
	// AutoProfile picks encoder settings per movie from an inspection of
	// the rip. It is also used for any disc type with no preset set.
	AutoProfile bool             `mapstructure:"auto_profile"`
	BluRay      HandBrakeProfile `mapstructure:"bluray"`
	DVD         HandBrakeProfile `mapstructure:"dvd"`
	UHD4K       HandBrakeProfile `mapstructure:"uhd4k"`
}

type HandBrakeProfile struct {
	PresetFile        string   `mapstructure:"preset_file"`        // Filename in presets_dir
	PresetName        string   `mapstructure:"preset_name"`        // Name of preset within the file
	AutoTranscode     bool     `mapstructure:"auto_transcode"`     // Auto-transcode when this disc type is detected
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

	if err := v.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("failed to read config: %w", err)
	}

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("failed to parse config: %w", err)
	}

	// Expand ~ in directory paths
	cfg.RawDir = expandHome(cfg.RawDir)
	cfg.EncodedDir = expandHome(cfg.EncodedDir)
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
	if c.RawDir == "" {
		return fmt.Errorf("raw_dir is required")
	}
	if c.EncodedDir == "" {
		return fmt.Errorf("encoded_dir is required")
	}
	// discord_webhook is optional; omit to disable Discord notifications.
	if len(c.Drive.GetPaths()) == 0 {
		return fmt.Errorf("at least one drive path is required (set drive.path or drive.paths)")
	}
	return nil
}

// WriteAutoTranscode persists handbrake.{bluray,dvd,uhd4k}.auto_transcode to the config file.
func WriteAutoTranscode(configPath string, bluray, dvd, uhd4k bool) error {
	v := viper.New()
	v.SetConfigFile(configPath)
	_ = v.ReadInConfig()
	v.Set("handbrake.bluray.auto_transcode", bluray)
	v.Set("handbrake.dvd.auto_transcode", dvd)
	v.Set("handbrake.uhd4k.auto_transcode", uhd4k)
	return v.WriteConfig()
}

// WritePresetsDir persists handbrake.presets_dir to the config file.
func WritePresetsDir(configPath, dir string) error {
	v := viper.New()
	v.SetConfigFile(configPath)
	_ = v.ReadInConfig()
	v.Set("handbrake.presets_dir", dir)
	return v.WriteConfig()
}

// WriteSkipEncoding persists skip_encoding.{bluray,dvd,uhd4k} to the config file.
func WriteSkipEncoding(configPath string, bluray, dvd, uhd4k bool) error {
	v := viper.New()
	v.SetConfigFile(configPath)
	_ = v.ReadInConfig()
	v.Set("skip_encoding.bluray", bluray)
	v.Set("skip_encoding.dvd", dvd)
	v.Set("skip_encoding.uhd4k", uhd4k)
	return v.WriteConfig()
}

// WriteTranscodeSettings patches transcode.skip_prompt and transcode.default
// in-place in the YAML config file, inserting a transcode: block if absent.
func WriteTranscodeSettings(configPath string, skipPrompt, defaultTranscode bool) error {
	data, err := os.ReadFile(configPath)
	if err != nil {
		return err
	}
	lines := strings.Split(string(data), "\n")

	skipVal := "false"
	if skipPrompt {
		skipVal = "true"
	}
	defVal := "false"
	if defaultTranscode {
		defVal = "true"
	}

	inBlock := false
	wroteSkip := false
	wroteDef := false
	for i, line := range lines {
		if strings.HasPrefix(line, "transcode:") {
			inBlock = true
			continue
		}
		if inBlock {
			if strings.HasPrefix(line, "  skip_prompt:") {
				lines[i] = "  skip_prompt: " + skipVal
				wroteSkip = true
			} else if strings.HasPrefix(line, "  default:") {
				lines[i] = "  default: " + defVal
				wroteDef = true
			} else if line != "" && !strings.HasPrefix(line, " ") {
				inBlock = false
			}
		}
	}

	// If block didn't exist, append it
	if !wroteSkip || !wroteDef {
		if !inBlock {
			lines = append(lines, "transcode:")
		}
		if !wroteSkip {
			lines = append(lines, "  skip_prompt: "+skipVal)
		}
		if !wroteDef {
			lines = append(lines, "  default: "+defVal)
		}
	}

	return os.WriteFile(configPath, []byte(strings.Join(lines, "\n")), 0644)
}

// AllSettings is the flat struct used to read/write all editable config fields via the UI.
type AllSettings struct {
	RawDir         string   `json:"rawDir"`
	EncodedDir     string   `json:"encodedDir"`
	Drives         []string `json:"drives"`
	HBBinary       string   `json:"hbBinary"`
	HBThreads      int      `json:"hbThreads"`
	BlurayAudio    []string `json:"blurayAudio"`
	BluraySubtitle []string `json:"bluraySubtitle"`
	DVDAudio       []string `json:"dvdAudio"`
	DVDSubtitle    []string `json:"dvdSubtitle"`
	UHD4KAudio     []string `json:"uhd4kAudio"`
	UHD4KSubtitle  []string `json:"uhd4kSubtitle"`
	AutoBluray     bool     `json:"autoBluray"`
	AutoDVD        bool     `json:"autoDVD"`
	AutoUHD4K      bool     `json:"autoUHD4K"`
	MKVBinary      string   `json:"mkvBinary"`
	MovieMinMins   int      `json:"movieMinMins"`
	EpisodeMinMins int      `json:"episodeMinMins"`
	SizeTolerance  float64  `json:"sizeTolerance"`
	SkipPrompt     bool     `json:"skipPrompt"`
	DiscordWebhook string   `json:"discordWebhook"`
	NtfyURL        string   `json:"ntfyURL"`
	TMDBEnabled    bool     `json:"tmdbEnabled"`
	TMDBAPIKey     string   `json:"tmdbAPIKey"`
}

// WriteAllSettings persists all editable settings to the YAML config file using Viper.
// Existing keys not managed here (e.g. mounts, preset assignments) are preserved.
func WriteAllSettings(configPath string, s AllSettings) error {
	v := viper.New()
	v.SetConfigFile(configPath)
	_ = v.ReadInConfig()

	v.Set("raw_dir", s.RawDir)
	v.Set("encoded_dir", s.EncodedDir)
	if len(s.Drives) == 1 {
		v.Set("drive.path", s.Drives[0])
		v.Set("drive.paths", []string{})
	} else if len(s.Drives) > 1 {
		v.Set("drive.paths", s.Drives)
		v.Set("drive.path", "")
	}
	v.Set("handbrake.binary_path", s.HBBinary)
	v.Set("handbrake.threads", s.HBThreads)
	v.Set("handbrake.bluray.audio_languages", s.BlurayAudio)
	v.Set("handbrake.bluray.subtitle_languages", s.BluraySubtitle)
	v.Set("handbrake.bluray.auto_transcode", s.AutoBluray)
	v.Set("handbrake.dvd.audio_languages", s.DVDAudio)
	v.Set("handbrake.dvd.subtitle_languages", s.DVDSubtitle)
	v.Set("handbrake.dvd.auto_transcode", s.AutoDVD)
	v.Set("handbrake.uhd4k.audio_languages", s.UHD4KAudio)
	v.Set("handbrake.uhd4k.subtitle_languages", s.UHD4KSubtitle)
	v.Set("handbrake.uhd4k.auto_transcode", s.AutoUHD4K)
	v.Set("makemkv.binary_path", s.MKVBinary)
	v.Set("thresholds.movie_min_minutes", s.MovieMinMins)
	v.Set("thresholds.episode_min_minutes", s.EpisodeMinMins)
	v.Set("thresholds.main_feature_size_tolerance_gb", s.SizeTolerance)
	v.Set("transcode.skip_prompt", s.SkipPrompt)
	v.Set("discord_webhook", s.DiscordWebhook)
	v.Set("ntfy_url", s.NtfyURL)
	v.Set("tmdb.enabled", s.TMDBEnabled)
	v.Set("tmdb.api_key", s.TMDBAPIKey)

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
