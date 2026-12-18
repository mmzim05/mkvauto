package rescue

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// tailSeconds is how much of a segment's end is read to find where its
// picture ends.
const tailSeconds = 30

// stream is one track of a ripped segment.
type stream struct {
	Index    int
	Type     string
	Codec    string
	Language string
}

// clip is a ripped segment as the join needs to know it.
type clip struct {
	ripped
	streams []stream
	// length is where the picture ends, which is not the container's
	// duration: a caption can outlast the picture. keyframe is where the
	// first keyframe is (frames before it cannot be decoded and are cut).
	length   float64
	keyframe float64
	// start is where the first keyframe is on the disc's timeline.
	start float64
}

// join remuxes the ripped segments to one track layout, each cut at its
// first keyframe, joins them and measures the gaps between them.
func (j *job) join(ctx context.Context) error {
	if err := j.entryPoints(); err != nil {
		return err
	}
	clips := make([]clip, len(j.ripped))
	layouts := make([][]stream, len(j.ripped))
	for i, rip := range j.ripped {
		c, err := j.probe(ctx, rip)
		if err != nil {
			return err
		}
		clips[i], layouts[i] = c, c.streams
	}
	keep := commonLayout(layouts)
	j.result.Dropped = droppedTracks(layouts)
	dir := filepath.Join(j.plan.Dir, "join")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("join: %w", err)
	}
	var list strings.Builder
	spans := make([]Span, len(clips))
	for i, c := range clips {
		part := filepath.Join(dir, fmt.Sprintf("%02d.mkv", i+1))
		if err := j.remux(ctx, c, keep[i], part); err != nil {
			return err
		}
		// The duration keeps a caption that outlasts the picture from
		// opening a hole at the join.
		fmt.Fprintf(&list, "file '%s'\nduration %.6f\n", part, c.length-c.keyframe)
		spans[i] = Span{Start: c.start, End: c.start + c.length - c.keyframe,
			Item: j.stream(c.ripped.Segment.Clip).Item}
	}
	listPath := filepath.Join(dir, "list.txt")
	if err := os.WriteFile(listPath, []byte(list.String()), 0o644); err != nil {
		return fmt.Errorf("join: %w", err)
	}
	if _, err := j.runner.Run(ctx, "ffmpeg", "-y", "-v", "error", "-f", "concat",
		"-safe", "0", "-i", listPath, "-map", "0", "-c", "copy", j.plan.Output); err != nil {
		return fmt.Errorf("join the segments: %w", err)
	}
	j.result.Gaps = Gaps(spans)
	j.result.Joined = j.plan.Output
	return nil
}

// entryPoints reads each clip's entry point map from the clip info file
// beside its stream file; the stream itself is encrypted.
func (j *job) entryPoints() error {
	j.points = map[string]EntryPoints{}
	for _, stream := range j.result.Streams {
		path := filepath.Join(j.backup(), "BDMV", "CLIPINF", stream.Clip+".clpi")
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("join: %w", err)
		}
		points, err := ParseEntryPoints(data)
		if err != nil {
			return fmt.Errorf("join: %s: %w", path, err)
		}
		j.points[stream.Clip] = points
	}
	return nil
}

// probe reads a ripped segment's tracks, length and first keyframe, and
// dates its first keyframe on the disc's timeline.
func (j *job) probe(ctx context.Context, rip ripped) (clip, error) {
	c := clip{ripped: rip}
	out, err := j.runner.Run(ctx, "ffprobe", "-v", "error", "-show_entries",
		"format=duration:stream=index,codec_name,codec_type:stream_tags=language",
		"-of", "json", rip.MKV)
	if err != nil {
		return c, fmt.Errorf("probe %s: %w", rip.MKV, err)
	}
	if err := c.readLayout(out); err != nil {
		return c, fmt.Errorf("probe %s: %w", rip.MKV, err)
	}
	out, err = j.runner.Run(ctx, "ffprobe", "-v", "error", "-select_streams",
		"v:0", "-read_intervals", "%+#60", "-show_entries", "packet=pts_time,flags",
		"-of", "csv=p=0", rip.MKV)
	if err != nil {
		return c, fmt.Errorf("probe %s: %w", rip.MKV, err)
	}
	if c.keyframe, err = firstKeyframe(out); err != nil {
		return c, fmt.Errorf("probe %s: %w", rip.MKV, err)
	}
	if err := j.readPictureEnd(ctx, &c); err != nil {
		return c, fmt.Errorf("probe %s: %w", rip.MKV, err)
	}
	stream := j.stream(rip.Segment.Clip)
	start, found := j.points[stream.Clip].TimeAt(rip.Segment.Range.Start)
	if !found {
		return c, fmt.Errorf("probe %s: no entry point after byte %d",
			rip.MKV, rip.Segment.Range.Start)
	}
	// The film starts at the play item's in time, which may be later than
	// the clip's first entry point.
	c.start = max(start, stream.In) + stream.Shift
	return c, nil
}

// readPictureEnd sets the clip's length to where its last picture ends,
// read from the last seconds of the file (c.length holds the container's
// duration until then).
func (j *job) readPictureEnd(ctx context.Context, c *clip) error {
	from := max(c.length-tailSeconds, 0)
	out, err := j.runner.Run(ctx, "ffprobe", "-v", "error", "-select_streams",
		"v:0", "-read_intervals", strconv.FormatFloat(from, 'f', 3, 64)+"%",
		"-show_entries", "packet=pts_time,duration_time", "-of", "csv=p=0", c.MKV)
	if err != nil {
		return err
	}
	end := 0.0
	for _, line := range strings.Split(string(out), "\n") {
		time, length, _ := strings.Cut(strings.TrimSpace(line), ",")
		start, err := strconv.ParseFloat(time, 64)
		if err != nil {
			continue // not a packet line
		}
		span, _ := strconv.ParseFloat(length, 64) // "N/A" counts as 0
		end = max(end, start+span)
	}
	if end == 0 {
		return fmt.Errorf("no picture in the last %v s", tailSeconds)
	}
	c.length = end
	return nil
}

// readLayout reads ffprobe's JSON for tracks and length.
func (c *clip) readLayout(data []byte) error {
	var probed struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			Index     int               `json:"index"`
			CodecName string            `json:"codec_name"`
			CodecType string            `json:"codec_type"`
			Tags      map[string]string `json:"tags"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(data, &probed); err != nil {
		return err
	}
	length, err := strconv.ParseFloat(probed.Format.Duration, 64)
	if err != nil {
		return fmt.Errorf("length: %w", err)
	}
	c.length = length
	for _, s := range probed.Streams {
		c.streams = append(c.streams, stream{Index: s.Index, Type: s.CodecType,
			Codec: s.CodecName, Language: s.Tags["language"]})
	}
	return nil
}

// firstKeyframe returns the time of the first keyframe in ffprobe's
// "pts_time,flags" lines.
func firstKeyframe(packets []byte) (float64, error) {
	for _, line := range strings.Split(string(packets), "\n") {
		time, flags, found := strings.Cut(strings.TrimSpace(line), ",")
		if found && strings.Contains(flags, "K") {
			return strconv.ParseFloat(time, 64)
		}
	}
	return 0, fmt.Errorf("no keyframe in the first packets")
}

// remux copies the kept tracks of a clip from its first keyframe on.
func (j *job) remux(ctx context.Context, c clip, keep []int, dest string) error {
	args := []string{"-y", "-v", "error", "-ss", strconv.FormatFloat(c.keyframe, 'f', 6, 64),
		"-i", c.MKV}
	for _, index := range keep {
		args = append(args, "-map", "0:"+strconv.Itoa(index))
	}
	args = append(args, "-c", "copy", dest)
	if _, err := j.runner.Run(ctx, "ffmpeg", args...); err != nil {
		return fmt.Errorf("remux %s: %w", c.MKV, err)
	}
	return nil
}

// commonLayout returns, for each segment, the stream indexes to keep so
// every segment has the same tracks in the same order. A track stays when
// each segment has one of the same kind, codec and language (the nth such
// track in each); the first segment sets the order.
func commonLayout(layouts [][]stream) [][]int {
	keyed := make([]map[string]int, len(layouts))
	for i, layout := range layouts {
		keyed[i] = keyedStreams(layout)
	}
	keep := make([][]int, len(layouts))
	for _, s := range layouts[0] {
		key := streamKey(s, layouts[0])
		if !inAll(keyed, key) {
			continue
		}
		for i := range layouts {
			keep[i] = append(keep[i], keyed[i][key])
		}
	}
	return keep
}

// keyedStreams maps each track's key to its index.
func keyedStreams(layout []stream) map[string]int {
	keyed := make(map[string]int, len(layout))
	for _, s := range layout {
		keyed[streamKey(s, layout)] = s.Index
	}
	return keyed
}

// streamKey names a track by kind, codec, language and which of those it
// is in its layout.
func streamKey(s stream, layout []stream) string {
	nth := 0
	for _, other := range layout {
		if other.Index == s.Index {
			break
		}
		if other.Type == s.Type && other.Codec == s.Codec && other.Language == s.Language {
			nth++
		}
	}
	return fmt.Sprintf("%s/%s/%s/%d", s.Type, s.Codec, s.Language, nth)
}

func inAll(keyed []map[string]int, key string) bool {
	for _, tracks := range keyed {
		if _, found := tracks[key]; !found {
			return false
		}
	}
	return true
}

// droppedTracks names the tracks some segments have and others lack.
func droppedTracks(layouts [][]stream) []string {
	count := map[string]int{}
	var order []string
	label := map[string]string{}
	for _, layout := range layouts {
		for _, s := range layout {
			key := streamKey(s, layout)
			if count[key] == 0 {
				order = append(order, key)
				label[key] = strings.TrimSpace(fmt.Sprintf("%s %s %s", s.Type, s.Codec, s.Language))
			}
			count[key]++
		}
	}
	var dropped []string
	for _, key := range order {
		if count[key] < len(layouts) {
			dropped = append(dropped, fmt.Sprintf("%s: in %d of %d segments",
				label[key], count[key], len(layouts)))
		}
	}
	return dropped
}
