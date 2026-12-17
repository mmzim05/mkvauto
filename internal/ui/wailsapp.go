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
	"github.com/mmzim/mkvauto/internal/library"
	"github.com/mmzim/mkvauto/internal/makemkv"
	"github.com/mmzim/mkvauto/internal/model"
	"github.com/mmzim/mkvauto/internal/setup"
	"github.com/mmzim/mkvauto/internal/sysstats"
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

func NewWailsApp(cfg *config.Config, configPath string) (*WailsApp, error) {
	backend, err := app.New(cfg, configPath)
	if err != nil {
		return nil, err
	}
	return &WailsApp{
		backend:    backend,
		cfg:        cfg,
		configPath: configPath,
	}, nil
}

// SetWebDir tells w's backend which folder the page is served from, for
// updates. A function, not a method: Wails binds every exported method
// of WailsApp to the page.
func SetWebDir(w *WailsApp, dir string) {
	w.backend.SetUpdateWebDir(dir)
}

// SetQuit gives w's backend the way to quit, for restarting into an
// update.
func SetQuit(w *WailsApp, quit func()) {
	w.backend.SetQuit(quit)
}

// GetUpdate returns what is known about a newer release.
func (w *WailsApp) GetUpdate() app.UpdateState {
	return w.backend.GetUpdate()
}

// InstallUpdate downloads and installs the newer release; running rips
// and encodes go on, and it applies on restart.
func (w *WailsApp) InstallUpdate() error {
	return w.backend.InstallUpdate()
}

// RestartForUpdate restarts into the installed update once the running
// work is done; no new work starts meanwhile.
func (w *WailsApp) RestartForUpdate() error {
	return w.backend.RestartForUpdate(w.ctx)
}

// OpenUpdatePage opens the newer release's page in this computer's browser.
func (w *WailsApp) OpenUpdatePage() error {
	return w.backend.OpenUpdatePage()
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

// GetPresetFiles returns the filenames of all .json presets in the configured presets dir.
func (w *WailsApp) GetPresetFiles() []string {
	dir := w.cfg.HandBrake.PresetsDir
	if dir == "" {
		var err error
		if dir, err = setup.DefaultPresetsDir(); err != nil {
			return nil
		}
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

// SubmitMovieChoice answers the TMDB match question; 0 means none match.
func (w *WailsApp) SubmitMovieChoice(movieID int) {
	w.backend.SendMovieChoice(movieID)
}

// GetDrives lists the connected optical drives.
func (w *WailsApp) GetDrives() []string {
	return w.backend.Drives()
}

// HoldPrompt keeps the open question from timing out while the user is
// using its dialog.
func (w *WailsApp) HoldPrompt() {
	w.backend.HoldPrompt()
}

// SubmitOverwrite answers the "already ripped" question: true overwrites
// the existing rips, false keeps them and skips those titles.
func (w *WailsApp) SubmitOverwrite(overwrite bool) {
	w.backend.SendOverwriteChoice(overwrite)
}

// EncodeRip queues an earlier rip for encoding.
func (w *WailsApp) EncodeRip(ripID string) error {
	return w.backend.EncodeRip(ripID)
}

// ArtworkOptions returns the covers and banners for a TMDB movie.
func (w *WailsApp) ArtworkOptions(movieID int) (map[string]interface{}, error) {
	return w.backend.ArtworkOptions(movieID)
}

// SetRipMovie names an earlier rip after a TMDB movie and saves its
// artwork; uploads (base64 in JSON) win over TMDB paths.
func (w *WailsApp) SetRipMovie(ripID string, movieID int, poster,
	backdrop string, posterUpload, backdropUpload []byte) error {
	return w.backend.SetRipMovie(ripID, movieID, model.ArtworkChoice{
		Poster:         poster,
		Backdrop:       backdrop,
		PosterUpload:   posterUpload,
		BackdropUpload: backdropUpload,
	})
}

// EjectDrive opens a drive's tray, cancelling a rip in progress.
func (w *WailsApp) EjectDrive(driveID string) error {
	return w.backend.EjectDrive(driveID)
}

// SystemCheck lists what this machine needs and what is missing.
func (w *WailsApp) SystemCheck() []setup.Check {
	return w.backend.SystemCheck()
}

// FixSystem repairs one failing check and returns the checks again.
func (w *WailsApp) FixSystem(id string) ([]setup.Check, error) {
	return w.backend.FixSystem(id)
}

// QueueFile queues a loose video file for encoding into outputDir.
func (w *WailsApp) QueueFile(path, outputDir string) error {
	return w.backend.QueueFile(path, outputDir)
}

// CreateWorkerJoinCode returns a one-time code for adding an encode worker.
func (w *WailsApp) CreateWorkerJoinCode() string {
	return w.backend.CreateWorkerJoinCode()
}

// GetWorkers lists the encode workers.
func (w *WailsApp) GetWorkers() []app.WorkerInfo {
	return w.backend.GetWorkers()
}

// GetStorage reports the size and free space of the library's disk.
func (w *WailsApp) GetStorage() []app.StorageInfo {
	return w.backend.GetStorage()
}

// UpdateWorker saves a worker's name, colour, core settings and whether it
// takes jobs.
func (w *WailsApp) UpdateWorker(id string, s app.WorkerSettings) error {
	return w.backend.UpdateWorker(id, s)
}

// UpdateWorkerVersion asks an encode worker to update to this app's
// version between jobs.
func (w *WailsApp) UpdateWorkerVersion(id string) error {
	return w.backend.UpdateWorkerVersion(id)
}

// RevokeWorker removes an encode worker; its job goes back to the queue.
func (w *WailsApp) RevokeWorker(id string) error {
	return w.backend.RevokeWorker(id)
}

// WorkerListen is the address encode workers connect to ("" when off).
func (w *WailsApp) WorkerListen() string {
	return w.backend.WorkerListen()
}

// PauseRip suspends the rip on a drive.
func (w *WailsApp) PauseRip(driveID string) error {
	return w.backend.PauseRip(driveID)
}

// ResumeRip continues a paused rip.
func (w *WailsApp) ResumeRip(driveID string) error {
	return w.backend.ResumeRip(driveID)
}

// PauseAll pauses encoding and every rip; ResumeAll undoes it.
func (w *WailsApp) PauseAll() {
	w.backend.PauseAll()
}

// ResumeAll resumes encoding and every paused rip.
func (w *WailsApp) ResumeAll() {
	w.backend.ResumeAll()
}

// DeleteMovie deletes a ripped movie's folder from disk.
func (w *WailsApp) DeleteMovie(id string) error {
	return w.backend.DeleteMovie(id)
}

// OpenMovieFolder shows a movie's folder in the file manager of the
// machine running mkvauto.
func (w *WailsApp) OpenMovieFolder(id string) error {
	return w.backend.OpenMovieFolder(id)
}

// RemoveQueueItem takes an item off the encode list (files are kept).
func (w *WailsApp) RemoveQueueItem(id string) error {
	return w.backend.RemoveQueueItem(id)
}

// SetQueueItemHeld holds a waiting movie back from processing, or
// releases it.
func (w *WailsApp) SetQueueItemHeld(id string, held bool) error {
	return w.backend.SetQueueItemHeld(id, held)
}

// SetWhenDone sets what this machine does once every movie is processed:
// "", "suspend" or "poweroff".
func (w *WailsApp) SetWhenDone(action string) error {
	return w.backend.SetWhenDone(action)
}

// GetWhenDone returns the action set with SetWhenDone.
func (w *WailsApp) GetWhenDone() string {
	return w.backend.GetWhenDone()
}

// GetLogs returns log lines of a drive, an encode ("encode:<id>") or all.
func (w *WailsApp) GetLogs(source string) []string {
	return w.backend.GetLogs(source)
}

// GetMovieLog returns the rip log saved with a ripped movie.
func (w *WailsApp) GetMovieLog(id string) ([]string, error) {
	return w.backend.GetMovieLog(id)
}

// SetDriveMovie names the disc being ripped on a drive after a TMDB movie.
func (w *WailsApp) SetDriveMovie(driveID string, movieID int, poster,
	backdrop string, posterUpload, backdropUpload []byte) error {
	return w.backend.SetDriveMovie(driveID, movieID, model.ArtworkChoice{
		Poster:         poster,
		Backdrop:       backdrop,
		PosterUpload:   posterUpload,
		BackdropUpload: backdropUpload,
	})
}

// SearchTMDB searches TMDB by name for the movie dialog's search box.
func (w *WailsApp) SearchTMDB(query string) ([]model.MovieCandidate, error) {
	return w.backend.SearchTMDB(query)
}

// SubmitArtworkChoice answers the artwork question with TMDB image paths,
// or with the user's own images (base64 in JSON), which take precedence.
func (w *WailsApp) SubmitArtworkChoice(poster, backdrop string,
	posterUpload, backdropUpload []byte) {
	w.backend.SendArtworkChoice(model.ArtworkChoice{
		Poster:         poster,
		Backdrop:       backdrop,
		PosterUpload:   posterUpload,
		BackdropUpload: backdropUpload,
	})
}

// HasKeyDB reports whether MakeMKV has a KEYDB.cfg, which 4K UHD discs
// need for their decryption keys.
func (w *WailsApp) HasKeyDB() bool {
	return makemkv.HasKeyDB()
}

// SubmitKeyDB installs an uploaded KEYDB.cfg (base64 in JSON).
func (w *WailsApp) SubmitKeyDB(data []byte) error {
	return w.backend.InstallKeyDB(data)
}

// SubmitLicense submits a MakeMKV license key.
func (w *WailsApp) SubmitLicense(key string) error {
	if w.backend != nil {
		return w.backend.SaveLicense(key)
	}
	return makemkv.SetKey(key)
}

// CancelRip cancels the rip for the given drive and ejects the disc.
func (w *WailsApp) CancelRip(driveID string) {
	w.backend.SendCancelRip(driveID)
}

// RetryScan scans the disc in a drive again after a failed scan.
func (w *WailsApp) RetryScan(driveID string) error {
	return w.backend.RetryScan(driveID)
}

// ScanForMissing queues every rip in the library that has no encode yet.
func (w *WailsApp) ScanForMissing() {
	w.backend.SendScanRequest()
}

// PauseEncode pauses the current encode.
func (w *WailsApp) PauseEncode() {
	w.backend.PauseEncode()
}

// ResumeEncode resumes a paused encode.
func (w *WailsApp) ResumeEncode() {
	w.backend.ResumeEncode()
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

// GetSystemStats reports this machine's CPU, memory and GPU use.
func (w *WailsApp) GetSystemStats() sysstats.Stats {
	return w.backend.GetSystemStats()
}

// GetArchiveStatus reports the network storage settings, space and the
// running and waiting movie tasks (checks before deleting raw rips,
// uploads).
func (w *WailsApp) GetArchiveStatus() app.ArchiveStatus {
	return w.backend.GetArchiveStatus()
}

// GetTargetDrives lists this machine's drives for the target drive setting.
func (w *WailsApp) GetTargetDrives() []app.TargetDrive {
	return w.backend.GetTargetDrives()
}

// ListFolders lists the folders in a folder of this machine, for the
// target drive's folder browser.
func (w *WailsApp) ListFolders(path string) (app.FolderList, error) {
	return w.backend.ListFolders(path)
}

// LogInNetwork logs in to a network folder's server, saves the login on
// this machine and lists the folder.
func (w *WailsApp) LogInNetwork(address, user, domain, password string) (app.FolderList, error) {
	return w.backend.LogInNetwork(address, user, domain, password)
}

// SetTargetFolder sets the target drive folder.
func (w *WailsApp) SetTargetFolder(dir string) error {
	return w.backend.SetTargetFolder(dir)
}

// SetAutoSend turns sending encoded movies to the target drive on or off.
func (w *WailsApp) SetAutoSend(on bool) error {
	return w.backend.SetAutoSend(on)
}

// SetOverwriteTarget turns sending over the same film on the target drive
// without asking on or off.
func (w *WailsApp) SetOverwriteTarget(on bool) error {
	return w.backend.SetOverwriteTarget(on)
}

// AnswerSendExists answers the "already on the target drive" question.
func (w *WailsApp) AnswerSendExists(overwrite bool) {
	w.backend.AnswerSendExists(overwrite)
}

// SetDeleteRaw turns deleting raw rips once their encode checks out on or
// off.
func (w *WailsApp) SetDeleteRaw(on bool) error {
	return w.backend.SetDeleteRaw(on)
}

// GetArchive lists the movies on the network storage.
func (w *WailsApp) GetArchive() ([]library.ArchiveMovie, error) {
	return w.backend.GetArchive()
}

// SetArchiveMovie names a movie on the network storage after a TMDB movie
// and saves its artwork; uploads (base64 in JSON) win over TMDB paths.
func (w *WailsApp) SetArchiveMovie(id string, movieID int, poster,
	backdrop string, posterUpload, backdropUpload []byte) error {
	return w.backend.SetArchiveMovie(id, movieID, model.ArtworkChoice{
		Poster:         poster,
		Backdrop:       backdrop,
		PosterUpload:   posterUpload,
		BackdropUpload: backdropUpload,
	})
}

// SendMovie queues moving a Done movie to the network storage.
func (w *WailsApp) SendMovie(id string) error {
	return w.backend.SendMovie(id)
}

// CancelMovieTask cancels a movie's waiting or running send, clean or
// report.
func (w *WailsApp) CancelMovieTask(id string) error {
	return w.backend.CancelMovieTask(id)
}

// CleanRaw queues deleting a Done movie's raw rip once its encode checks
// out.
func (w *WailsApp) CleanRaw(id string) error {
	return w.backend.CleanRaw(id)
}

// StopQueueItem stops a running encode, here or on a worker, and puts it
// back in the queue on hold.
func (w *WailsApp) StopQueueItem(id string) error {
	return w.backend.StopQueueItem(id)
}

// RetryQueueItem puts a failed or stopped encode back in the queue.
func (w *WailsApp) RetryQueueItem(id string) error {
	return w.backend.RetryQueueItem(id)
}

// MoveQueueItem puts a waiting movie just before another one (last when
// before is ""), which sets the order workers take movies in.
func (w *WailsApp) MoveQueueItem(id, before string) error {
	return w.backend.MoveQueueItem(id, before)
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

// GetVisionModel returns the state of the downloadable vision model.
func (w *WailsApp) GetVisionModel() (app.VisionModelState, error) {
	return w.backend.GetVisionModel()
}

// DownloadVisionModel starts downloading the vision model.
func (w *WailsApp) DownloadVisionModel() error {
	return w.backend.DownloadVisionModel()
}

// CancelVisionDownload stops a download of the vision model.
func (w *WailsApp) CancelVisionDownload() error {
	return w.backend.CancelVisionDownload()
}

// RemoveVisionModel deletes the downloaded vision model.
func (w *WailsApp) RemoveVisionModel() error {
	return w.backend.RemoveVisionModel()
}

// TestVision reads a sample line with the vision model the settings form
// describes and returns what it read.
func (w *WailsApp) TestVision(mode, url, model, key string) (app.VisionTest, error) {
	return w.backend.TestVision(mode, url, model, key)
}

// SetAutoEncodeAll turns auto encode on or off for every encode worker.
func (w *WailsApp) SetAutoEncodeAll(on bool) error {
	return w.backend.SetAutoEncodeAll(on)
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

// GetRippedMovies lists the movie folders in the library.
func (w *WailsApp) GetRippedMovies() ([]library.Movie, error) {
	return w.backend.GetRippedMovies()
}

// GetConfig returns all config fields for the frontend settings form.
func (w *WailsApp) GetConfig() ConfigInfo {
	cfg := w.backend.GetConfig()
	return ConfigInfo{
		RawDir:               cfg.RawDir,
		EncodedDir:           cfg.EncodedDir,
		RecoveryDir:          cfg.Recovery.Dir,
		RecoveryRetryMinutes: cfg.Recovery.RetryMinutes,
		RecoveryAuto:         cfg.Recovery.Auto,
		HBBinary:             cfg.HandBrake.BinaryPath,
		HBPresetsDir:         cfg.HandBrake.PresetsDir,
		HBThreads:            cfg.HandBrake.Threads,
		MaxCores:             runtime.NumCPU(),
		BlurayAudio:          strings.Join(cfg.HandBrake.BluRay.AudioLanguages, ", "),
		BluraySubtitle:       strings.Join(cfg.HandBrake.BluRay.SubtitleLanguages, ", "),
		DVDAudio:             strings.Join(cfg.HandBrake.DVD.AudioLanguages, ", "),
		DVDSubtitle:          strings.Join(cfg.HandBrake.DVD.SubtitleLanguages, ", "),
		UHD4KAudio:           strings.Join(cfg.HandBrake.UHD4K.AudioLanguages, ", "),
		UHD4KSubtitle:        strings.Join(cfg.HandBrake.UHD4K.SubtitleLanguages, ", "),
		BlurayPreset:         cfg.HandBrake.BluRay.PresetFile,
		DVDPreset:            cfg.HandBrake.DVD.PresetFile,
		UHD4KPreset:          cfg.HandBrake.UHD4K.PresetFile,
		MKVBinary:            cfg.MakeMKV.BinaryPath,
		MovieMinMins:         cfg.Thresholds.MovieMinMinutes,
		EpisodeMinMins:       cfg.Thresholds.EpisodeMinMinutes,
		SizeTolerance:        cfg.Thresholds.MainFeatureSizeToleranceGB,
		SkipPrompt:           cfg.Transcode.SkipPrompt,
		DiscordWebhook:       cfg.DiscordWebhook,
		NtfyURL:              cfg.NtfyURL,
		TMDBEnabled:          cfg.TMDB.Enabled,
		TMDBAPIKey:           cfg.TMDB.APIKey,
		SubtitleOCR:          cfg.Subtitles.OCR,
		Vision:               cfg.Subtitles.Vision,
		VisionURL:            cfg.Subtitles.VisionURL,
		VisionModel:          cfg.Subtitles.VisionModel,
		VisionAPIKey:         cfg.Subtitles.VisionAPIKey,
		TuningSpots:          cfg.HandBrake.Tuning.Spots,
		TuningPasses:         cfg.HandBrake.Tuning.Passes,
		TuningTolerance:      cfg.HandBrake.Tuning.Tolerance,
	}
}

// GetRecoveries lists the damaged discs: failed rips that can be
// recovered, recoveries running, and those that are over.
func (w *WailsApp) GetRecoveries() []app.RecoveryInfo {
	return w.backend.GetRecoveries()
}

// StartRecovery recovers the disc in the drive whose rip failed.
func (w *WailsApp) StartRecovery(device string) error {
	return w.backend.StartRecovery(device)
}

// RetryRecovery starts a failed or cancelled recovery again; the disc
// must be in the drive.
func (w *WailsApp) RetryRecovery(id string) error {
	return w.backend.RetryRecovery(id)
}

// CancelRecovery stops a running recovery.
func (w *WailsApp) CancelRecovery(id string) error {
	return w.backend.CancelRecovery(id)
}

// DeleteRecoveryFiles deletes the work folder of a recovery that is over.
func (w *WailsApp) DeleteRecoveryFiles(id string) error {
	return w.backend.DeleteRecoveryFiles(id)
}
