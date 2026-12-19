// Package profile inspects a ripped movie and picks encoder settings for it.
//
// Analyze measures the file (ffprobe for the format, ffmpeg on a dozen
// short samples for brightness and grain) and classifies it. Select turns
// that classification into HandBrake settings with a table of rules, each
// with a stated reason, so the result is explainable and easy to tune.
package profile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mmzim/mkvauto/internal/subtitle"
)

// Dynamic range of the video.
const (
	SDR         = "sdr"
	HDR10       = "hdr10"
	HLG         = "hlg"
	DolbyVision = "dolby-vision"
)

// combedShare is the share of sampled frames idet must find combed for the
// picture to count as interlaced or telecined; telecineRepeatedShare the share
// that repeats a field for it to be telecine (3:2 pulldown repeats a field
// in one frame in five).
const (
	combedShare           = 0.3
	telecineRepeatedShare = 0.1
)

// Grain levels, from the measured high-frequency noise in flat areas.
const (
	GrainNone   = "none"
	GrainLight  = "light"
	GrainMedium = "medium"
	GrainHeavy  = "heavy"
)

// Analysis is what was measured and inferred about one movie file.
type Analysis struct {
	Width    int     `json:"width"`
	Height   int     `json:"height"`
	BitDepth int     `json:"bit_depth"`
	FPS      float64 `json:"fps"`
	Duration float64 `json:"duration_seconds"`
	Codec    string  `json:"codec"`

	// Crop is the black bars the encode cuts (CropReason says why or why
	// not); zero keeps the source's exact frame.
	Crop       Crop   `json:"crop,omitempty"`
	CropReason string `json:"crop_reason,omitempty"`

	// Interlaced is true when the sampled frames show combing that is the
	// picture's own (video shot interlaced); Telecined when the combing
	// comes from 3:2 pulldown, film at 24 pictures a second put in 30
	// (idet sees a field repeated in about one frame in five): that is
	// undone, not deinterlaced.
	Interlaced bool `json:"interlaced"`
	Telecined  bool `json:"telecined,omitempty"`
	// CompressionNoise: an MPEG-2 source whose blocking (Grain.Blocking)
	// shows that the noise in its flat areas is compression noise.
	CompressionNoise bool   `json:"compression_noise,omitempty"`
	Range            string `json:"range"` // sdr, hdr10, hlg or dolby-vision

	// Animated comes from TMDB's genres; without them it is not guessed.
	Animated bool `json:"animated"`
	// Clip is set for loose recordings; see Hints.Clip.
	Clip bool `json:"clip,omitempty"`

	// Luma is the mean brightness (0..1) over the samples; Dark is the
	// share of samples whose mean brightness is below darkLuma.
	Luma float64 `json:"luma"`
	Dark float64 `json:"dark_share"`
	// Grain is the film's grain in dark, plain areas (see grain.go): the
	// median over the samples, in 10-bit code values. GrainLevel buckets
	// its fine value. GrainClips are the offsets (seconds) of the samples
	// with plain dark area, most first: the spots where grain synthesis is
	// tuned start with them.
	Grain      Grain     `json:"grain_measure"`
	GrainLevel string    `json:"grain"`
	GrainClips []float64 `json:"grain_clips,omitempty"`

	// AudioLanguage is the language of the film's default audio track;
	// Subtitles are its subtitle tracks (see subtitles.go). SubtitleError
	// says why they could not be read.
	AudioLanguage string          `json:"audio_language,omitempty"`
	Subtitles     []SubtitleTrack `json:"subtitles,omitempty"`
	SubtitleError string          `json:"subtitle_error,omitempty"`

	Samples int `json:"samples"`
}

// Hints are facts from outside the file.
type Hints struct {
	// Genres are TMDB genre names ("Animation", "Horror", ...).
	Genres []string
	// Clip marks a loose recording (game capture, phone video) where saving
	// space matters more than archival fidelity to film grain.
	Clip bool
	// ReadSubtitles reads the English picture subtitles into text tracks.
	ReadSubtitles bool `json:"read_subtitles,omitempty"`
	// Vision is a vision model server that settles the lines the OCR
	// engines read differently (see also WithVision).
	Vision *subtitle.Vision `json:"vision,omitempty"`
	// Tuning says how many spots and passes tune the grain (MatchGrain).
	Tuning Tuning `json:"tuning,omitempty"`
}

const (
	sampleCount   = 12
	sampleSeconds = 6
	darkLuma      = 0.18
)

// Analyze measures the movie at path. A failed sample is skipped; it only
// fails when nothing could be measured.
func Analyze(ctx context.Context, path string, hints Hints) (*Analysis, error) {
	return analyze(ctx, path, hints, func(string, float64) {})
}

// analyze is Analyze that reports the share of the samples measured.
func analyze(ctx context.Context, path string, hints Hints,
	measured Step) (*Analysis, error) {
	a, err := probe(ctx, path)
	if err != nil {
		return nil, err
	}
	// Reading subtitles into text takes about as long as the samples.
	samplesShare := 1.0
	if hints.ReadSubtitles && !hints.Clip {
		samplesShare = 0.5
	}
	samples, err := measureSamples(ctx, path, a, samplesShare, measured)
	if err != nil {
		return nil, err
	}
	samples.summarize(a)
	if !hints.Clip {
		tracksRead := func(done float64) {
			measured(SubtitleStep, samplesShare+(1-samplesShare)*done)
		}
		a.AudioLanguage, a.Subtitles, err = analyzeTracks(ctx, path,
			ocrOptions(ctx, hints), tracksRead)
		if err != nil {
			a.SubtitleError = err.Error()
		}
	}
	if !hints.Clip && a.Width > 0 && a.Height > 0 {
		if crop, why, err := DetectCrop(ctx, path, a.Duration, a.Width, a.Height); err == nil {
			a.Crop, a.CropReason = crop, why
		} else if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	classify(a, hints)
	return a, nil
}

// grainClipAt is a sample with plain dark areas, where grain measures.
type grainClipAt struct {
	at     float64
	blocks int
}

// samples are the measurements of the places sampled across the film.
type samples struct {
	lumas, fines, coarses []float64
	blockings             []float64
	combed, combTotal     float64
	repeated              float64
	clips                 []grainClipAt
}

// measureSamples measures the film at its sample points; a failed sample
// is skipped. share is the part of the progress the samples take.
func measureSamples(ctx context.Context, path string, a *Analysis, share float64,
	measured Step) (*samples, error) {
	found := &samples{}
	points := samplePoints(a.Duration)
	for index, at := range points {
		measured(measuringStep, share*float64(index)/float64(len(points)))
		s, err := measure(ctx, path, at, a)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}
		found.lumas = append(found.lumas, s.luma)
		found.blockings = append(found.blockings, s.grain.Blocking)
		if s.grain.Blocks > 0 {
			found.fines = append(found.fines, s.grain.Fine)
			found.coarses = append(found.coarses, s.grain.Coarse)
			found.clips = append(found.clips, grainClipAt{at, s.grain.Blocks})
		}
		found.combed += s.combed
		found.combTotal += s.frame
		found.repeated += s.repeated
	}
	if len(found.lumas) == 0 {
		return nil, errors.New("could not measure any part of the movie")
	}
	return found, nil
}

// summarize puts what the samples showed into the analysis.
func (found *samples) summarize(a *Analysis) {
	a.Samples = len(found.lumas)
	a.Luma = mean(found.lumas)
	dark := 0
	for _, luma := range found.lumas {
		if luma < darkLuma {
			dark++
		}
	}
	a.Dark = float64(dark) / float64(len(found.lumas))
	a.Grain = Grain{Fine: median(found.fines), Coarse: median(found.coarses),
		Blocks: len(found.fines), Blocking: median(found.blockings)}
	clips := found.clips
	sort.SliceStable(clips, func(i, j int) bool { return clips[i].blocks > clips[j].blocks })
	for _, clip := range clips {
		a.GrainClips = append(a.GrainClips, clip.at)
	}
	combed := found.combTotal > 0 && found.combed/found.combTotal > combedShare
	a.Telecined = combed && found.repeated/found.combTotal >= telecineRepeatedShare
	a.Interlaced = combed && !a.Telecined
}

// classify fills the fields derived from the measurements and hints.
func classify(a *Analysis, hints Hints) {
	a.GrainLevel = grainLevel(a.Grain.Fine)
	// MPEG-2 blocking: the noise measured in the flat areas is the codec's,
	// not the film's, so there is no grain to keep or to synthesise.
	if a.Codec == "mpeg2video" && a.Grain.Blocking >= mpeg2BlockMin {
		a.CompressionNoise = true
		a.GrainLevel = GrainNone
	}
	a.Clip = hints.Clip
	for _, g := range hints.Genres {
		if strings.EqualFold(g, "Animation") {
			a.Animated = true
		}
	}
}

// grainLevel buckets the fine grain measure. Measured film-wide medians:
// KPop Demon Hunters 0.7 (light grain added to digital animation),
// Interstellar 2.9 and The Nightmare Before Christmas 3.2 (35 mm film),
// Flyboys 5.2 and The Passion of the Christ 5.7 (grainy film stock).
func grainLevel(fine float64) string {
	switch {
	case fine < grainMatchMin:
		return GrainNone
	case fine < 2.5:
		return GrainLight
	case fine < 4.5:
		return GrainMedium
	default:
		return GrainHeavy
	}
}

// samplePoints spreads the samples over the film, skipping the opening
// logos and the credits.
func samplePoints(duration float64) []float64 {
	if duration <= 0 {
		return nil
	}
	if duration < sampleCount*sampleSeconds*2 {
		return []float64{0} // a clip: one pass over the start
	}
	start, end := duration*0.08, duration*0.85
	step := (end - start) / float64(sampleCount)
	points := make([]float64, sampleCount)
	for i := range points {
		points[i] = start + step*float64(i)
	}
	return points
}

type ffprobeOut struct {
	Streams []struct {
		CodecType     string `json:"codec_type"`
		CodecName     string `json:"codec_name"`
		Width         int    `json:"width"`
		Height        int    `json:"height"`
		PixFmt        string `json:"pix_fmt"`
		BitsPerRaw    string `json:"bits_per_raw_sample"`
		ColorTransfer string `json:"color_transfer"`
		AvgFrameRate  string `json:"avg_frame_rate"`
		SideDataList  []struct {
			Type string `json:"side_data_type"`
		} `json:"side_data_list"`
	} `json:"streams"`
	Format struct {
		Duration string `json:"duration"`
	} `json:"format"`
}

func probe(ctx context.Context, path string) (*Analysis, error) {
	out, err := run(ctx, 30*time.Second, "ffprobe", "-v", "error",
		"-select_streams", "v:0", "-show_streams", "-show_format",
		"-of", "json", path)
	if err != nil {
		return nil, fmt.Errorf("ffprobe: %w", err)
	}
	var p ffprobeOut
	if err := json.Unmarshal(out, &p); err != nil {
		return nil, err
	}
	if len(p.Streams) == 0 {
		return nil, errors.New("no video stream")
	}
	s := p.Streams[0]
	a := &Analysis{Width: s.Width, Height: s.Height, Codec: s.CodecName,
		BitDepth: bitDepth(s.PixFmt, s.BitsPerRaw), FPS: frameRate(s.AvgFrameRate),
		Range: SDR}
	a.Duration, _ = strconv.ParseFloat(p.Format.Duration, 64)
	switch s.ColorTransfer {
	case "smpte2084":
		a.Range = HDR10
	case "arib-std-b67":
		a.Range = HLG
	}
	for _, sd := range s.SideDataList {
		if strings.Contains(sd.Type, "DOVI") || strings.Contains(sd.Type, "Dolby Vision") {
			a.Range = DolbyVision
		}
	}
	return a, nil
}

func bitDepth(pixFmt, raw string) int {
	if n, err := strconv.Atoi(raw); err == nil && n > 0 {
		return n
	}
	switch {
	case strings.Contains(pixFmt, "12le"), strings.Contains(pixFmt, "12be"):
		return 12
	case strings.Contains(pixFmt, "10le"), strings.Contains(pixFmt, "10be"):
		return 10
	}
	return 8
}

func frameRate(rate string) float64 {
	num, den, ok := strings.Cut(rate, "/")
	if !ok {
		f, _ := strconv.ParseFloat(rate, 64)
		return f
	}
	n, _ := strconv.ParseFloat(num, 64)
	d, _ := strconv.ParseFloat(den, 64)
	if d == 0 {
		return 0
	}
	return math.Round(n/d*1000) / 1000
}

type sample struct {
	luma          float64
	grain         Grain
	combed, frame float64
	repeated      float64
}

// measure decodes sampleSeconds of video at the given offset at 2 frames a
// second and reads its brightness and grain (one decode, see grain.go),
// then counts combed frames.
func measure(ctx context.Context, path string, at float64, a *Analysis) (sample, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	g, luma, err := measureGrain(ctx, path, at, sampleSeconds, 2)
	if err != nil {
		return sample{}, err
	}
	// Combing: idet counts frames by type; its totals are in the log, so
	// read them separately (cheap, short).
	combed, frames, repeated := combStats(ctx, path, at)
	return sample{luma: luma, grain: g, combed: combed, frame: frames, repeated: repeated}, nil
}

// combStats runs idet over the sample and returns the interlaced, total
// and repeated-field frame counts.
func combStats(ctx context.Context, path string, at float64) (combed, frames, repeated float64) {
	cmd := command(ctx, "ffmpeg", "-hide_banner", "-ss",
		strconv.FormatFloat(at, 'f', 2, 64), "-t", strconv.Itoa(sampleSeconds),
		"-i", path, "-an", "-sn", "-dn", "-vf", "idet", "-f", "null", "-")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if cmd.Run() != nil {
		return 0, 0, 0
	}
	return parseIdet(stderr.String())
}

// parseIdet reads idet's summary: the frames it found interlaced, all
// frames, and those that repeat a field (the mark of telecine). ffmpeg
// prints the summary once per filter instance, an empty one first; the
// one with the most frames counts.
func parseIdet(log string) (combed, frames, repeated float64) {
	var latestRepeated float64
	for _, line := range strings.Split(log, "\n") {
		switch {
		case strings.Contains(line, "Repeated Fields:"):
			r := idetCounts(line)
			latestRepeated = r["Top"] + r["Bottom"]
		case strings.Contains(line, "Multi frame detection:"):
			m := idetCounts(line)
			if total := m["TFF"] + m["BFF"] + m["Progressive"]; total > frames {
				combed, frames, repeated = m["TFF"]+m["BFF"], total, latestRepeated
			}
		}
	}
	return combed, frames, repeated
}

// idetCount is one "Name: 123" of idet's summary; ffmpeg pads the number
// with spaces.
var idetCount = regexp.MustCompile(`(\w+):\s*(\d+)`)

func idetCounts(line string) map[string]float64 {
	counts := map[string]float64{}
	for _, m := range idetCount.FindAllStringSubmatch(line, -1) {
		counts[m[1]], _ = strconv.ParseFloat(m[2], 64)
	}
	return counts
}

func run(ctx context.Context, timeout time.Duration, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := command(ctx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return nil, fmt.Errorf("%s: %w: %s", name, err, msg)
	}
	return stdout.Bytes(), nil
}

func mean(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	sum := 0.0
	for _, x := range v {
		sum += x
	}
	return sum / float64(len(v))
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	if len(s)%2 == 1 {
		return s[len(s)/2]
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}
