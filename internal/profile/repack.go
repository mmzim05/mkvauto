package profile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"
)

// pictureCodecs are subtitle codecs drawn as pictures: the disc's own
// tracks, which OCR reads into text.
var pictureCodecs = map[string]bool{"hdmv_pgs_subtitle": true,
	"dvd_subtitle": true, "dvb_subtitle": true}

// SaveSubtitles copies the picture subtitle tracks of src (a raw rip, or
// an encode that still holds them) into dst, a subtitle-only Matroska
// file, so their text can be read again once the raw rip is gone. It
// reports false, writing nothing, when src has no picture track.
func SaveSubtitles(ctx context.Context, src, dst string) (bool, error) {
	out, err := run(ctx, 30*time.Second, "ffprobe", "-v", "error",
		"-select_streams", "s", "-show_entries", "stream=index,codec_name",
		"-of", "json", src)
	if err != nil {
		return false, fmt.Errorf("ffprobe subtitles: %w", err)
	}
	var probe streamsOut
	if err := json.Unmarshal(out, &probe); err != nil {
		return false, fmt.Errorf("ffprobe subtitles: %w", err)
	}
	tmp := dst + ".part"
	args := []string{"-v", "error", "-y", "-i", src}
	for _, stream := range probe.Streams {
		if pictureCodecs[stream.CodecName] {
			args = append(args, "-map", "0:"+strconv.Itoa(stream.Index))
		}
	}
	if len(args) == 5 {
		return false, nil
	}
	args = append(args, "-c", "copy", "-f", "matroska", tmp)
	if _, err := run(ctx, subtitleTimeout, "ffmpeg", args...); err != nil {
		return false, errors.Join(fmt.Errorf("save subtitles: %w", err),
			removeIfExists(tmp))
	}
	if err := os.Rename(tmp, dst); err != nil {
		return false, errors.Join(err, removeIfExists(tmp))
	}
	return true, nil
}

// PlanSubtitles plans the subtitle tracks of movie, an encode, as an
// encode would: pictures holds the disc's picture tracks (SaveSubtitles),
// which are read into text with OCR when hints say so. progress gets the
// share read.
func PlanSubtitles(ctx context.Context, movie, pictures string, hints Hints,
	progress func(done float64)) (Settings, error) {
	var s Settings
	out, err := run(ctx, 30*time.Second, "ffprobe", "-v", "error",
		"-select_streams", "a", "-show_entries",
		"stream=index,codec_type:stream_tags=language:stream_disposition=default",
		"-of", "json", movie)
	if err != nil {
		return s, fmt.Errorf("ffprobe audio: %w", err)
	}
	var probe streamsOut
	if err := json.Unmarshal(out, &probe); err != nil {
		return s, fmt.Errorf("ffprobe audio: %w", err)
	}
	a := &Analysis{}
	for _, stream := range probe.Streams {
		if a.AudioLanguage == "" || stream.Disposition.Default == 1 {
			a.AudioLanguage = stream.Tags.Language
		}
	}
	_, a.Subtitles, err = analyzeTracks(ctx, pictures, ocrOptions(ctx, hints), progress)
	if err != nil {
		return s, err
	}
	chooseSubtitles(a, &s)
	return s, nil
}

// RepackArgs are the ffmpeg arguments that copy movie to dst (Matroska)
// with the subtitle tracks s plans: video, audio, chapters and
// attachments from movie, the kept picture tracks from pictures (whose
// tracks s was planned from), then the text tracks from textFiles, each
// named and flagged as an encode would be. It fails when the plan needs
// a forced-only copy of a picture track, which only HandBrake can make.
func (s Settings) RepackArgs(movie, pictures string, textFiles []string,
	dst string) ([]string, error) {
	if s.SubtitleForcedFrom != 0 {
		return nil, fmt.Errorf("the forced captions of track %d could not be read into text",
			s.SubtitleForcedFrom)
	}
	if len(textFiles) != len(s.TextSubtitles) {
		return nil, fmt.Errorf("%d text files for %d text tracks",
			len(textFiles), len(s.TextSubtitles))
	}
	withText := len(textFiles) > 0
	args := []string{"-v", "error", "-y", "-i", movie, "-i", pictures}
	for _, file := range textFiles {
		args = append(args, "-i", file)
	}
	args = append(args, "-map", "0:v", "-map", "0:a?")
	kept, _ := s.keptSubtitles(nil, withText)
	type track struct {
		language    string
		shownAlways bool
	}
	var tracks []track
	for _, k := range kept {
		args = append(args, "-map", "1:s:"+strconv.Itoa(k-1))
		tracks = append(tracks, track{s.SubtitleTracks[k-1], k == s.SubtitleDefault})
	}
	for index, text := range s.TextSubtitles {
		args = append(args, "-map", strconv.Itoa(2+index)+":0")
		tracks = append(tracks, track{text.Language, index+1 == s.TextDefault})
	}
	args = append(args, "-map", "0:t?", "-map_metadata", "0",
		"-map_chapters", "0", "-c", "copy")
	names := s.trackNames(nil, withText)
	for index, t := range tracks {
		stream := "s:s:" + strconv.Itoa(index)
		disposition := "0"
		if t.shownAlways {
			disposition = "default"
		}
		args = append(args, "-metadata:"+stream, "language="+t.language,
			"-metadata:"+stream, "title="+names[index],
			"-disposition:"+stream[2:], disposition)
	}
	return append(args, "-f", "matroska", dst), nil
}
