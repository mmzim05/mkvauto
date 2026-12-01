package profile

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"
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
//     shows that track.
//
// Blu-ray subtitles (PGS) flag forced captions inside the stream, so the
// captions are counted from the stream itself.
const (
	subtitleLanguage = "eng"
	// forcedTrackShare: a subtitleLanguage track with at most this share of
	// the fullest one's captions is a forced-only track.
	forcedTrackShare = 0.2
	subtitleTimeout  = 30 * time.Minute
)

// SubtitleTrack is one subtitle track of a film, in the source's order.
type SubtitleTrack struct {
	Language string `json:"language"`
	Codec    string `json:"codec"`
	Captions int    `json:"captions"` // counted for PGS tracks only
	Forced   int    `json:"forced"`   // captions flagged forced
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
// subtitleLanguage PGS tracks in one pass over the file.
func analyzeTracks(ctx context.Context, path string) (audioLanguage string,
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
		file, err := os.Open(filepath.Join(dir, fmt.Sprintf("%d.sup", position)))
		if err != nil {
			return "", nil, fmt.Errorf("read subtitles: %w", err)
		}
		tracks[at].Captions, tracks[at].Forced, err = countCaptions(file)
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return "", nil, fmt.Errorf("read subtitles: %w", err)
		}
	}
	return audioLanguage, tracks, nil
}

// countCaptions counts the captions shown by a PGS (.sup) stream and how
// many of them are forced. A caption is a presentation composition segment
// with at least one object; an object's forced flag is bit 0x40 of its
// flags byte.
func countCaptions(sup io.Reader) (shown, forced int, err error) {
	header := make([]byte, 13)
	for {
		if _, err := io.ReadFull(sup, header); err != nil {
			if errors.Is(err, io.EOF) {
				return shown, forced, nil
			}
			return shown, forced, fmt.Errorf("pgs segment header: %w", err)
		}
		if header[0] != 'P' || header[1] != 'G' {
			return shown, forced, errors.New("not a PGS stream")
		}
		body := make([]byte, binary.BigEndian.Uint16(header[11:13]))
		if _, err := io.ReadFull(sup, body); err != nil {
			return shown, forced, fmt.Errorf("pgs segment: %w", err)
		}
		const presentation = 0x16
		if header[10] != presentation || len(body) < 11 || body[10] == 0 {
			continue
		}
		shown++
		offset := 11
		for object := 0; object < int(body[10]) && offset+8 <= len(body); object++ {
			flags := body[offset+3]
			if flags&0x40 != 0 {
				forced++
				break
			}
			offset += 8
			if flags&0x80 != 0 { // cropped: four more fields
				offset += 8
			}
		}
	}
}

// chooseSubtitles sets which subtitle track shows by default, and adds a
// forced-only track when the disc flags forced captions (see above).
func chooseSubtitles(a *Analysis, s *Settings) {
	s.AudioLanguage = a.AudioLanguage
	s.SubtitleTracks = make([]string, len(a.Subtitles))
	for index, track := range a.Subtitles {
		s.SubtitleTracks[index] = track.Language
	}
	fullest, mostForced := -1, -1
	for index, track := range a.Subtitles {
		if track.Language != subtitleLanguage || track.Captions == 0 {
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
	switch {
	case fullest < 0:
		s.Reasons = append(s.Reasons, "no English Blu-ray subtitles: all subtitle tracks kept, none shown by default")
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
		for index, track := range a.Subtitles {
			if index != fullest && track.Language == subtitleLanguage &&
				track.Captions > 0 &&
				float64(track.Captions) <= forcedTrackShare*float64(a.Subtitles[fullest].Captions) {
				s.SubtitleDefault = index + 1
				s.Reasons = append(s.Reasons, fmt.Sprintf(
					"English track %d has %d captions against %d: a forced-only track, shown by default",
					index+1, track.Captions, a.Subtitles[fullest].Captions))
				return
			}
		}
		s.Reasons = append(s.Reasons, "no forced English captions: all subtitle tracks kept, none shown by default")
	}
}
