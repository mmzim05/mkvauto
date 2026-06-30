package ui

import (
	"context"
	"fmt"

	"github.com/mmzim/mkvauto/internal/app"
	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/makemkv"
	"github.com/mmzim/mkvauto/internal/setup"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// WailsApp is the struct bound to the Wails frontend.
// JS calls methods on this struct; Go emits events to the frontend.
type WailsApp struct {
	ctx        context.Context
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

func (w *WailsApp) Startup(ctx context.Context) {
	w.ctx = ctx
	go func() {
		if err := w.backend.Startup(ctx, func(name string, data interface{}) {
			wailsruntime.EventsEmit(ctx, name, data)
		}); err != nil {
			wailsruntime.EventsEmit(ctx, "fatal-error", map[string]interface{}{"error": err.Error()})
		}
	}()
}

func (w *WailsApp) Shutdown(ctx context.Context) {}

// SubmitDiscType is called when the user selects the disc type and transcode preference.
// discType: 0=DVD, 1=BluRay, 2=4K UHD
func (w *WailsApp) SubmitDiscType(discType int, transcode bool) {
	w.backend.SendDiscType(discType, transcode)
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

// UpdateSettings persists the transcode prompt settings.
func (w *WailsApp) UpdateSettings(skipPrompt bool, defaultTranscode bool) {
	w.backend.SendSettings(skipPrompt, defaultTranscode)
}

// UpdatePaths updates raw_dir and encoded_dir in the config file and live config.
func (w *WailsApp) UpdatePaths(rawDir, encodedDir string) error {
	if err := config.WritePaths(w.configPath, rawDir, encodedDir); err != nil {
		return err
	}
	w.backend.SetPaths(rawDir, encodedDir)
	w.cfg.RawDir = rawDir
	w.cfg.EncodedDir = encodedDir
	return nil
}

// GetQueueItems returns all items currently in the encode queue.
func (w *WailsApp) GetQueueItems() []*encode.QueueItem {
	return w.backend.GetQueueItems()
}

// GetConfig returns relevant config info for the frontend.
func (w *WailsApp) GetConfig() ConfigInfo {
	cfg := w.backend.GetConfig()
	return ConfigInfo{
		DriveCount:       len(cfg.Drive.GetPaths()),
		Drives:           cfg.Drive.GetPaths(),
		RawDir:           cfg.RawDir,
		EncodedDir:       cfg.EncodedDir,
		SkipPrompt:       cfg.Transcode.SkipPrompt,
		DefaultTranscode: cfg.Transcode.Default,
	}
}
