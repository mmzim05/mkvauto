package profile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mmzim/mkvauto/internal/proc"
	"github.com/mmzim/mkvauto/internal/subtitle"
)

// Subtitles are chosen for a viewer who speaks and reads subtitleLanguage:
// every track is kept, and the one to show without being asked is marked
// default (see chooseSubtitles):
//
//   - a film in another language (Passion of the Christ is all Aramaic)
//     shows its full subtitleLanguage track;
//   - a film in subtitleLanguage with foreign scenes (Avatar's Na'vi) gets
//     an extra track holding only the captions the disc flags as forced,
//     made default and forced, so the translations show by themselves;
//   - a film whose disc has a short forced-only track without forced flags
//     (its captions repeat lines of the full track, at the same moments;
//     a trivia track's do not) shows that track;
//   - a track that only describes sounds is never shown by default: its
//     film's dialogue is subtitled in the picture (Passion's English track
//     is "[sharp thud]" and the like).
//
// Blu-ray subtitles (PGS) flag forced captions inside the stream, so the
// captions are counted from the stream itself. With OCR on, each English
// PGS track is also read into a text track (internal/subtitle), which
// takes the default over the picture track it was read from; the picture
// tracks all stay.
const (
	subtitleLanguage = "eng"
	// forcedTrackShare: a subtitleLanguage track with at most this share of
	// the fullest one's captions is a forced-only track, if at least
	// repeatShare of its captions start within repeatWindow of one of the
	// fullest track (a forced-only track repeats its foreign-dialogue
	// lines). Measured: Avatar's unflagged fra/spa forced tracks 95% and
	// 100%; Flyboys' pop-up trivia track, which must not show, 13%.
	forcedTrackShare = 0.2
	repeatShare      = 0.8
	repeatWindow     = 500 * time.Millisecond
	subtitleTimeout  = 30 * time.Minute
)

// VisionLender lends a vision model for one conversion and returns how
// to give it back (subtitle.Options.Vision).
type VisionLender func(ctx context.Context) (subtitle.Vision, func() error, error)

type visionKey struct{}

// WithVision lends the subtitle reading of a detection a vision model
// that only this machine has (the downloaded local model); a server for
// every worker goes in Hints.Vision instead.
func WithVision(ctx context.Context, lend VisionLender) context.Context {
	return context.WithValue(ctx, visionKey{}, lend)
}

// ocrOptions says how a detection reads subtitles into text: nil when it
// does not, else under the detection's limits (proc.WithLimits), with
// the vision model of the hints or of ctx.
func ocrOptions(ctx context.Context, hints Hints) *subtitle.Options {
	if !hints.ReadSubtitles {
		return nil
	}
	options := &subtitle.Options{Threads: proc.FromContext(ctx).Cores}
	if lend, ok := ctx.Value(visionKey{}).(VisionLender); ok {
		options.Vision = lend
	}
	if hints.Vision != nil && hints.Vision.URL != "" {
		server := *hints.Vision
		options.Vision = func(context.Context) (subtitle.Vision, func() error, error) {
			return server, func() error { return nil }, nil
		}
	}
	return options
}

// SubtitleTrack is one subtitle track of a film, in the source's order.
type SubtitleTrack struct {
	Language string `json:"language"`
	Codec    string `json:"codec"`
	Captions int    `json:"captions"` // counted for PGS tracks only
	Forced   int    `json:"forced"`   // captions flagged forced
	// Starts is when each counted caption starts.
	Starts []time.Duration `json:"-"`
	// SoundOnly: its captions only describe sounds (known from OCR).
	SoundOnly bool `json:"sound_only,omitempty"`
	// OCR says how the track was read into Text (all captions) and
	// ForcedText (only the forced ones), or why it was not.
	OCR        string `json:"ocr,omitempty"`
	Text       string `json:"-"`
	ForcedText string `json:"-"`
}

type streamsOut struct {
	Streams []struct {
		Index       int    `json:"index"`
		CodecType   string `json:"codec_type"`
		CodecName   string `json:"codec_name"`
		Disposition struct {
			Default int `json:"default"`
		} `json:"disposition"`
		Tags struct {
			Language string `json:"language"`
		} `json:"tags"`
	} `json:"streams"`
}

// analyzeTracks reads the film's audio language (its default track's, else
// its first) and its subtitle tracks, counting the captions of the
// subtitleLanguage PGS tracks in one pass over the file, and reads them
// into text when ocr is set. progress reports the share read.
func analyzeTracks(ctx context.Context, path string, ocr *subtitle.Options,
	progress func(done float64)) (audioLanguage string,
	tracks []SubtitleTrack, err error) {
	out, err := run(ctx, 30*time.Second, "ffprobe", "-v", "error",
		"-show_entries", "stream=index,codec_type,codec_name:stream_tags=language:"+
			"stream_disposition=default", "-of", "json", path)
	if err != nil {
		return "", nil, fmt.Errorf("ffprobe tracks: %w", err)
	}
	var probe streamsOut
	if err := json.Unmarshal(out, &probe); err != nil {
		return "", nil, fmt.Errorf("ffprobe tracks: %w", err)
	}
	var counted []int   // stream indexes to count
	var countedAt []int // their positions in tracks
	for _, stream := range probe.Streams {
		switch stream.CodecType {
		case "audio":
			if audioLanguage == "" || stream.Disposition.Default == 1 {
				audioLanguage = stream.Tags.Language
			}
		case "subtitle":
			if stream.Tags.Language == subtitleLanguage &&
				stream.CodecName == "hdmv_pgs_subtitle" {
				counted = append(counted, stream.Index)
				countedAt = append(countedAt, len(tracks))
			}
			tracks = append(tracks, SubtitleTrack{Language: stream.Tags.Language,
				Codec: stream.CodecName})
		}
	}
	if len(counted) == 0 {
		return audioLanguage, tracks, nil
	}

	dir, err := os.MkdirTemp(filepath.Dir(path), subtitleWorkDir)
	if err != nil {
		return "", nil, fmt.Errorf("subtitle work folder: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	args := []string{"-v", "error", "-i", path}
	for position, index := range counted {
		args = append(args, "-map", "0:"+strconv.Itoa(index), "-c", "copy",
			filepath.Join(dir, fmt.Sprintf("%d.sup", position)))
	}
	if _, err := run(ctx, subtitleTimeout, "ffmpeg", args...); err != nil {
		return "", nil, fmt.Errorf("extract subtitles: %w", err)
	}
	for position, at := range countedAt {
		sup := filepath.Join(dir, fmt.Sprintf("%d.sup", position))
		share := func(done float64) {
			progress((float64(position) + done) / float64(len(countedAt)))
		}
		if err := readTrack(ctx, sup, ocr, &tracks[at], share); err != nil {
			return "", nil, err
		}
	}
	return audioLanguage, tracks, nil
}

// readTrack counts the captions of a PGS file and, with ocr, reads them
// into text. Failed OCR keeps the count and says why in track.OCR.
func readTrack(ctx context.Context, sup string, ocr *subtitle.Options,
	track *SubtitleTrack, progress func(done float64)) error {
	file, err := os.Open(sup)
	if err != nil {
		return fmt.Errorf("read subtitles: %w", err)
	}
	defer file.Close()
	if ocr != nil {
		result, err := subtitle.Convert(ctx, file, *ocr, progress)
		if err == nil {
			track.Captions, track.Forced = result.Captions, result.Forced
			track.Starts = result.Starts
			track.SoundOnly = result.SoundOnly
			track.Text, track.ForcedText = result.SRT, result.ForcedSRT
			track.OCR = result.Describe()
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		track.OCR = "not read: " + err.Error()
		if _, err := file.Seek(0, 0); err != nil {
			return fmt.Errorf("read subtitles: %w", err)
		}
	}
	captions, err := subtitle.ReadPGS(file)
	if err != nil {
		return fmt.Errorf("read subtitles: %w", err)
	}
	track.Captions = len(captions)
	for _, caption := range captions {
		track.Starts = append(track.Starts, caption.Start)
		if caption.Forced {
			track.Forced++
		}
	}
	return nil
}

// chooseSubtitles keeps one English track, the fullest (else one that
// only describes sounds), and one that holds only the forced captions
// when the film has some; the other English tracks (commentary, trivia,
// copies) are dropped. It sets which track shows by default and adds the
// text tracks OCR read (see addTextSubtitles).
func chooseSubtitles(a *Analysis, s *Settings) {
	s.AudioLanguage = a.AudioLanguage
	s.SubtitleTracks = make([]string, len(a.Subtitles))
	for index, track := range a.Subtitles {
		s.SubtitleTracks[index] = track.Language
	}
	fullest, mostForced, soundOnly := englishTracks(a)
	main := fullest
	switch {
	case fullest < 0 && soundOnly >= 0:
		main = soundOnly
		s.Reasons = append(s.Reasons, fmt.Sprintf(
			"English track %d only describes sounds (the dialogue is subtitled in the picture): kept, not shown by default",
			soundOnly+1))
	case fullest < 0:
		s.Reasons = append(s.Reasons, "no English Blu-ray subtitles: none shown by default")
	case a.AudioLanguage != "" && a.AudioLanguage != subtitleLanguage:
		s.SubtitleDefault = fullest + 1
		s.Reasons = append(s.Reasons, fmt.Sprintf(
			"film in %q: English subtitle track %d (%d captions) shows by default",
			a.AudioLanguage, fullest+1, a.Subtitles[fullest].Captions))
	case mostForced >= 0:
		s.SubtitleForcedFrom = mostForced + 1
		s.Reasons = append(s.Reasons, fmt.Sprintf(
			"%d captions of English track %d are forced (foreign dialogue): they get a track of their own that shows by default",
			a.Subtitles[mostForced].Forced, mostForced+1))
	default:
		useForcedOnlyTrack(a, s, fullest)
	}
	if main >= 0 {
		dropOtherEnglish(a, s, main)
	}
	addTextSubtitles(a, s, main)
}

// englishTracks finds the English tracks that matter: the one with the
// most captions, the one with the most forced captions and the last that
// only describes sounds (-1 for none).
func englishTracks(a *Analysis) (fullest, mostForced, soundOnly int) {
	fullest, mostForced, soundOnly = -1, -1, -1
	for index, track := range a.Subtitles {
		if track.Language != subtitleLanguage || track.Captions == 0 {
			continue
		}
		if track.SoundOnly {
			soundOnly = index
			continue
		}
		if fullest < 0 || track.Captions > a.Subtitles[fullest].Captions {
			fullest = index
		}
		if track.Forced > 0 && (mostForced < 0 ||
			track.Forced > a.Subtitles[mostForced].Forced) {
			mostForced = index
		}
	}
	return fullest, mostForced, soundOnly
}

// useForcedOnlyTrack looks for a short English track whose captions repeat
// the full track's: it holds only the foreign parts, so it shows by
// default. Without one the full track stays, not shown.
func useForcedOnlyTrack(a *Analysis, s *Settings, fullest int) {
	full := a.Subtitles[fullest]
	for index, track := range a.Subtitles {
		if index != fullest && track.Language == subtitleLanguage &&
			track.Captions > 0 && !track.SoundOnly &&
			float64(track.Captions) <= forcedTrackShare*float64(full.Captions) &&
			repeats(track, full) {
			s.SubtitleForcedOnly, s.SubtitleDefault = index+1, index+1
			s.Reasons = append(s.Reasons, fmt.Sprintf(
				"English track %d has %d captions against %d: only the foreign parts, shown by default",
				index+1, track.Captions, full.Captions))
			return
		}
	}
	s.Reasons = append(s.Reasons, fmt.Sprintf(
		"no forced English captions: English track %d kept, not shown by default",
		fullest+1))
}

// dropOtherEnglish drops the English tracks besides main and the
// forced-only one: commentary, trivia and copies.
func dropOtherEnglish(a *Analysis, s *Settings, main int) {
	var dropped []string
	for index, track := range a.Subtitles {
		if track.Language == subtitleLanguage && index != main &&
			index+1 != s.SubtitleForcedOnly {
			s.SubtitleDropped = append(s.SubtitleDropped, index+1)
			dropped = append(dropped, strconv.Itoa(index+1))
		}
	}
	if len(dropped) > 0 {
		s.Reasons = append(s.Reasons, "other English tracks dropped "+
			"(commentary, trivia, copies): "+strings.Join(dropped, ", "))
	}
}

// repeats reports whether most captions of short start with one of full:
// a forced-only track does, a trivia or commentary track does not.
func repeats(short, full SubtitleTrack) bool {
	if len(short.Starts) == 0 {
		return false
	}
	matched := 0
	for _, start := range short.Starts {
		// full.Starts is in order: find the first at or after start-window.
		i := sort.Search(len(full.Starts), func(i int) bool {
			return full.Starts[i] >= start-repeatWindow
		})
		if i < len(full.Starts) && full.Starts[i] <= start+repeatWindow {
			matched++
		}
	}
	return float64(matched) >= repeatShare*float64(len(short.Starts))
}

// addTextSubtitles adds the text OCR read of the kept English track
// (main, 0-based; -1 for none) and of the forced captions. Each text
// track takes the place of the picture track it was read from, the
// default included.
func addTextSubtitles(a *Analysis, s *Settings, main int) {
	for index, track := range a.Subtitles {
		if track.OCR != "" {
			s.Reasons = append(s.Reasons, fmt.Sprintf(
				"subtitle track %d: %s", index+1, track.OCR))
		}
	}
	add := func(source int, text string, forced bool) {
		s.TextSubtitles = append(s.TextSubtitles, TextSubtitle{
			Source: source, Language: a.Subtitles[source-1].Language,
			Forced: forced, SRT: text})
	}
	if main >= 0 && a.Subtitles[main].Text != "" {
		add(main+1, a.Subtitles[main].Text, false)
		if s.SubtitleDefault == main+1 {
			s.SubtitleDefault, s.TextDefault = 0, len(s.TextSubtitles)
		}
	}
	if from := s.SubtitleForcedFrom; from > 0 && a.Subtitles[from-1].ForcedText != "" {
		add(from, a.Subtitles[from-1].ForcedText, true)
		s.SubtitleForcedFrom, s.TextDefault = 0, len(s.TextSubtitles)
	}
	if only := s.SubtitleForcedOnly; only > 0 && a.Subtitles[only-1].Text != "" {
		add(only, a.Subtitles[only-1].Text, true)
		s.SubtitleDefault, s.TextDefault = 0, len(s.TextSubtitles)
	}
}
