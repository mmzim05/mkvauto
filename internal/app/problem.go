package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/profile"
	"github.com/mmzim/mkvauto/internal/report"
	"github.com/mmzim/mkvauto/internal/rescue"
	"github.com/mmzim/mkvauto/internal/update"
)

// reportsDir is where problem reports are saved.
const reportsDir = "reports"

// Report lines kept of each log.
const (
	sessionLogLines  = 600
	previousLogLines = 200
	journalEntries   = 100
	cardLogLines     = 1500
)

// CreateReport collects what is needed to debug a problem into one file
// and says where it is. subject says what went wrong: "" for the app as a
// whole, or "drive:/dev/sr0", "item:<queue item id>", "movie:<movie id>",
// "recovery:<id>"; note is the user's own words.
func (a *App) CreateReport(subject, note string) (report.Saved, error) {
	dir, err := stateDir()
	if err != nil {
		return report.Saved{}, err
	}
	r := report.Report{Created: time.Now(), Subject: describeSubject(subject), Note: note}
	a.reportOverview(&r, dir)
	a.reportSubject(&r, subject, dir)
	a.reportLogs(&r, dir)
	return report.Save(filepath.Join(dir, reportsDir), r, a.secrets())
}

// describeSubject is the subject as a person reads it.
func describeSubject(subject string) string {
	kind, id, _ := strings.Cut(subject, ":")
	names := map[string]string{"drive": "drive", "item": "queue item",
		"movie": "movie", "recovery": "recovery"}
	if name, ok := names[kind]; ok && id != "" {
		return name + " " + id
	}
	return "the app as a whole"
}

// secrets are the values in the settings that must not leave the machine.
func (a *App) secrets() []string {
	cfg := a.cfg()
	secrets := []string{cfg.TMDB.APIKey, cfg.DiscordWebhook, cfg.NtfyURL,
		cfg.Subtitles.VisionAPIKey}
	if key, err := os.ReadFile(os.ExpandEnv("$HOME/.MakeMKV/settings.conf")); err == nil {
		for _, line := range strings.Split(string(key), "\n") {
			if value, ok := strings.CutPrefix(line, "app_Key"); ok {
				_, value, _ = strings.Cut(value, "=")
				secrets = append(secrets, strings.Trim(strings.TrimSpace(value), `"`))
			}
		}
	}
	return secrets
}

// reportOverview adds what is the same whatever went wrong: versions,
// setup checks, settings, drives, and the state of every job.
func (a *App) reportOverview(r *report.Report, dir string) {
	r.Add("Environment", a.environment())
	r.Add("Programs", programVersions(a.cfg().MakeMKV.BinaryPath,
		a.cfg().HandBrake.BinaryPath))
	var checks strings.Builder
	for _, check := range a.SystemCheck() {
		status := "ok  "
		if !check.OK {
			status = "FAIL"
		}
		fmt.Fprintf(&checks, "%s %s: %s\n", status, check.Name, check.Detail)
	}
	r.Add("Setup checks", checks.String())
	r.Add("Settings (secrets removed)", a.settingsText())
	r.Add("Drives", a.drivesText())
	r.Add("Queue", a.queueText())
	r.Add("Workers", jsonText(a.hub.Workers()))
	r.Add("Movie tasks", jsonText(a.tasks.List()))
	r.Add("Recoveries", jsonText(a.GetRecoveries()))
	r.Add("Detached jobs", a.jobsText())
}

func (a *App) environment() string {
	host, _ := os.Hostname()
	kernel, _ := os.ReadFile("/proc/version")
	uptime, _ := os.ReadFile("/proc/uptime")
	exe, _ := os.Executable()
	return fmt.Sprintf("mkvauto %s (%s install), %s %s/%s, %d cores\nbinary: %s\nhost: %s\nkernel: %s\nuptime seconds: %s\nconfig file: %s\nlibrary: %s\nlocal time: %s",
		update.Version, update.Kind(a.update.webDir), runtime.Version(), runtime.GOOS, runtime.GOARCH,
		runtime.NumCPU(), exe, host, strings.TrimSpace(string(kernel)),
		strings.Fields(string(uptime) + " ")[0], a.configPath, a.cfg().EncodedDir,
		time.Now().Format(time.RFC3339))
}

// programVersions asks each program the report cares about for its version.
func programVersions(makemkv, handbrake string) string {
	programs := []struct {
		name string
		args []string
	}{
		{makemkv, []string{"-r", "--noscan", "info", "disc:999"}},
		{handbrake, []string{"--version"}},
		{"ffmpeg", []string{"-version"}},
		{"ffprobe", []string{"-version"}},
		{"ddrescue", []string{"--version"}},
		{"7z", []string{"i"}},
		{"tesseract", []string{"--version"}},
	}
	found := make([]string, len(programs))
	var wg sync.WaitGroup
	for i, program := range programs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			found[i] = versionLine(program.name, program.args)
		}()
	}
	wg.Wait()
	return strings.Join(found, "\n")
}

// versionLine runs name and returns "name: <first line that says a version>".
func versionLine(name string, args []string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if _, lookErr := exec.LookPath(name); lookErr != nil {
		return name + ": not found"
	}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if strings.Contains(line, "ersion") || strings.Contains(line, "MakeMKV v") ||
			strings.HasPrefix(line, "7-Zip") || strings.HasPrefix(line, "ffmpeg") ||
			strings.HasPrefix(line, "ffprobe") || strings.HasPrefix(line, "tesseract") ||
			strings.HasPrefix(line, "GNU ddrescue") {
			return name + ": " + line
		}
	}
	if err != nil {
		return fmt.Sprintf("%s: %v", name, err)
	}
	return name + ": (no version line)"
}

// settingsText is the live settings as JSON; the secrets are removed when
// the report is saved.
func (a *App) settingsText() string {
	return jsonText(a.cfg())
}

func (a *App) drivesText() string {
	var text strings.Builder
	drives := disk.Drives()
	if len(drives) == 0 {
		text.WriteString("no optical drives found\n")
	}
	a.activeDrivesMu.Lock()
	defer a.activeDrivesMu.Unlock()
	for _, device := range drives {
		fmt.Fprintf(&text, "%s busy=%v\n", device, a.activeDrives[device])
	}
	return text.String()
}

func (a *App) queueText() string {
	return jsonText(a.GetQueueItems())
}

func (a *App) jobsText() string {
	var text strings.Builder
	for _, kind := range []string{encode.JobKind, uploadKind, recoveryKind, ripKind} {
		records, err := a.jobs().List(kind)
		if err != nil {
			fmt.Fprintf(&text, "%s: %v\n", kind, err)
		}
		for _, record := range records {
			fmt.Fprintf(&text, "%s %s: pid %d alive=%v log=%s exit=%s\n", record.Kind,
				record.Ref, record.PID, record.Alive(), record.Log, record.Exit)
		}
	}
	return text.String()
}

// jsonText is v as indented JSON; a value that cannot be written says so.
func jsonText(v any) string {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprintf("(could not write this: %v)", err)
	}
	return string(data)
}

// reportSubject adds what belongs to the card the problem is about.
func (a *App) reportSubject(r *report.Report, subject, dir string) {
	kind, id, _ := strings.Cut(subject, ":")
	switch kind {
	case "drive":
		r.Add("Log of "+id, a.logs.sourceText(id, cardLogLines))
		for _, record := range a.recoveries.all() {
			if record.Device == id {
				a.reportRecovery(r, record.ID)
			}
		}
	case "item":
		item, ok := a.queue.Get(id)
		if !ok {
			r.Add("Queue item", "item "+id+" is not in the queue")
			return
		}
		r.Add("Log of encode:"+id, a.logs.sourceText("encode:"+id, cardLogLines))
		r.Add("Encoder output", encoderOutput(item.DestPath))
		if movie, ok := a.movieOfSource(item.SourcePath); ok {
			a.reportMovie(r, movie.ID)
		} else {
			a.reportFiles(r, item.SourcePath, item.DestPath)
		}
	case "movie":
		a.reportMovie(r, id)
	case "recovery":
		a.reportRecovery(r, id)
	}
}

// reportMovie adds a library movie's folder, its notes and reports, and
// what ffprobe makes of its files.
func (a *App) reportMovie(r *report.Report, id string) {
	movie, err := a.lib().Get(id)
	if err != nil {
		r.Add("Movie "+id, err.Error())
		return
	}
	folder := a.lib().Dir(id)
	r.Add("Movie folder "+id, folderListing(folder))
	for _, name := range []string{".mkvauto.json", profile.ReportFile, rescue.ReportText} {
		if data, err := os.ReadFile(filepath.Join(folder, name)); err == nil {
			r.Add(name, string(data))
		}
	}
	r.Add("Rip log of "+id, readTail(filepath.Join(folder, ".mkvauto.log")))
	a.reportFiles(r, movie.Path, movie.EncodedPath)
}

// reportRecovery adds a recovery's record, plan, progress, report and the
// end of its process log.
func (a *App) reportRecovery(r *report.Report, id string) {
	record := a.recoveries.get(id)
	if record == nil {
		r.Add("Recovery "+id, "no such recovery")
		return
	}
	r.Add("Recovery "+id, jsonText(a.recoveryInfo(*record)))
	if record.Dir == "" {
		return
	}
	files := recoveryPaths(record.Dir)
	r.Add("Recovery plan", readTail(files.plan))
	r.Add("Recovery progress", readTail(files.progress))
	r.Add("Recovery process output", readTail(files.log))
	if text, err := os.ReadFile(filepath.Join(record.Dir, "result.json")); err == nil {
		r.Add("Recovery result", string(text))
	}
	r.Add("Work folder", folderListing(record.Dir))
}

// reportFiles adds ffprobe's short account of each file that exists.
func (a *App) reportFiles(r *report.Report, paths ...string) {
	for _, path := range paths {
		if path == "" {
			continue
		}
		r.Add("ffprobe "+filepath.Base(path), probeSummary(path))
	}
}

// probeSummary is ffprobe's list of the streams and the length of a file.
func probeSummary(path string) string {
	if _, err := os.Stat(path); err != nil {
		return "missing: " + err.Error()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-show_entries",
		"format=duration,size,bit_rate:stream=index,codec_type,codec_name,width,height,pix_fmt:stream_tags=language",
		"-of", "compact", path).CombinedOutput()
	if err != nil {
		return fmt.Sprintf("ffprobe failed: %v\n%s", err, out)
	}
	return string(out)
}

// folderListing lists a folder one level deep with sizes and times.
func folderListing(folder string) string {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return err.Error()
	}
	var text strings.Builder
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			continue
		}
		kind := "-"
		if entry.IsDir() {
			kind = "d"
		}
		fmt.Fprintf(&text, "%s %12d  %s  %s\n", kind, info.Size(),
			info.ModTime().Format("2006-01-02 15:04"), entry.Name())
	}
	return text.String()
}

// readTail is the end of a text file, or why it cannot be read.
func readTail(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		return err.Error()
	}
	return report.LastLines(string(data), 400)
}

// encoderOutput is the end of the output HandBrake left beside an encode
// that has not finished or failed (the partial's log).
func encoderOutput(dest string) string {
	if dest == "" {
		return ""
	}
	return readTail(encode.PartialPath(dest) + ".log")
}

// reportLogs adds the logs: the warnings and errors of every session (they
// survive restarts), this session's log, the last session's, and anything
// the program wrote to stderr (a crash's trace).
func (a *App) reportLogs(r *report.Report, dir string) {
	var errors strings.Builder
	if a.journal != nil {
		for _, entry := range a.journal.Last(journalEntries) {
			fmt.Fprintf(&errors, "%s %-5s %s\n", entry.Time.Format("2006-01-02 15:04:05"),
				entry.Level, entry.Line())
		}
	}
	r.Add("Warnings and errors (all sessions, newest last)", errors.String())
	r.Add("Standard error of this session (a crash shows here)",
		readTail(filepath.Join(dir, stderrFile)))
	r.Add("Standard error of the last session",
		readTail(filepath.Join(dir, stderrFile+".1")))
	r.Add("Session log", report.LastLines(readFileString(filepath.Join(dir, sessionLogFile)), sessionLogLines))
	r.Add("Last session's log", report.LastLines(readFileString(filepath.Join(dir, sessionLogFile+".1")), previousLogLines))
}

func readFileString(path string) string {
	data, _ := os.ReadFile(path)
	return string(data)
}
