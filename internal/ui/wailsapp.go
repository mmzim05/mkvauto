package ui

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"

	"github.com/mmzim/mkvauto/internal/app"
	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/makemkv"
	"github.com/mmzim/mkvauto/internal/setup"
)

// EmitFunc pushes a named event with a payload to the frontend.
type EmitFunc func(name string, data interface{})

// WailsApp is the struct bound to the frontend, either by Wails (desktop) or by
// the HTTP bridge (headless). JS calls methods on this struct; Go emits events
// to the frontend through emit.
type WailsApp struct {
	ctx        context.Context
	emit       EmitFunc
	backend    *app.App
	cfg        *config.Config
	configPath string
}

func NewWailsApp(cfg *config.Config, configPath string) *WailsApp {
	return &WailsApp{
		backend:    app.New(cfg, configPath),
		cfg:        cfg,
		configPath: configPath,
	}
}

// Start launches the backend in the background, sending events through emit.
func (w *WailsApp) Start(ctx context.Context, emit EmitFunc) {
	w.ctx = ctx
	w.emit = emit
	go func() {
		if err := w.backend.Startup(ctx, emit); err != nil {
			emit("fatal-error", map[string]interface{}{"error": err.Error()})
		}
	}()
}

// SubmitDiscType is called when the user picks a preset and transcode preference.
// The disc type defaults to BluRay; only the preset file matters for encoding.
func (w *WailsApp) SubmitDiscType(transcode bool, presetFile string) {
	w.backend.SendDiscType(int(disk.DiscTypeBluRay), transcode, presetFile)
}

// GetPresetFiles returns the filenames of all .json presets in the configured presets dir.
func (w *WailsApp) GetPresetFiles() []string {
	dir := w.cfg.HandBrake.PresetsDir
	if dir == "" {
		dir = setup.DefaultPresetsDir()
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var files []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
			files = append(files, e.Name())
		}
	}
	return files
}

// SubmitTitleSelection is called when the user confirms title selection.
func (w *WailsApp) SubmitTitleSelection(titleIDs []int) {
	w.backend.SendTitleSelection(titleIDs)
}

// SubmitLicense submits a MakeMKV license key.
func (w *WailsApp) SubmitLicense(key string) error {
	if w.backend != nil {
		w.backend.SendLicense(key)
		return nil
	}
	return makemkv.SetKey(key)
}

// CancelRip cancels the rip for the given drive and ejects the disc.
func (w *WailsApp) CancelRip(driveID string) {
	w.backend.SendCancelRip(driveID)
}

// ScanForMissing triggers a scan of raw_dir for files missing encoded versions.
func (w *WailsApp) ScanForMissing() {
	w.backend.SendScanRequest()
}

// PauseEncode pauses the current encode.
func (w *WailsApp) PauseEncode() {
	w.backend.SendWorkerControl(encode.WorkerPause)
}

// ResumeEncode resumes a paused encode.
func (w *WailsApp) ResumeEncode() {
	w.backend.SendWorkerControl(encode.WorkerResume)
}

// StopEncode stops the current encode (marks as failed, keeps in queue).
func (w *WailsApp) StopEncode() {
	w.backend.SendWorkerControl(encode.WorkerStop)
}

// DeleteEncode stops and removes the current encode from the queue.
func (w *WailsApp) DeleteEncode() {
	w.backend.SendWorkerControl(encode.WorkerDelete)
}

// ClearCompleted removes all completed and failed items from the queue.
func (w *WailsApp) ClearCompleted() error {
	return w.backend.ClearCompleted()
}

// RetryFailed resets all failed items to queued status.
func (w *WailsApp) RetryFailed() error {
	return w.backend.RetryFailed()
}

// AssignPreset assigns a HandBrake preset to a disc type.
// discType: 0=DVD, 1=BluRay, 2=4K UHD
func (w *WailsApp) AssignPreset(discType int, file, name string) {
	w.backend.SendPresetAssign(disk.DiscType(discType), file, name)
}

// GetPresets returns available HandBrake presets (custom installed + built-in).
func (w *WailsApp) GetPresets() (PresetData, error) {
	custom, err := setup.ListCustomPresets()
	if err != nil {
		return PresetData{}, fmt.Errorf("listing custom presets: %w", err)
	}
	builtin, err := setup.ListBuiltinPresets(w.cfg.HandBrake.BinaryPath)
	if err != nil {
		return PresetData{}, fmt.Errorf("listing builtin presets: %w", err)
	}

	data := PresetData{
		Custom:  make([]PresetEntry, len(custom)),
		Builtin: make([]PresetEntry, len(builtin)),
	}
	for i, p := range custom {
		data.Custom[i] = PresetEntry{Name: p.Name, File: p.File, IsBuiltin: false}
	}
	for i, p := range builtin {
		data.Builtin[i] = PresetEntry{Name: p.Name, File: p.File, IsBuiltin: true}
	}
	return data, nil
}

// InstallPreset installs a HandBrake preset JSON file from the given path.
func (w *WailsApp) InstallPreset(srcPath string) (string, error) {
	return setup.InstallPreset(srcPath)
}

// DeletePreset deletes an installed preset by filename.
func (w *WailsApp) DeletePreset(filename string) error {
	return setup.DeletePreset(filename)
}

// UpdateAllSettings persists all editable settings to the config file and applies them live.
func (w *WailsApp) UpdateAllSettings(s config.AllSettings) error {
	if err := config.WriteAllSettings(w.configPath, s); err != nil {
		return err
	}
	w.backend.ApplyAllSettings(s)
	w.cfg.RawDir = s.RawDir
	w.cfg.EncodedDir = s.EncodedDir
	return nil
}

// UpdateAutoTranscode persists the auto-transcode flags for each disc type and applies them live.
func (w *WailsApp) UpdateAutoTranscode(bluray, dvd, uhd4k bool) error {
	w.cfg.HandBrake.BluRay.AutoTranscode = bluray
	w.cfg.HandBrake.DVD.AutoTranscode = dvd
	w.cfg.HandBrake.UHD4K.AutoTranscode = uhd4k
	live := w.backend.GetConfig()
	live.HandBrake.BluRay.AutoTranscode = bluray
	live.HandBrake.DVD.AutoTranscode = dvd
	live.HandBrake.UHD4K.AutoTranscode = uhd4k
	return config.WriteAutoTranscode(w.configPath, bluray, dvd, uhd4k)
}

// UpdatePresetsDir persists the HandBrake presets directory and applies it live.
func (w *WailsApp) UpdatePresetsDir(dir string) error {
	w.cfg.HandBrake.PresetsDir = dir
	live := w.backend.GetConfig()
	live.HandBrake.PresetsDir = dir
	return config.WritePresetsDir(w.configPath, dir)
}

// UpdateSettings persists the transcode prompt settings (kept for backwards compat).
func (w *WailsApp) UpdateSettings(skipPrompt bool, defaultTranscode bool) {
	w.backend.SendSettings(skipPrompt, defaultTranscode)
}

// GetQueueItems returns all items currently in the encode queue.
func (w *WailsApp) GetQueueItems() []*encode.QueueItem {
	return w.backend.GetQueueItems()
}

// GetConfig returns all config fields for the frontend settings form.
func (w *WailsApp) GetConfig() ConfigInfo {
	cfg := w.backend.GetConfig()
	return ConfigInfo{
		RawDir:         cfg.RawDir,
		EncodedDir:     cfg.EncodedDir,
		Drives:         cfg.Drive.GetPaths(),
		DriveCount:     len(cfg.Drive.GetPaths()),
		HBBinary:       cfg.HandBrake.BinaryPath,
		HBPresetsDir:   cfg.HandBrake.PresetsDir,
		HBThreads:      cfg.HandBrake.Threads,
		MaxCores:       runtime.NumCPU(),
		BlurayAudio:    strings.Join(cfg.HandBrake.BluRay.AudioLanguages, ", "),
		BluraySubtitle: strings.Join(cfg.HandBrake.BluRay.SubtitleLanguages, ", "),
		DVDAudio:       strings.Join(cfg.HandBrake.DVD.AudioLanguages, ", "),
		DVDSubtitle:    strings.Join(cfg.HandBrake.DVD.SubtitleLanguages, ", "),
		UHD4KAudio:     strings.Join(cfg.HandBrake.UHD4K.AudioLanguages, ", "),
		UHD4KSubtitle:  strings.Join(cfg.HandBrake.UHD4K.SubtitleLanguages, ", "),
		BlurayPreset:   cfg.HandBrake.BluRay.PresetFile,
		DVDPreset:      cfg.HandBrake.DVD.PresetFile,
		UHD4KPreset:    cfg.HandBrake.UHD4K.PresetFile,
		AutoBluray:     cfg.HandBrake.BluRay.AutoTranscode,
		AutoDVD:        cfg.HandBrake.DVD.AutoTranscode,
		AutoUHD4K:      cfg.HandBrake.UHD4K.AutoTranscode,
		MKVBinary:      cfg.MakeMKV.BinaryPath,
		MovieMinMins:   cfg.Thresholds.MovieMinMinutes,
		EpisodeMinMins: cfg.Thresholds.EpisodeMinMinutes,
		SizeTolerance:  cfg.Thresholds.MainFeatureSizeToleranceGB,
		SkipPrompt:     cfg.Transcode.SkipPrompt,
		DiscordWebhook: cfg.DiscordWebhook,
		NtfyURL:        cfg.NtfyURL,
		TMDBEnabled:    cfg.TMDB.Enabled,
		TMDBAPIKey:     cfg.TMDB.APIKey,
	}
}
