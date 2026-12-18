package rescue

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Phase names a step of the recovery.
type Phase string

// The steps, in the order Run takes them.
const (
	PhaseKey     Phase = "key"
	PhaseImage   Phase = "image"
	PhaseExtract Phase = "extract"
	PhaseLocate  Phase = "locate"
	PhaseRip     Phase = "rip"
	PhaseJoin    Phase = "join"
	PhaseReport  Phase = "report"
)

// ErrNoDamage means the film stream has no damaged stretch: a normal rip
// of the disc image's files has nothing to recover.
var ErrNoDamage = errors.New("the film stream has no damaged stretch")

// DefaultMinSegment is the smallest clean stretch worth ripping: 8 MiB,
// about a second and a half of a Blu-ray film. On a real disc the damage
// comes as patches of zero units with short readable islands between; the
// islands are dropped and the patch counts as one gap.
const DefaultMinSegment = 8 << 20

// Plan says what to recover and where to work.
type Plan struct {
	// Device is the optical drive, such as /dev/sr0.
	Device string `json:"device"`
	// Dir is the work folder; the image, the extracted files, the
	// segments and their rips stay in it until the user deletes them.
	Dir string `json:"dir"`
	// Title is the MakeMKV title of the film.
	Title int `json:"title"`
	// Playlist is the title's playlist file, such as 00800.mpls. A film
	// that plays several clips is recovered clip by clip; without it the
	// biggest stream file is taken to be the film.
	Playlist string `json:"playlist,omitempty"`
	// Output is the joined film's file.
	Output string `json:"output"`
	// MinSegment is the smallest clean stretch worth ripping, in bytes
	// (0: every stretch; the app uses DefaultMinSegment).
	MinSegment int64 `json:"min_segment"`
	// RetrySeconds is how long the bad areas are retried after the first
	// pass (0: not at all; the app allows two hours).
	RetrySeconds int `json:"retry_seconds"`
	// Progress is the file the running recovery writes its Progress to,
	// and Adaptive runs it at idle priority.
	Progress string `json:"progress"`
	Adaptive bool   `json:"adaptive"`
}

// Progress is reported as the recovery goes on.
type Progress struct {
	Phase Phase `json:"phase"`
	// Fraction is how far the phase is, 0 to 1.
	Fraction float64 `json:"fraction"`
	// Disc is the image's numbers while it is being read.
	Disc *MapStats `json:"disc,omitempty"`
}

// Result is what a recovery found and made.
type Result struct {
	// Disc is what the image holds.
	Disc MapStats `json:"disc"`
	// Streams are the stream files the film is in (one, or one per clip
	// of its playlist), each with its bad stretches and the clean
	// stretches cut from it; Failed lists those MakeMKV could not rip.
	Streams []Stream  `json:"streams"`
	Failed  []Segment `json:"failed"`
	// Gaps is the film lost, on the disc's timeline.
	Gaps GapReport `json:"gaps"`
	// Passes and Samples tell how reading the disc went: how long each
	// pass took, and how much was read as time went on.
	Passes  []Pass   `json:"passes"`
	Samples []Sample `json:"samples"`
	// Dropped lists tracks some segments have and others lack; they are
	// not in the joined film.
	Dropped []string `json:"dropped"`
	// Warnings are problems that did not stop the recovery.
	Warnings []string `json:"warnings"`
	// Joined is the finished film.
	Joined string `json:"joined"`
}

// job is one run of Run: the steps share what it knows so far.
type job struct {
	plan   Plan
	runner Runner
	report func(Progress)
	result Result
	ripped []ripped
	// started is when Run began; points are each clip's entry points, by
	// clip name, and playlist the title's playlist when the film plays
	// several clips (nil otherwise).
	started  time.Time
	points   map[string]EntryPoints
	playlist []byte
}

func (j *job) image() string   { return filepath.Join(j.plan.Dir, "disc.iso") }
func (j *job) mapPath() string { return filepath.Join(j.plan.Dir, "disc.map") }
func (j *job) backup() string  { return filepath.Join(j.plan.Dir, "backup") }

func (j *job) progress(phase Phase, fraction float64, disc *MapStats) {
	if j.report != nil {
		j.report(Progress{Phase: phase, Fraction: fraction, Disc: disc})
	}
}

// Run recovers the film: it images the disc, finds the damaged stretches
// of the film stream, rips each clean stretch and joins them into
// plan.Output. It resumes from what plan.Dir already holds. report may be
// nil.
func Run(ctx context.Context, plan Plan, runner Runner, report func(Progress)) (*Result, error) {
	j := &job{plan: plan, runner: runner, report: report, started: time.Now()}
	if err := os.MkdirAll(plan.Dir, 0o755); err != nil {
		return nil, fmt.Errorf("recover: %w", err)
	}
	steps := []struct {
		phase Phase
		run   func(context.Context) error
	}{
		{PhaseKey, j.captureKey},
		{PhaseImage, j.readDisc},
		{PhaseExtract, j.extract},
		{PhaseLocate, j.locate},
		{PhaseRip, j.ripSegments},
		{PhaseJoin, j.join},
		{PhaseReport, j.annotate},
	}
	for _, step := range steps {
		j.progress(step.phase, 0, nil)
		if err := step.run(ctx); err != nil {
			return nil, err
		}
		j.progress(step.phase, 1, nil)
	}
	return &j.result, nil
}

// Stream is one stream file of the film and what was found in it.
type Stream struct {
	// Clip is the stream's clip name, such as 00800, File its path.
	Clip string `json:"clip"`
	File string `json:"file"`
	// Damage is the stream's bad stretches, Parts the clean stretches
	// cut from it.
	Damage []Range `json:"damage"`
	Parts  Parts   `json:"parts"`
	// Shift is added to a time on the clip's clock to place it on the
	// disc's timeline (0 for a film of one clip; see Offsets), In is where
	// the film starts in the clip (0: at its start) and Item the clip's
	// play item number in the film's playlist.
	Shift float64 `json:"shift"`
	In    float64 `json:"in"`
	Item  int     `json:"item"`
}

// locate finds the film's streams (the biggest stream file, or each clip of
// the title's playlist) and cuts them at their damaged stretches. A clip
// with no damage is one clean stretch, the file itself.
func (j *job) locate(context.Context) error {
	streams, err := j.filmStreams()
	if err != nil {
		return err
	}
	damaged := false
	for i := range streams {
		stream := &streams[i]
		if stream.Damage, err = FindDamage(stream.File); err != nil {
			return err
		}
		damaged = damaged || len(stream.Damage) > 0
	}
	if !damaged {
		return fmt.Errorf("recover %s: %w", streams[0].File, ErrNoDamage)
	}
	for i := range streams {
		if err := j.cut(&streams[i], len(streams) > 1); err != nil {
			return err
		}
	}
	j.result.Streams = streams
	return nil
}

// cut splits a stream at its damage into segments folder (one folder per
// clip when the film has several).
func (j *job) cut(stream *Stream, perClip bool) error {
	dir := filepath.Join(j.plan.Dir, "segments")
	if perClip {
		dir = filepath.Join(dir, stream.Clip)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("recover: %w", err)
	}
	if len(stream.Damage) == 0 {
		info, err := os.Stat(stream.File)
		if err != nil {
			return fmt.Errorf("recover: %w", err)
		}
		// A clean clip is ripped as it is: no copy of the stream.
		stream.Parts = Parts{Segments: []Segment{{Path: stream.File,
			Range: Range{Start: 0, End: info.Size()}}}}
	} else {
		parts, err := Split(stream.File, stream.Damage, dir, j.plan.MinSegment)
		if err != nil {
			return err
		}
		stream.Parts = parts
	}
	for i := range stream.Parts.Segments {
		stream.Parts.Segments[i].Clip = stream.Clip
	}
	return nil
}

// filmStreams lists the stream files of the film: the clips of the
// title's playlist when it plays several different ones, else the biggest
// stream file of the disc.
func (j *job) filmStreams() ([]Stream, error) {
	if items, data := j.playItems(); len(items) > 1 {
		j.playlist = data
		offsets := Offsets(items)
		streams := make([]Stream, len(items))
		for i, item := range items {
			file := filepath.Join(j.backup(), "BDMV", "STREAM", item.Clip+".m2ts")
			if _, err := os.Stat(file); err != nil {
				return nil, fmt.Errorf("find the film stream: %w", err)
			}
			streams[i] = Stream{Clip: item.Clip, File: file, Item: i,
				In: item.In, Shift: offsets[i] - item.In}
		}
		return streams, nil
	}
	film, err := biggestStream(filepath.Join(j.backup(), "BDMV", "STREAM"))
	if err != nil {
		return nil, err
	}
	return []Stream{{Clip: clipName(film), File: film}}, nil
}

// playItems reads the title's playlist (Plan.Playlist) and returns its
// play items (and its bytes) when each plays a different clip, which is
// what recovering clip by clip needs. Anything else gives nil, with a
// warning when the playlist was there but unusable.
func (j *job) playItems() ([]PlayItem, []byte) {
	if j.plan.Playlist == "" {
		return nil, nil
	}
	data, err := os.ReadFile(filepath.Join(j.backup(), "BDMV", "PLAYLIST", j.plan.Playlist))
	var items []PlayItem
	if err == nil {
		items, err = ParsePlayItems(data)
	}
	if err == nil && !distinctClips(items) {
		err = fmt.Errorf("it plays a clip more than once")
	}
	if err != nil {
		j.result.Warnings = append(j.result.Warnings, fmt.Sprintf(
			"playlist %s was not used, the biggest stream is recovered: %v", j.plan.Playlist, err))
		return nil, nil
	}
	return items, data
}

// distinctClips reports that no clip is played twice.
func distinctClips(items []PlayItem) bool {
	seen := map[string]bool{}
	for _, item := range items {
		if seen[item.Clip] {
			return false
		}
		seen[item.Clip] = true
	}
	return true
}

// clipName is a stream file's clip name: 00800 for 00800.m2ts.
func clipName(file string) string {
	return strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
}

// biggestStream returns the largest m2ts file of dir.
func biggestStream(dir string) (string, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.m2ts"))
	if err != nil {
		return "", fmt.Errorf("find the film stream: %w", err)
	}
	var biggest string
	var size int64
	for _, file := range files {
		info, err := os.Stat(file)
		if err != nil {
			return "", fmt.Errorf("find the film stream: %w", err)
		}
		if info.Size() > size {
			biggest, size = file, info.Size()
		}
	}
	if biggest == "" {
		return "", fmt.Errorf("find the film stream: no m2ts files in %s", dir)
	}
	return biggest, nil
}
