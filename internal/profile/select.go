package profile

import (
	"fmt"
	"strings"
)

// Settings are the encoder choices for one movie. They are stored with the
// queue item, so a worker on another machine encodes exactly the same way.
type Settings struct {
	Encoder       string   `json:"encoder"`        // HandBrake encoder name
	Quality       float64  `json:"quality"`        // constant quality (CRF)
	EncoderPreset string   `json:"encoder_preset"` // SVT-AV1 preset, 0 slowest
	Options       string   `json:"options"`        // encoder options, colon separated
	Deinterlace   bool     `json:"deinterlace"`
	MaxWidth      int      `json:"max_width,omitempty"` // never upscale; 0 = source size
	MaxHeight     int      `json:"max_height,omitempty"`
	Class         string   `json:"class"`   // short label, e.g. "4K HDR10, film, grainy"
	Reasons       []string `json:"reasons"` // why each choice was made
}

// The numbers below are the tuning surface. They start from community
// guidance for SVT-AV1 and are meant to be adjusted from measured results
// (see the encoder tuning notes); every rule that changes a number adds a
// reason, so a result can always be explained.
const (
	encoder = "svt_av1_10bit"

	// CRF by picture size: bigger pictures hide more compression.
	crfSD  = 20.0
	crfHD  = 22.0
	crfUHD = 24.0

	encoderPresetDefault = "4"
)

// Select picks settings for an analysis.
func Select(a *Analysis) Settings {
	s := Settings{Encoder: encoder, EncoderPreset: encoderPresetDefault}
	opts := []string{}
	why := func(format string, args ...interface{}) {
		s.Reasons = append(s.Reasons, fmt.Sprintf(format, args...))
	}

	if a.Clip {
		return selectClip(a, s)
	}

	// Picture size sets the base quality.
	size := "HD"
	switch {
	case a.Width >= 3000 || a.Height >= 1800:
		size, s.Quality = "4K", crfUHD
	case a.Width >= 1200 || a.Height >= 700:
		s.Quality = crfHD
	default:
		size, s.Quality = "SD", crfSD
	}
	why("%s picture (%dx%d): base quality CRF %.0f", size, a.Width, a.Height, s.Quality)
	// Never upscale: the encode keeps the source's size.
	s.MaxWidth, s.MaxHeight = a.Width, a.Height

	// Dark footage shows banding and blocking first: spend more bits.
	if a.Dark >= 0.35 || a.Luma < 0.15 {
		s.Quality -= 2
		opts = append(opts, "enable-variance-boost=1", "variance-boost-strength=3",
			"variance-octile=4")
		why("dark film (mean brightness %.0f%%, %.0f%% of samples dark): CRF -2 and stronger variance boost against banding",
			a.Luma*100, a.Dark*100)
	} else {
		opts = append(opts, "enable-variance-boost=1", "variance-boost-strength=2")
		why("normal brightness: standard variance boost")
	}

	// Content and grain.
	switch {
	case a.Animated:
		why("animation: no grain to keep; quality is not relaxed, flat gradients band easily")
	case a.GrainLevel == GrainHeavy:
		s.Quality -= 2
		opts = append(opts, "film-grain=8", "film-grain-denoise=0")
		why("heavy grain (noise %.1f): CRF -2 to keep real grain, light grain synthesis on top", a.Noise)
	case a.GrainLevel == GrainMedium:
		s.Quality -= 1
		opts = append(opts, "film-grain=6", "film-grain-denoise=0")
		why("medium grain (noise %.1f): CRF -1, light grain synthesis", a.Noise)
	case a.GrainLevel == GrainLight:
		why("light grain (noise %.1f): no grain synthesis, the encoder keeps it", a.Noise)
	default:
		why("clean picture (noise %.1f): no grain handling", a.Noise)
	}

	// High frame rates cost more bits per second of film.
	if a.FPS > 30 {
		s.Quality += 1
		why("%.0f fps: CRF +1 (more frames share the detail)", a.FPS)
	}

	// Old interlaced DVDs need deinterlacing or they show combing.
	if a.Interlaced {
		s.Deinterlace = true
		why("interlaced picture: deinterlace")
	}

	switch a.Range {
	case HDR10, HLG:
		why("%s: 10-bit, colour metadata passed through", strings.ToUpper(a.Range))
	case DolbyVision:
		why("Dolby Vision: the HDR10 base layer is kept; AV1 in HandBrake cannot carry the Dolby Vision layer")
	default:
		why("SDR: 10-bit encode anyway, it avoids banding")
	}

	s.Options = strings.Join(opts, ":")
	s.Class = className(a, size)
	return s
}

// Quality for loose clips: what matters is a much smaller file that still
// looks good, not fidelity to film grain, so the quality is lower than for
// movies and no grain handling is done (game and phone footage is mostly
// compression noise, which the encoder should not spend bits on).
//
// The values come from a sweep on a noisy 1080p60 game clip (SVT-AV1
// preset 6): from CRF 30 to 50 the SSIM changed only 0.889 to 0.879 (VMAF
// 76 to 72) while the bitrate fell from 19.8 to 5.3 Mbps. CRF 42 gave
// 8.7 Mbps for about 1.5 VMAF points less than CRF 30.
const (
	clipCRFSD  = 38.0
	clipCRFHD  = 42.0
	clipCRFUHD = 44.0
)

func selectClip(a *Analysis, s Settings) Settings {
	size := "HD"
	switch {
	case a.Width >= 3000 || a.Height >= 1800:
		size, s.Quality = "4K", clipCRFUHD
	case a.Width >= 1200 || a.Height >= 700:
		s.Quality = clipCRFHD
	default:
		size, s.Quality = "SD", clipCRFSD
	}
	s.MaxWidth, s.MaxHeight = a.Width, a.Height
	s.Options = "enable-variance-boost=1:variance-boost-strength=2"
	s.Class = "Clip, " + size
	if a.Range != SDR {
		s.Class += ", " + strings.ToUpper(a.Range)
	}
	s.Deinterlace = a.Interlaced
	s.Reasons = []string{
		fmt.Sprintf("loose clip, %s picture (%dx%d): CRF %.0f, aimed at a much smaller file", size, a.Width, a.Height, s.Quality),
		"no grain handling: clip noise is mostly compression noise, not film grain",
	}
	if a.Interlaced {
		s.Reasons = append(s.Reasons, "interlaced picture: deinterlace")
	}
	return s
}

func className(a *Analysis, size string) string {
	parts := []string{size}
	switch a.Range {
	case HDR10:
		parts = append(parts, "HDR10")
	case HLG:
		parts = append(parts, "HLG")
	case DolbyVision:
		parts = append(parts, "Dolby Vision")
	}
	if a.Animated {
		parts = append(parts, "animation")
	} else {
		parts = append(parts, "live action")
		if a.GrainLevel != GrainNone {
			parts = append(parts, a.GrainLevel+" grain")
		}
	}
	if a.Dark >= 0.35 || a.Luma < 0.15 {
		parts = append(parts, "dark")
	}
	if a.Interlaced {
		parts = append(parts, "interlaced")
	}
	return strings.Join(parts, ", ")
}

// Args returns the HandBrakeCLI arguments for these settings. Audio and
// subtitles are copied through (limited to the given languages when set),
// because the goal is an encode true to the original.
func (s Settings) Args(audioLangs, subtitleLangs []string) []string {
	args := []string{
		"-f", "av_mkv",
		"-e", s.Encoder,
		"-q", fmt.Sprintf("%g", s.Quality),
		"--encoder-preset", s.EncoderPreset,
		"--vfr",
	}
	if s.Options != "" {
		args = append(args, "--encopts", s.Options)
	}
	if s.MaxWidth > 0 && s.MaxHeight > 0 {
		args = append(args, "--maxWidth", fmt.Sprint(s.MaxWidth),
			"--maxHeight", fmt.Sprint(s.MaxHeight))
	}
	if s.Deinterlace {
		args = append(args, "--comb-detect", "--decomb")
	}
	args = append(args, "--all-audio", "--aencoder", "copy",
		"--audio-fallback", "eac3", "--all-subtitles")
	if len(audioLangs) > 0 {
		args = append(args, "--audio-lang-list", strings.Join(audioLangs, ","))
	}
	if len(subtitleLangs) > 0 {
		args = append(args, "--subtitle-lang-list", strings.Join(subtitleLangs, ","))
	}
	return args
}
