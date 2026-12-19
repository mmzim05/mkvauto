package profile

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/text/language"
	"golang.org/x/text/language/display"
)

// Settings are the encoder choices for one movie. They are stored with the
// queue item, so a worker on another machine encodes exactly the same way.
type Settings struct {
	Encoder       string  `json:"encoder"`        // HandBrake encoder name
	Quality       float64 `json:"quality"`        // constant quality (CRF)
	EncoderPreset string  `json:"encoder_preset"` // SVT-AV1 preset, 0 slowest
	Options       string  `json:"options"`        // encoder options, colon separated
	Deinterlace   bool    `json:"deinterlace"`
	// Telecine: film put in 30 pictures a second by 3:2 pulldown; the
	// encode takes the pulldown out (HandBrake's detelecine) instead of
	// deinterlacing, which would blend the film's pictures.
	Telecine  bool `json:"telecine,omitempty"`
	MaxWidth  int  `json:"max_width,omitempty"` // never upscale; 0 = source size
	MaxHeight int  `json:"max_height,omitempty"`
	// AudioLanguage is the film's own spoken language; its audio is kept
	// even when the config limits audio to other languages.
	AudioLanguage string `json:"audio_language,omitempty"`
	// SubtitleTracks holds the language of each subtitle track of the
	// source, in order. SubtitleDefault (1-based) is the track shown by
	// default, SubtitleForcedFrom the track whose forced captions get a
	// track of their own, shown by default, and SubtitleForcedOnly a
	// track that holds only forced captions (see chooseSubtitles).
	// SubtitleDropped are tracks the encode leaves out. 0 means none.
	SubtitleTracks     []string `json:"subtitle_tracks,omitempty"`
	SubtitleDefault    int      `json:"subtitle_default,omitempty"`
	SubtitleForcedFrom int      `json:"subtitle_forced_from,omitempty"`
	SubtitleForcedOnly int      `json:"subtitle_forced_only,omitempty"`
	SubtitleDropped    []int    `json:"subtitle_dropped,omitempty"`
	// TextSubtitles are subtitle tracks OCR read into text, added after
	// the source's in place of the picture tracks they were read from;
	// TextDefault (1-based) is the one shown by default.
	TextSubtitles []TextSubtitle `json:"text_subtitles,omitempty"`
	TextDefault   int            `json:"text_default,omitempty"`
	// GrainTable is a film grain table (MatchGrain) that grav1synth writes
	// into the finished encode (ApplyGrainTable); empty when the encoder's
	// own grain settings stay.
	GrainTable string `json:"grain_table,omitempty"`
	// GrainScenes scale the table's strength scene by scene (scenes.go);
	// ApplyGrainTable writes it as one entry per scene. Kept apart, as
	// the table's text per scene would be hundreds of kilobytes.
	GrainScenes []GrainScene `json:"grain_scenes,omitempty"`
	// Spots are the places of the film the selector worked on (busiest
	// places, grain spots); the quality check measures the same ones.
	Spots []Spot `json:"spots,omitempty"`
	// SizeEstimate is the size of the whole encode the trial clips predict
	// (difficulty-weighted); PredictedBytes the same corrected by the
	// error of earlier films of its category (calibration.go). The size
	// of the finished encode is compared with SizeEstimate.
	SizeEstimate int64 `json:"size_estimate,omitempty"`
	// ProjectedSeconds is the time the encode should take on the worker that
	// tuned it (budget.go).
	ProjectedSeconds int64 `json:"projected_seconds,omitempty"`
	PredictedBytes   int64 `json:"predicted_bytes,omitempty"`
	// Crop is the black bars the encode cuts (zero: none).
	Crop    Crop     `json:"crop,omitempty"`
	Class   string   `json:"class"`   // short label, e.g. "4K HDR10, film, grainy"
	Reasons []string `json:"reasons"` // why each choice was made
}

// TextSubtitle is a subtitle track read into text: a SubRip (SRT) file,
// written beside the encode for HandBrake to add.
type TextSubtitle struct {
	Source   int    `json:"source"` // the 1-based subtitle track it was read from
	Language string `json:"language"`
	Forced   bool   `json:"forced,omitempty"` // only the forced captions
	SRT      string `json:"srt"`
}

// The numbers below are the tuning surface. They start from community
// guidance for SVT-AV1 and are meant to be adjusted from measured results
// (see the encoder tuning notes); every rule that changes a number adds a
// reason, so a result can always be explained.
const (
	encoder = "svt_av1_10bit"

	// CRF by picture size: bigger pictures hide more compression.
	// Measured 2026-11-27 (SVT-AV1 preset 4, three 20 s sections per film,
	// VMAF per frame; 4K model for UHD): a dark grainy 1080p stop-motion
	// film kept mean VMAF 98.1-98.6 at CRF 22 and showed no banding at 25;
	// a 4K HDR animated film kept 98.7-99.5 at CRF 26 for about 40% less
	// size than CRF 22. SD has not been measured yet.
	// Coverage 2026-11-28 (ten 20 s sections spread over each film, the
	// settings these rules give): mean VMAF per section / 1%-low median /
	// median bitrate: Nightmare Before Christmas CRF 22 93.4-99.7 / 92.3 /
	// 4.6 Mbps; KPop Demon Hunters (4K) CRF 26 97.7-100 / 97.4 / 2.4 Mbps;
	// Interstellar (4K, 35 mm and IMAX grain) CRF 28 92.4-97.9 / 92.5 /
	// 9.1 Mbps; Flyboys CRF 23 92.3-99.5 / 90.9 / 3.5 Mbps; Passion of the
	// Christ CRF 23 95.0-99.4 / 91.7 / 8.4 Mbps. The low sections are fine
	// texture and grain in dark scenes: halving the CRF there raised VMAF
	// by under 2 points, so they are left to grain synthesis instead.
	crfSD  = 20.0
	crfHD  = 24.0
	crfUHD = 28.0

	encoderPresetDefault = "4"
)

// selection is the settings being chosen for an analysis, rule by rule.
type selection struct {
	a    *Analysis
	s    Settings
	opts []string
	size string // "4K", "HD" or "SD"
}

// why records the reason for a choice.
func (sel *selection) why(format string, args ...interface{}) {
	sel.s.Reasons = append(sel.s.Reasons, fmt.Sprintf(format, args...))
}

// Select picks settings for an analysis.
func Select(a *Analysis) Settings {
	sel := &selection{a: a, s: Settings{Encoder: encoder,
		EncoderPreset: encoderPresetDefault}}
	if a.Clip {
		return selectClip(a, sel.s)
	}
	sel.pictureSize()
	sel.brightness()
	sel.grain()
	// High frame rates cost more bits per second of film.
	if a.FPS > 30 {
		sel.s.Quality += 1
		sel.why("%.0f fps: CRF +1 (more frames share the detail)", a.FPS)
	}
	// Old interlaced DVDs need deinterlacing or they show combing.
	if a.Interlaced {
		sel.s.Deinterlace = true
		sel.why("interlaced picture: deinterlace")
	}
	if a.Telecined {
		sel.s.Telecine = true
		sel.why("telecined film (3:2 pulldown: combing with a field repeated in about one frame in five): the pulldown is taken out, not deinterlaced")
	}
	sel.colour()
	sel.s.Crop = a.Crop
	if a.CropReason != "" {
		sel.s.Reasons = append(sel.s.Reasons, a.CropReason)
	}
	if a.SubtitleError != "" {
		sel.s.Reasons = append(sel.s.Reasons, "subtitles not read ("+a.SubtitleError+"): all kept, none shown by default")
	} else {
		chooseSubtitles(a, &sel.s)
	}
	sel.s.Options = strings.Join(sel.opts, ":")
	sel.s.Class = className(a, sel.size)
	return sel.s
}

// pictureSize sets the base quality from the picture size.
func (sel *selection) pictureSize() {
	a := sel.a
	sel.size = "HD"
	switch {
	case a.Width >= 3000 || a.Height >= 1800:
		sel.size, sel.s.Quality = "4K", crfUHD
	case a.Width >= 1200 || a.Height >= 700:
		sel.s.Quality = crfHD
	default:
		sel.size, sel.s.Quality = "SD", crfSD
	}
	sel.why("%s picture (%dx%d): base quality CRF %.0f", sel.size, a.Width, a.Height, sel.s.Quality)
	// Never upscale: the encode keeps the source's size.
	sel.s.MaxWidth, sel.s.MaxHeight = a.Width, a.Height
	if sel.size == "SD" {
		sel.why("SD source: kept at %dx%d with its pixel aspect (anamorphic display size), never upscaled", a.Width, a.Height)
	}
}

// brightness spends more bits on dark footage, which shows banding and
// blocking first.
func (sel *selection) brightness() {
	a := sel.a
	if a.Dark >= 0.35 || a.Luma < 0.15 {
		sel.s.Quality -= 2
		sel.opts = append(sel.opts, "enable-variance-boost=1",
			"variance-boost-strength=3", "variance-octile=4")
		sel.why("dark film (mean brightness %.0f%%, %.0f%% of samples dark): CRF -2 and stronger variance boost against banding",
			a.Luma*100, a.Dark*100)
		return
	}
	sel.opts = append(sel.opts, "enable-variance-boost=1", "variance-boost-strength=2")
	sel.why("normal brightness: standard variance boost")
}

// grain: measured, never assumed from the genre (stop-motion is shot on
// film, and digital animation often has grain added). The real grain is
// kept (no denoising) and grain synthesis tops up what the encoder
// smooths away; MatchGrain sets the level from trial encodes, this is
// the estimate used without them.
func (sel *selection) grain() {
	a := sel.a
	if a.Animated {
		sel.why("animation: quality is not relaxed, flat gradients band easily")
	}
	if a.CompressionNoise {
		sel.why("MPEG-2 blocking (edge steps %.2f times those inside blocks): the noise measured in flat areas (%.1f fine) is compression noise, not film grain; no grain synthesis",
			a.Grain.Blocking, a.Grain.Fine)
		return
	}
	switch a.GrainLevel {
	case GrainHeavy:
		sel.s.Quality--
		sel.why("heavy grain (%.1f/%.1f fine/coarse): CRF -1, grain eats bits the picture needs", a.Grain.Fine, a.Grain.Coarse)
	case GrainMedium:
		sel.why("medium grain (%.1f/%.1f fine/coarse)", a.Grain.Fine, a.Grain.Coarse)
	case GrainLight:
		sel.why("light grain (%.1f/%.1f fine/coarse)", a.Grain.Fine, a.Grain.Coarse)
	default:
		sel.why("no grain (%.1f): no grain handling", a.Grain.Fine)
	}
	if level := estimateGrainLevel(a.Grain.Fine); level > 0 {
		sel.opts = append(sel.opts, grainOptions(level, false))
		sel.why("grain synthesis film-grain=%d (estimate from the grain measure)", level)
	}
}

// colour notes how the picture's range is handled.
func (sel *selection) colour() {
	switch sel.a.Range {
	case HDR10, HLG:
		sel.why("%s: 10-bit, colour metadata passed through", strings.ToUpper(sel.a.Range))
	case DolbyVision:
		sel.why("Dolby Vision: the HDR10 base layer is kept; AV1 in HandBrake cannot carry the Dolby Vision layer")
	default:
		sel.why("SDR: 10-bit encode anyway, it avoids banding")
	}
}

// estimateGrainLevel guesses the film-grain level that restores the
// grain an encode smooths away. The trial encodes (MatchGrain) matched
// about three times the fine grain measure: 16 for 5.7 (Passion of the
// Christ), 15 for 5.2 (Flyboys), 10 for 3.2 (The Nightmare Before
// Christmas).
func estimateGrainLevel(fine float64) int {
	if fine < grainMatchMin {
		return 0
	}
	return min(int(3*fine+0.5), 50)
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
	}
	if a.GrainLevel != GrainNone {
		parts = append(parts, a.GrainLevel+" grain")
	}
	if a.Dark >= 0.35 || a.Luma < 0.15 {
		parts = append(parts, "dark")
	}
	if a.Interlaced {
		parts = append(parts, "interlaced")
	}
	if a.Telecined {
		parts = append(parts, "telecined")
	}
	return strings.Join(parts, ", ")
}

// combArgs are the filters that undo what the source's fields do to the
// picture: the pulldown of a telecined film, then the combing that is left
// (or all of an interlaced one's).
func (s Settings) combArgs() []string {
	var args []string
	if s.Telecine {
		args = append(args, "--detelecine")
	}
	if s.Telecine || s.Deinterlace {
		args = append(args, "--comb-detect", "--decomb")
	}
	return args
}

// Args returns the HandBrakeCLI arguments for these settings. Audio and
// subtitles are copied through (limited to the given languages when set),
// because the goal is an encode true to the original. textFiles are where
// the TextSubtitles were written, in their order.
func (s Settings) Args(audioLangs, subtitleLangs, textFiles []string) []string {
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
	// The encode keeps the source's frame: no scaling, the source's pixel
	// aspect (anamorphic DVDs stay 720 wide), and black bars cut only
	// when every sample agrees on them (DetectCrop).
	args = append(args, s.Crop.HandBrakeArgs()...)
	args = append(args, "--auto-anamorphic")
	if s.MaxWidth > 0 && s.MaxHeight > 0 {
		args = append(args, "--maxWidth", fmt.Sprint(s.MaxWidth),
			"--maxHeight", fmt.Sprint(s.MaxHeight))
	}
	args = append(args, s.combArgs()...)
	args = append(args, "--all-audio", "--aencoder", "copy",
		"--audio-fallback", "eac3")
	if len(audioLangs) > 0 {
		if s.AudioLanguage != "" && !slices.Contains(audioLangs, s.AudioLanguage) {
			audioLangs = append(slices.Clip(audioLangs), s.AudioLanguage)
		}
		args = append(args, "--audio-lang-list", strings.Join(audioLangs, ","))
	}
	text := s.textArgs(textFiles)
	withText := text != nil
	args = append(args, s.subtitleArgs(subtitleLangs, withText)...)
	args = append(args, text...)
	return append(args, s.nameArgs(subtitleLangs, withText)...)
}

// nameArgs names every subtitle track by its language alone ("English"),
// and the one holding only forced captions "English (foreign parts)", so
// the player's menu reads plainly (see trackNames).
func (s Settings) nameArgs(subtitleLangs []string, withText bool) []string {
	names := s.trackNames(subtitleLangs, withText)
	if len(names) == 0 {
		return nil
	}
	return []string{"--subname", strings.Join(names, ",")}
}

// trackNames are the names of the subtitle tracks an encode keeps, in
// order: the kept tracks of the source, the forced-only copy, then the
// text tracks. Jellyfin adds the format and Default itself. A name that
// repeats gets a number ("English 2").
func (s Settings) trackNames(subtitleLangs []string, withText bool) []string {
	if len(s.SubtitleTracks) == 0 {
		return nil
	}
	var names []string
	kept, forcedFrom := s.keptSubtitles(subtitleLangs, withText)
	for _, track := range kept {
		names = append(names, trackName(s.SubtitleTracks[track-1],
			track == s.SubtitleForcedOnly))
	}
	if forcedFrom > 0 {
		names = append(names, trackName(s.SubtitleTracks[forcedFrom-1], true))
	}
	if withText {
		for _, text := range s.TextSubtitles {
			names = append(names, trackName(text.Language, text.Forced))
		}
	}
	seen := map[string]int{}
	for index, name := range names {
		seen[name]++
		if seen[name] > 1 {
			names[index] = fmt.Sprintf("%s %d", name, seen[name])
		}
	}
	return names
}

// trackName is a subtitle track's name: its language in English, and
// "(foreign parts)" when it holds only the forced captions.
func trackName(code string, forced bool) string {
	name := strings.ToUpper(code)
	if tag, err := language.Parse(code); err == nil && code != "und" {
		if english := display.English.Languages().Name(tag); english != "" {
			name = english
		}
	}
	if forced {
		return name + " (foreign parts)"
	}
	return name
}

// textArgs adds the text subtitle files (SRT, UTF-8) after the source's
// tracks.
func (s Settings) textArgs(textFiles []string) []string {
	if len(textFiles) == 0 || len(textFiles) != len(s.TextSubtitles) {
		return nil
	}
	languages := make([]string, len(s.TextSubtitles))
	codesets := make([]string, len(s.TextSubtitles))
	for index, text := range s.TextSubtitles {
		languages[index], codesets[index] = text.Language, "UTF-8"
	}
	args := []string{"--srt-file", strings.Join(textFiles, ","),
		"--srt-lang", strings.Join(languages, ","),
		"--srt-codeset", strings.Join(codesets, ",")}
	if s.TextDefault > 0 {
		args = append(args, "--srt-default="+strconv.Itoa(s.TextDefault))
	}
	return args
}

// subtitleArgs picks the source's subtitle tracks the encode keeps (see
// keptSubtitles) and marks the one to show by default: either a track of
// the source, or a copy of one holding only its forced captions, added
// after the others. Settings from before the tracks were known keep
// every track (or those in subtitleLangs).
func (s Settings) subtitleArgs(subtitleLangs []string, withText bool) []string {
	if len(s.SubtitleTracks) == 0 {
		if len(subtitleLangs) > 0 {
			return []string{"--all-subtitles", "--subtitle-lang-list",
				strings.Join(subtitleLangs, ",")}
		}
		return []string{"--all-subtitles"}
	}
	kept, forcedFrom := s.keptSubtitles(subtitleLangs, withText)
	tracks := make([]string, 0, len(kept)+1)
	shown := 0 // position of SubtitleDefault among the kept tracks
	for _, track := range kept {
		tracks = append(tracks, strconv.Itoa(track))
		if track == s.SubtitleDefault {
			shown = len(tracks)
		}
	}
	if forcedFrom > 0 {
		tracks = append(tracks, strconv.Itoa(forcedFrom))
		added := strconv.Itoa(len(tracks))
		return []string{"--subtitle", strings.Join(tracks, ","),
			"--subtitle-forced=" + added, "--subtitle-default=" + added}
	}
	if len(tracks) == 0 {
		return []string{"--subtitle", "none"}
	}
	args := []string{"--subtitle", strings.Join(tracks, ",")}
	if shown > 0 {
		args = append(args, "--subtitle-default="+strconv.Itoa(shown))
	}
	return args
}

// keptSubtitles lists the source tracks the encode keeps (1-based, in
// order) and the track a forced-only copy is made from (0: none): every
// track but the dropped ones and, withText, those a text track replaces;
// with subtitleLangs, only those languages plus the planned default and
// forced tracks.
func (s Settings) keptSubtitles(subtitleLangs []string, withText bool) (kept []int, forcedFrom int) {
	replaced := map[int]bool{}
	if withText {
		for _, text := range s.TextSubtitles {
			replaced[text.Source] = true
		}
	}
	for index, language := range s.SubtitleTracks {
		track := index + 1
		planned := track == s.SubtitleDefault || track == s.SubtitleForcedFrom ||
			track == s.SubtitleForcedOnly
		if replaced[track] || slices.Contains(s.SubtitleDropped, track) ||
			len(subtitleLangs) > 0 && !slices.Contains(subtitleLangs, language) && !planned {
			continue
		}
		kept = append(kept, track)
	}
	return kept, s.SubtitleForcedFrom
}
