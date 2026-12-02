package encode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/creack/pty"
	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/disk"
)

type HandBrake struct {
	config  *config.Config
	cmd     *exec.Cmd
	paused  bool
	pauseMu sync.Mutex
}

func NewHandBrake(cfg *config.Config) *HandBrake {
	return &HandBrake{
		config: cfg,
	}
}

// Encode encodes a video file using HandBrake
func (hb *HandBrake) Encode(ctx context.Context, item *QueueItem, progressCh chan<- float64, logCh chan<- string) (err error) {
	// HandBrake writes a hidden partial file that becomes item.DestPath
	// only once the whole encode (and its grain table) is done, so a
	// stopped, failed or killed encode never looks finished.
	partial := PartialPath(item.DestPath)
	defer func() {
		if err != nil {
			err = errors.Join(err, removeIfExists(partial))
		}
	}()
	textFiles, err := writeTextSubtitles(item, partial)
	defer func() {
		for _, file := range textFiles {
			err = errors.Join(err, removeIfExists(file))
		}
	}()
	if err != nil {
		return err
	}
	encoding := *item
	encoding.DestPath = partial
	name, args := hb.command(&encoding, textFiles)

	hb.pauseMu.Lock()
	hb.cmd = exec.CommandContext(ctx, name, args...)
	// Stop HandBrake when mkvauto dies instead of leaving it encoding.
	hb.cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	hb.pauseMu.Unlock()

	// Start with a PTY to get unbuffered output
	ptmx, err := pty.Start(hb.cmd)
	if err != nil {
		return fmt.Errorf("failed to start HandBrakeCLI with PTY: %w", err)
	}
	defer ptmx.Close()

	// Parse progress from PTY output
	progressRegex := regexp.MustCompile(`(?:Encoding:|Progress:).*?(\d+\.\d+)\s*%`)

	// Read from PTY
	done := make(chan struct{})
	go func() {
		defer close(done)

		buf := make([]byte, 1)
		var currentLine strings.Builder

		for {
			n, err := ptmx.Read(buf)
			if err != nil {
				// Linux reports the end of a PTY as EIO.
				if err != io.EOF && !errors.Is(err, syscall.EIO) {
					if logCh != nil {
						select {
						case logCh <- fmt.Sprintf("[PTY-ERROR] %v", err):
						default:
						}
					}
				}
				return
			}
			if n == 0 {
				continue
			}

			b := buf[0]

			// Check for line delimiters
			if b == '\n' || b == '\r' {
				line := currentLine.String()
				if line != "" {
					// Debug: log if we see "Encoding" anywhere
					if logCh != nil && (strings.Contains(line, "Encoding") || strings.Contains(line, "%")) {
						select {
						case logCh <- fmt.Sprintf("[HB-RAW] %s", line):
						case <-ctx.Done():
							return
						default:
						}
					}

					// Send to log channel (non-progress lines only)
					if logCh != nil && !strings.HasPrefix(line, "Encoding:") && !strings.HasPrefix(line, "Progress:") {
						select {
						case logCh <- line:
						case <-ctx.Done():
							return
						default:
						}
					}

					// Look for progress updates
					matches := progressRegex.FindStringSubmatch(line)
					if len(matches) > 1 {
						if percentage, err := strconv.ParseFloat(matches[1], 64); err == nil {
							if logCh != nil {
								select {
								case logCh <- fmt.Sprintf("[PROGRESS-PARSED] %.2f%%", percentage):
								case <-ctx.Done():
									return
								default:
								}
							}
							select {
							case progressCh <- percentage:
							case <-ctx.Done():
								return
							default:
							}
						}
					}
				}
				currentLine.Reset()
			} else {
				currentLine.WriteByte(b)
			}
		}
	}()

	// Wait for command to complete
	err = hb.cmd.Wait()
	<-done // Wait for reader to finish

	if err != nil {
		return fmt.Errorf("HandBrakeCLI failed: %w", err)
	}

	// A grain table measured from the film replaces the encoder's own
	// grain (profile.MatchGrain). Without it the encode still carries the
	// encoder's grain, so a failure is reported but does not fail hours of
	// encoding.
	if item.Settings != nil && item.Settings.GrainTable != "" {
		note := func(line string) {
			if logCh != nil {
				logCh <- line
			}
		}
		note("Writing the film's grain table into the encode (grav1synth)")
		if err := item.Settings.ApplyGrainTable(ctx, partial); err != nil {
			note(fmt.Sprintf("Grain table not written, the encoder's own grain stays: %v", err))
		}
	}
	if err := os.Rename(partial, item.DestPath); err != nil {
		return fmt.Errorf("keep the encode: %w", err)
	}

	// Send 100% when complete
	select {
	case progressCh <- 100.0:
	case <-ctx.Done():
	default:
	}

	return nil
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
		file := fmt.Sprintf("%s.sub%d.ass", partial, index+1)
		if err := os.WriteFile(file, []byte(text.ASS), 0o644); err != nil {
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

func removeIfExists(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// command returns the program and arguments to run. When handbrake.threads is
// set, HandBrakeCLI is pinned to that many CPU cores with taskset; taskset execs
// HandBrakeCLI in place, so pause/resume signals still reach it.
func (hb *HandBrake) command(item *QueueItem, textFiles []string) (string, []string) {
	args := hb.buildArgs(item, textFiles)
	cores := hb.config.HandBrake.Threads
	if cores <= 0 {
		return hb.config.HandBrake.BinaryPath, args
	}
	if n := runtime.NumCPU(); cores > n {
		cores = n
	}
	cpus := "0"
	if cores > 1 {
		cpus = fmt.Sprintf("0-%d", cores-1)
	}
	return "taskset", append([]string{"-c", cpus, hb.config.HandBrake.BinaryPath}, args...)
}

// buildArgs constructs HandBrake command-line arguments.
// If item.PresetFile is set (user picked a preset at rip time), it is used directly.
// Otherwise the disc-type profile from config is used as before.
// textFiles hold the settings' text subtitles (writeTextSubtitles).
func (hb *HandBrake) buildArgs(item *QueueItem, textFiles []string) []string {
	args := []string{
		"-i", item.SourcePath,
		"-o", item.DestPath,
	}

	if item.Settings != nil {
		profile := hb.profileFor(item.DiscType)
		args = append(args, item.Settings.Args(profile.AudioLanguages,
			profile.SubtitleLanguages, textFiles)...)
	} else if item.PresetFile != "" {
		presetPath := item.PresetFile
		if hb.config.HandBrake.PresetsDir != "" {
			presetPath = hb.config.HandBrake.PresetsDir + "/" + item.PresetFile
		}
		args = append(args, "--preset-import-file", presetPath)
	} else {
		profile := hb.profileFor(item.DiscType)

		if profile.PresetFile != "" {
			presetPath := profile.PresetFile
			if hb.config.HandBrake.PresetsDir != "" {
				presetPath = hb.config.HandBrake.PresetsDir + "/" + profile.PresetFile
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
func (hb *HandBrake) profileFor(discType disk.DiscType) config.HandBrakeProfile {
	switch discType {
	case disk.DiscTypeBluRay:
		return hb.config.HandBrake.BluRay
	case disk.DiscTypeUHD4K:
		return hb.config.HandBrake.UHD4K
	default:
		return hb.config.HandBrake.DVD
	}
}

// Pause pauses the HandBrake process
func (hb *HandBrake) Pause() error {
	hb.pauseMu.Lock()
	defer hb.pauseMu.Unlock()

	if hb.cmd != nil && hb.cmd.Process != nil && !hb.paused {
		hb.paused = true
		return hb.cmd.Process.Signal(syscall.SIGSTOP)
	}

	return nil
}

// Resume resumes the HandBrake process
func (hb *HandBrake) Resume() error {
	hb.pauseMu.Lock()
	defer hb.pauseMu.Unlock()

	if hb.cmd != nil && hb.cmd.Process != nil && hb.paused {
		hb.paused = false
		return hb.cmd.Process.Signal(syscall.SIGCONT)
	}

	return nil
}

// Cancel cancels the encoding process
func (hb *HandBrake) Cancel() error {
	hb.pauseMu.Lock()
	defer hb.pauseMu.Unlock()

	if hb.cmd != nil && hb.cmd.Process != nil {
		return hb.cmd.Process.Kill()
	}

	return nil
}
