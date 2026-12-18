package encode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/detach"
	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/logs"
	"github.com/mmzim/mkvauto/internal/proc"
)

type HandBrake struct {
	// settings is read once per encode, so a setting changed meanwhile
	// applies to the next one.
	settings *config.Store
	// Jobs records the running encode, so that a later session can follow
	// it.
	Jobs *detach.Registry
	// Step, when set, hears the steps after HandBrake ends (GrainStep)
	// and how much of each is done (0 to 1), for the movie's card.
	Step     func(itemID, text string, done float64)
	job      *runJob
	paused   bool
	pauseMu  sync.Mutex
	detached atomic.Bool
}

// GrainStep is the step that writes the grain table into a finished
// encode; the card shows it as a tab of its own.
const GrainStep = "Adding grain"

// NewHandBrake is a HandBrake wrapper set up from the config.
func NewHandBrake(cfg *config.Config) *HandBrake {
	return NewLiveHandBrake(config.NewStore(cfg))
}

// NewLiveHandBrake is a HandBrake wrapper that follows the settings in
// store: each encode uses the snapshot current when it starts.
func NewLiveHandBrake(store *config.Store) *HandBrake {
	return &HandBrake{settings: store}
}

// Encode encodes item. HandBrake writes a hidden partial file that becomes
// item.DestPath only once the whole encode (and its grain table) is done,
// so a stopped, failed or killed encode never looks finished. HandBrake
// runs in a session of its own (see run.go): an update restart leaves it
// encoding, and the next start follows it with Adopt.
func (hb *HandBrake) Encode(ctx context.Context, item *QueueItem,
	progressCh chan<- float64, logCh chan<- logs.Entry) error {
	partial := PartialPath(item.DestPath)
	textFiles, err := writeTextSubtitles(item, partial)
	if err != nil {
		return errors.Join(err, removeFiles(textFiles...))
	}
	encoding := *item
	encoding.DestPath = partial
	name, args := hb.command(&encoding, textFiles)
	job, err := hb.start(item.ID, partial, textFiles, name, args)
	if err != nil {
		return errors.Join(err, removeFiles(textFiles...), removeIfExists(partial))
	}
	return hb.follow(ctx, item, job, 0, progressCh, logCh)
}

// Adopt follows the encode of item that an earlier session started and
// left running (or that finished meanwhile), then finishes it like
// Encode. ErrNotRunning means there is none.
func (hb *HandBrake) Adopt(ctx context.Context, item *QueueItem,
	progressCh chan<- float64, logCh chan<- logs.Entry) error {
	job, ok := readJob(hb.Jobs, item.ID)
	if !ok || !job.adoptable() {
		return ErrNotRunning
	}
	job.adopted = true
	hb.pauseMu.Lock()
	hb.job, hb.paused = job, false
	hb.pauseMu.Unlock()
	// It may have been paused when the old session left.
	if err := job.signal(syscall.SIGCONT); err != nil && job.alive() {
		return err
	}
	if logCh != nil {
		logCh <- logs.Infof("", "Following the encode the previous session left running")
	}
	// Only the end of its log: the rest was shown by the session before.
	var from int64
	if info, err := os.Stat(job.Log); err == nil && info.Size() > adoptLogTail {
		from = info.Size() - adoptLogTail
	}
	return hb.follow(ctx, item, job, from, progressCh, logCh)
}

// follow reads HandBrake's log until it exits, then keeps the encode.
// When ctx ends first, HandBrake is killed, unless the session detached
// to restart for an update: then it keeps encoding and ErrDetached says
// so.
func (hb *HandBrake) follow(ctx context.Context, item *QueueItem, job *runJob,
	from int64, progressCh chan<- float64, logCh chan<- logs.Entry) (err error) {
	defer func() {
		if errors.Is(err, ErrDetached) {
			return // it goes on encoding; the next session finishes it
		}
		err = errors.Join(err, hb.forget(job, err != nil))
	}()

	stopReading := readLog(ctx, "encode:"+item.ID, job.Log, from, progressCh, logCh)
	select {
	case <-job.exited:
	case <-ctx.Done():
		if hb.detached.Load() {
			stopReading()
			return ErrDetached
		}
		job.signal(syscall.SIGKILL)
		<-job.exited
	}
	stopReading()
	if err := job.result(); err != nil {
		return err
	}
	return hb.keepEncode(ctx, item, job.Partial, progressCh, logCh)
}

// readLog shows HandBrake's log from offset from on, as progress and log
// lines, until the function it returns is called.
func readLog(ctx context.Context, source, path string, from int64,
	progressCh chan<- float64, logCh chan<- logs.Entry) (stop func()) {
	lines := make(chan string, 64)
	tailDone := make(chan struct{})
	stopTail := make(chan struct{})
	go func() {
		defer close(tailDone)
		detach.Tail(path, from, lines, stopTail)
	}()
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		for line := range lines {
			handleLine(ctx, source, line, progressCh, logCh)
		}
	}()
	return func() {
		close(stopTail)
		<-tailDone
		close(lines)
		<-readDone
	}
}

// forget drops the finished encode's records: its entry in the job
// registry, log, exit code and text subtitle files, and its partial output
// when it failed.
func (hb *HandBrake) forget(job *runJob, failed bool) error {
	hb.pauseMu.Lock()
	hb.job = nil
	hb.pauseMu.Unlock()
	cleanup := []string{job.Log, job.Exit}
	if failed {
		cleanup = append(cleanup, job.Partial)
	}
	var unrecord error
	if hb.Jobs != nil {
		unrecord = hb.Jobs.Remove(JobKind, job.ItemID)
	}
	return errors.Join(unrecord, removeFiles(append(cleanup, job.TextFiles...)...))
}

// keepEncode finishes a successful encode: the film's grain table is
// written into it (profile.MatchGrain) and it takes its final name. Without
// the table the encode still carries the encoder's own grain, so a failure
// is reported but does not fail hours of encoding.
func (hb *HandBrake) keepEncode(ctx context.Context, item *QueueItem,
	partial string, progressCh chan<- float64, logCh chan<- logs.Entry) error {
	if item.Settings != nil && item.Settings.GrainTable != "" {
		note := func(line string) {
			if logCh != nil {
				logCh <- logs.Infof("encode:"+item.ID, "%s", line)
			}
		}
		note("Writing the film's grain table into the encode (grav1synth)")
		progress := func(done float64) {
			if hb.Step != nil {
				hb.Step(item.ID, GrainStep, done)
			}
		}
		progress(0)
		if err := item.Settings.ApplyGrainTable(ctx, partial, progress); err != nil {
			note(fmt.Sprintf("Grain table not written, the encoder's own grain stays: %v", err))
		}
	}
	if err := os.Rename(partial, item.DestPath); err != nil {
		return fmt.Errorf("keep the encode: %w", err)
	}
	select {
	case progressCh <- 100.0:
	default:
	}
	return nil
}

// progressPattern finds HandBrake's progress lines.
var progressPattern = regexp.MustCompile(`(?:Encoding:|Progress:).*?(\d+\.\d+)\s*%`)

// handleLine passes one line of HandBrake's output on: progress lines as
// progress, the others to the log.
func handleLine(ctx context.Context, source, line string, progressCh chan<- float64,
	logCh chan<- logs.Entry) {
	if matches := progressPattern.FindStringSubmatch(line); len(matches) > 1 {
		if percentage, err := strconv.ParseFloat(matches[1], 64); err == nil {
			select {
			case progressCh <- percentage:
			case <-ctx.Done():
			default:
			}
		}
		return
	}
	if logCh == nil {
		return
	}
	select {
	case logCh <- logs.Infof(source, "%s", line):
	case <-ctx.Done():
	default:
	}
}

// writeTextSubtitles writes the settings' text subtitles beside the
// partial encode for HandBrake to add, named so that PartialPattern finds
// any a killed process leaves behind.
func writeTextSubtitles(item *QueueItem, partial string) ([]string, error) {
	if item.Settings == nil {
		return nil, nil
	}
	var files []string
	for index, text := range item.Settings.TextSubtitles {
		if text.SRT == "" {
			// Settings from before SRT carry ASS text only: keep the
			// picture tracks instead.
			return nil, nil
		}
		file := fmt.Sprintf("%s.sub%d.srt", partial, index+1)
		if err := os.WriteFile(file, []byte(text.SRT), 0o644); err != nil {
			return files, fmt.Errorf("write text subtitles: %w", err)
		}
		files = append(files, file)
	}
	return files, nil
}

// PartialPattern matches partial encodes (and their grain table temp
// files) that a killed process left behind (filepath.Match).
const PartialPattern = ".*.encoding.*"

// PartialPath is where an encode to dest is written until it is done: a
// hidden file beside it ("<dir>/.<name>.encoding.mkv"), which Jellyfin and
// the library listing skip.
func PartialPath(dest string) string {
	ext := filepath.Ext(dest)
	return filepath.Join(filepath.Dir(dest),
		"."+strings.TrimSuffix(filepath.Base(dest), ext)+".encoding"+ext)
}

// removeFiles removes paths that exist.
func removeFiles(paths ...string) error {
	var errs []error
	for _, path := range paths {
		errs = append(errs, removeIfExists(path))
	}
	return errors.Join(errs...)
}

func removeIfExists(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// command returns the program and arguments to run: HandBrakeCLI under
// this worker's core limit (handbrake.threads) and adaptive priority
// (handbrake.adaptive); see proc.Wrap.
func (hb *HandBrake) command(item *QueueItem, textFiles []string) (string, []string) {
	cfg := hb.settings.Get()
	return proc.Wrap(cfg.HandBrake.Limits(), cfg.HandBrake.BinaryPath,
		hb.buildArgs(cfg, item, textFiles))
}

// buildArgs constructs HandBrake command-line arguments.
// If item.PresetFile is set (user picked a preset at rip time), it is used directly.
// Otherwise the disc-type profile from config is used as before.
// textFiles hold the settings' text subtitles (writeTextSubtitles).
func (hb *HandBrake) buildArgs(cfg *config.Config, item *QueueItem, textFiles []string) []string {
	args := []string{
		"-i", item.SourcePath,
		"-o", item.DestPath,
	}

	if item.Settings != nil {
		profile := profileFor(cfg, item.DiscType)
		args = append(args, item.Settings.Args(profile.AudioLanguages,
			profile.SubtitleLanguages, textFiles)...)
	} else if item.PresetFile != "" {
		presetPath := item.PresetFile
		if cfg.HandBrake.PresetsDir != "" {
			presetPath = cfg.HandBrake.PresetsDir + "/" + item.PresetFile
		}
		args = append(args, "--preset-import-file", presetPath)
	} else {
		profile := profileFor(cfg, item.DiscType)

		if profile.PresetFile != "" {
			presetPath := profile.PresetFile
			if cfg.HandBrake.PresetsDir != "" {
				presetPath = cfg.HandBrake.PresetsDir + "/" + profile.PresetFile
			}
			args = append(args, "--preset-import-file", presetPath)
			if profile.PresetName != "" {
				args = append(args, "--preset", profile.PresetName)
			}
		} else if profile.PresetName != "" {
			args = append(args, "-Z", profile.PresetName)
		}

		if len(profile.AudioLanguages) > 0 {
			langs := strings.Join(profile.AudioLanguages, ",")
			args = append(args, "--audio-lang-list", langs)
			args = append(args, "--first-audio")
		}

		if len(profile.SubtitleLanguages) > 0 {
			langs := strings.Join(profile.SubtitleLanguages, ",")
			args = append(args, "--subtitle-lang-list", langs)
		}
	}

	return args
}

// profileFor returns the configured profile for a disc type.
func profileFor(cfg *config.Config, discType disk.DiscType) config.HandBrakeProfile {
	switch discType {
	case disk.DiscTypeBluRay:
		return cfg.HandBrake.BluRay
	case disk.DiscTypeUHD4K:
		return cfg.HandBrake.UHD4K
	default:
		return cfg.HandBrake.DVD
	}
}

// Pause stops the running encode (SIGSTOP to its whole session).
func (hb *HandBrake) Pause() error {
	hb.pauseMu.Lock()
	defer hb.pauseMu.Unlock()
	if hb.job == nil || hb.paused {
		return nil
	}
	hb.paused = true
	return hb.job.signal(syscall.SIGSTOP)
}

// Resume continues a paused encode.
func (hb *HandBrake) Resume() error {
	hb.pauseMu.Lock()
	defer hb.pauseMu.Unlock()
	if hb.job == nil || !hb.paused {
		return nil
	}
	hb.paused = false
	return hb.job.signal(syscall.SIGCONT)
}

// Cancel kills the running encode.
func (hb *HandBrake) Cancel() error {
	hb.pauseMu.Lock()
	defer hb.pauseMu.Unlock()
	if hb.job == nil {
		return nil
	}
	// A paused process only dies once it runs again.
	return errors.Join(hb.job.signal(syscall.SIGKILL),
		hb.job.signal(syscall.SIGCONT))
}

// Detach leaves the running encode going when this session ends (an
// update restart): Encode returns ErrDetached instead of killing it.
func (hb *HandBrake) Detach() {
	hb.detached.Store(true)
}
