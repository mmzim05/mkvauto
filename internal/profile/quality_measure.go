package profile

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// measureTimeout bounds one section's or one file's measuring.
const measureTimeout = 30 * time.Minute

// worstThumbs is how many sections get a picture, the lowest VMAF first.
const worstThumbs = 5

// thumbWidth is the width of each half of a section's picture.
const thumbWidth = 480

// MeasureQuality compares the encode with the raw on the sections the
// settings selector worked on (sectionSpots), saves nothing, and returns the
// data. dir is the movie's folder, where the previous check's sections
// are read from and the pictures of the worst sections go. step is told
// how much is done (0 to 1).
func MeasureQuality(ctx context.Context, raw, encoded, dir string,
	settings *Settings, step func(done float64)) (*Quality, error) {
	source, err := probe(ctx, raw)
	if err != nil {
		return nil, err
	}
	previous, _ := LoadQuality(dir)
	var crop Crop
	if settings != nil {
		crop = settings.Crop
	}
	spots := sectionSpots(settings, previous, source.Duration)
	quality := &Quality{Version: qualityVersion, Measured: time.Now(),
		Duration: source.Duration}
	for index, spot := range spots {
		step(float64(index) / float64(len(spots)+2))
		section, err := measureSection(ctx, raw, encoded, spot, crop)
		if err != nil {
			return nil, err
		}
		quality.Sections = append(quality.Sections, section)
	}
	step(float64(len(spots)) / float64(len(spots)+2))
	if quality.Raw, err = mediaSize(ctx, raw); err != nil {
		return nil, err
	}
	if quality.Encoded, err = mediaSize(ctx, encoded); err != nil {
		return nil, err
	}
	carryVerdicts(quality, previous)
	step(float64(len(spots)+1) / float64(len(spots)+2))
	if err := saveThumbs(ctx, raw, encoded, dir, crop, quality); err != nil {
		return nil, err
	}
	step(1)
	return quality, nil
}

// measureSection measures one place: the grain and the detail as the
// report always did, and the picture scores frame by frame.
func measureSection(ctx context.Context, raw, encoded string, spot Spot, crop Crop) (Section, error) {
	section := Section{At: spot.At, Seconds: sampleSeconds, Kind: spot.Kind}
	rawGrain, _, rawErr := measureGrainCropped(ctx, raw, spot.At, sampleSeconds, 2, crop)
	encodedGrain, _, encodedErr := measureGrain(ctx, encoded, spot.At, sampleSeconds, 2)
	if err := ctx.Err(); err != nil {
		return section, err
	}
	if rawErr == nil && encodedErr == nil && rawGrain.Blocks > 0 && rawGrain.Fine > 0 {
		section.HasGrain = true
		section.RawFine, section.EncodedFine = rawGrain.Fine, encodedGrain.Fine
		section.RawCoarse, section.EncodedCoarse = rawGrain.Coarse, encodedGrain.Coarse
	}
	if detail, err := detailAt(ctx, raw, encoded, crop, spot.At); err == nil {
		section.Detail, section.HasDetail = detail, true
	} else if ctx.Err() != nil {
		return section, ctx.Err()
	}
	scores, err := frameScores(ctx, raw, encoded, crop, spot.At, sampleSeconds)
	if err != nil {
		return section, err
	}
	section.VMAF, section.VMAFMin, section.PSNR, section.SSIM =
		scores.vmaf, scores.vmafMin, scores.psnr, scores.ssim
	// XPSNR is a second opinion; a failure of it never loses the section.
	if xp, err := xpsnrOf(ctx, raw, encoded, crop, spot.At, sampleSeconds); err == nil {
		section.XPSNR = xp
	} else if ctx.Err() != nil {
		return section, ctx.Err()
	}
	return section, nil
}

// scores are the picture scores of a stretch.
type scores struct{ vmaf, vmafMin, psnr, ssim float64 }

// frameScores compares the encode with the raw over seconds from at with
// libvmaf (VMAF, PSNR of the luma, SSIM). Frames are paired by number, not
// by time stamp: the two files' stamps drift and libvmaf would pair a
// frame with its neighbour (VMAF 4 on those).
func frameScores(ctx context.Context, raw, encoded string, crop Crop, at, seconds float64) (scores, error) {
	log, err := os.CreateTemp("", "mkvauto-vmaf-*.json")
	if err != nil {
		return scores{}, err
	}
	log.Close()
	defer os.Remove(log.Name())
	start, length := strconv.FormatFloat(at, 'f', 2, 64), strconv.FormatFloat(seconds, 'f', 2, 64)
	graph := "[0:v]setpts=N/FRAME_RATE/TB,format=yuv420p10le[d];" +
		"[1:v]" + withCrop(crop, "setpts=N/FRAME_RATE/TB,format=yuv420p10le") + "[r];" +
		"[d][r]libvmaf=model=version=vmaf_v0.6.1:feature=name=psnr|name=float_ssim:" +
		"n_threads=4:log_fmt=json:log_path=" + log.Name()
	if _, err := run(ctx, measureTimeout, "ffmpeg", "-hide_banner", "-nostats",
		"-v", "error", "-ss", start, "-t", length, "-i", encoded,
		"-ss", start, "-t", length, "-i", raw, "-lavfi", graph,
		"-fps_mode", "passthrough", "-f", "null", "-"); err != nil {
		return scores{}, fmt.Errorf("measure picture: %w", err)
	}
	return readScores(log.Name())
}

// readScores reads the pooled scores of a libvmaf JSON log.
func readScores(path string) (scores, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return scores{}, err
	}
	var log struct {
		Pooled map[string]struct {
			Mean float64 `json:"mean"`
			Min  float64 `json:"min"`
		} `json:"pooled_metrics"`
	}
	if err := json.Unmarshal(data, &log); err != nil {
		return scores{}, fmt.Errorf("read the picture scores: %w", err)
	}
	vmaf, ok := log.Pooled["vmaf"]
	if !ok {
		return scores{}, fmt.Errorf("read the picture scores: no VMAF in the log")
	}
	return scores{vmaf: vmaf.Mean, vmafMin: vmaf.Min, psnr: log.Pooled["psnr_y"].Mean,
		ssim: log.Pooled["float_ssim"].Mean}, nil
}

// saveThumbs writes a picture for the worstThumbs sections with the lowest
// VMAF: the raw frame and the encode's side by side, from the middle of
// the section. The pictures of an earlier check are replaced.
func saveThumbs(ctx context.Context, raw, encoded, dir string, crop Crop, quality *Quality) error {
	folder := filepath.Join(dir, QualityThumbs)
	if err := os.RemoveAll(folder); err != nil {
		return err
	}
	worst := make([]int, len(quality.Sections))
	for i := range worst {
		worst[i] = i
	}
	sort.SliceStable(worst, func(a, b int) bool {
		return quality.Sections[worst[a]].VMAF < quality.Sections[worst[b]].VMAF
	})
	if len(worst) > worstThumbs {
		worst = worst[:worstThumbs]
	}
	if len(worst) == 0 {
		return nil
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return err
	}
	for _, index := range worst {
		section := &quality.Sections[index]
		name := fmt.Sprintf("section-%d.jpg", int(section.At))
		at := strconv.FormatFloat(section.At+section.Seconds/2, 'f', 2, 64)
		graph := fmt.Sprintf("[0:v]%sscale=%d:-2[a];[1:v]scale=%d:-2[b];[a][b]hstack",
			cropPrefix(crop), thumbWidth, thumbWidth)
		if _, err := run(ctx, measureTimeout, "ffmpeg", "-hide_banner", "-v", "error",
			"-ss", at, "-i", raw, "-ss", at, "-i", encoded, "-filter_complex", graph,
			"-frames:v", "1", "-q:v", "4", "-y", filepath.Join(folder, name)); err != nil {
			return fmt.Errorf("picture of a section: %w", err)
		}
		section.Thumb = name
	}
	return nil
}

// packet is one packet of a file: its stream, time and size.
type packet struct {
	stream int
	at     float64
	size   int64
}

// mediaSize is a file's size by stream and the video's bitrate over the
// film, both from the container's packets (not guessed from the codec).
func mediaSize(ctx context.Context, path string) (MediaSize, error) {
	info, err := os.Stat(path)
	if err != nil {
		return MediaSize{}, err
	}
	streams, err := streamList(ctx, path)
	if err != nil {
		return MediaSize{}, err
	}
	out, err := run(ctx, measureTimeout, "ffprobe", "-v", "error", "-show_entries",
		"packet=stream_index,pts_time,size", "-of", "csv=p=0", path)
	if err != nil {
		return MediaSize{}, fmt.Errorf("read the packets: %w", err)
	}
	packets := parsePackets(string(out))
	size := MediaSize{Bytes: info.Size(), Streams: streams}
	video := -1
	for i := range size.Streams {
		for _, p := range packets {
			if p.stream == size.Streams[i].Index {
				size.Streams[i].Bytes += p.size
			}
		}
		if video < 0 && size.Streams[i].Type == "video" {
			video = size.Streams[i].Index
		}
	}
	size.Bitrate = bucketBitrate(packets, video, BucketSeconds)
	return size, nil
}

// streamList is a file's streams, without their sizes.
func streamList(ctx context.Context, path string) ([]StreamSize, error) {
	out, err := run(ctx, measureTimeout, "ffprobe", "-v", "error", "-show_entries",
		"stream=index,codec_type,codec_name:stream_tags=language", "-of", "json", path)
	if err != nil {
		return nil, fmt.Errorf("read the streams: %w", err)
	}
	var list struct {
		Streams []struct {
			Index int               `json:"index"`
			Type  string            `json:"codec_type"`
			Codec string            `json:"codec_name"`
			Tags  map[string]string `json:"tags"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, fmt.Errorf("read the streams: %w", err)
	}
	streams := make([]StreamSize, 0, len(list.Streams))
	for _, s := range list.Streams {
		streams = append(streams, StreamSize{Index: s.Index, Type: s.Type,
			Codec: s.Codec, Language: s.Tags["language"]})
	}
	return streams, nil
}

// parsePackets reads ffprobe's "stream_index,pts_time,size" lines; lines
// that are not packets (no time stamp: "N/A") count their size at time 0.
func parsePackets(text string) []packet {
	var packets []packet
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Split(strings.TrimSpace(line), ",")
		if len(fields) < 3 {
			continue
		}
		stream, err1 := strconv.Atoi(fields[0])
		size, err2 := strconv.ParseInt(fields[2], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		at, err := strconv.ParseFloat(fields[1], 64)
		if err != nil || math.IsNaN(at) || at < 0 {
			at = 0
		}
		packets = append(packets, packet{stream: stream, at: at, size: size})
	}
	return packets
}

// bucketBitrate is the kilobits a second of a stream in each bucket
// seconds of the film; the last bucket is as long as the film's rest.
func bucketBitrate(packets []packet, stream int, bucket float64) []float64 {
	var bytes []int64
	last := 0.0
	for _, p := range packets {
		if p.stream != stream {
			continue
		}
		index := int(p.at / bucket)
		for len(bytes) <= index {
			bytes = append(bytes, 0)
		}
		bytes[index] += p.size
		last = math.Max(last, p.at)
	}
	rates := make([]float64, len(bytes))
	for i, n := range bytes {
		length := bucket
		if i == len(bytes)-1 && last-float64(i)*bucket > 0 {
			length = math.Max(last-float64(i)*bucket, 1)
		}
		rates[i] = float64(n) * 8 / 1000 / length
	}
	return rates
}
