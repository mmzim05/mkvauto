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
	"github.com/mmzim/mkvauto/internal/hub"
	"github.com/mmzim/mkvauto/internal/library"
	"github.com/mmzim/mkvauto/internal/logs"
	"github.com/mmzim/mkvauto/internal/makemkv"
	"github.com/mmzim/mkvauto/internal/model"
	"github.com/mmzim/mkvauto/internal/profile"
	"github.com/mmzim/mkvauto/internal/report"
	"github.com/mmzim/mkvauto/internal/setup"
	"github.com/mmzim/mkvauto/internal/sysstats"
)

// EmitFunc pushes a named event with a payload to the frontend.
type EmitFunc func(name string, data interface{})

// WailsApp is the struct bound to the frontend, either by Wails (desktop) or by
// the HTTP bridge (headless). JS calls methods on this struct; Go emits events
// to the frontend through emit.
type API struct {
	ctx        context.Context
	emit       EmitFunc
	backend    *app.App
	configPath string
}

// NewWailsApp builds the app behind the window and the web page.
func NewAPI(cfg *config.Config, configPath string) (*API, error) {
	backend, err := app.New(cfg, configPath)
	if err != nil {
		return nil, err
	}
	return &API{
		backend:    backend,
		configPath: configPath,
	}, nil
}

// SetWebDir tells w's backend which folder the page is served from, for
// updates. A function, not a method: Wails binds every exported method
// of WailsApp to the page.
func SetWebDir(w *API, dir string) {
	w.backend.SetUpdateWebDir(dir)
}

// SetQuit gives w's backend the way to quit, for restarting into an
// update.
func SetQuit(w *API, quit func()) {
	w.backend.SetQuit(quit)
}

// KnowledgeSummary is how much the knowledge ledger of the encoder tuning
// holds: findings measured bad (never tried again) and good.
type KnowledgeSummary struct {
	Findings int `json:"findings"`
	Bad      int `json:"bad"`
	Good     int `json:"good"`
}

// GetKnowledgeSummary counts the findings of the encoder tuning's ledger.
func (w *API) GetKnowledgeSummary() (KnowledgeSummary, error) {
	k, err := profile.Ledger()
	if err != nil {
		return KnowledgeSummary{}, err
	}
	summary := KnowledgeSummary{Findings: len(k.Findings)}
	for _, f := range k.Findings {
		if f.Verdict == "bad" {
			summary.Bad++
		} else {
			summary.Good++
		}
	}
	return summary, nil
}

// GetUpdate returns what is known about a newer release.
func (w *API) GetUpdate() app.UpdateState {
	return w.backend.GetUpdate()
}

// InstallUpdate downloads and installs the newer release; running rips
// and encodes go on, and it applies on restart.
func (w *API) InstallUpdate() error {
	return w.backend.InstallUpdate()
}

// RestartForUpdate restarts into the installed update once the running
// work is done; no new work starts meanwhile.
func (w *API) RestartForUpdate() error {
	return w.backend.RestartForUpdate(w.ctx)
}

// OpenUpdatePage opens the newer release's page in this computer's browser.
func (w *API) OpenUpdatePage() error {
	return w.backend.OpenUpdatePage()
}

// Start launches the backend in the background, sending events through emit.
func (w *API) Start(ctx context.Context, emit EmitFunc) {
	w.ctx = ctx
	w.emit = emit
	go func() {
		if err := w.backend.Startup(ctx, emit); err != nil {
			emit("fatal-error", map[string]interface{}{"error": err.Error()})
		}
	}()
}

// GetPresetFiles returns the filenames of all .json presets in the configured presets dir.
func (w *API) GetPresetFiles() []string {
	dir := w.backend.GetConfig().HandBrake.PresetsDir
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
func (w *API) SubmitTitleSelection(titleIDs []int) {
	w.backend.SendTitleSelection(titleIDs)
}

// SubmitMovieChoice answers the TMDB match question; 0 means none match.
func (w *API) SubmitMovieChoice(movieID int) {
	w.backend.SendMovieChoice(movieID)
}

// GetDrives lists the connected optical drives.
func (w *API) GetDrives() []string {
	return w.backend.Drives()
}

// HoldPrompt keeps the open question from timing out while the user is
// using its dialog.
func (w *API) HoldPrompt() {
	w.backend.HoldPrompt()
}

// SubmitOverwrite answers the "already ripped" question: true overwrites
// the existing rips, false keeps them and skips those titles.
func (w *API) SubmitOverwrite(overwrite bool) {
	w.backend.SendOverwriteChoice(overwrite)
}

// SubmitTunePreset answers the "which preset" question after tuning:
// "quality", "balanced" or "saver".
func (w *API) SubmitTunePreset(name string) {
	w.backend.SubmitTunePreset(name)
}

// EncodeRip queues an earlier rip for encoding.
func (w *API) EncodeRip(ripID string) error {
	return w.backend.EncodeRip(ripID)
}

// ArtworkOptions returns the covers and banners for a TMDB movie.
func (w *API) ArtworkOptions(movieID int) (map[string]interface{}, error) {
	return w.backend.ArtworkOptions(movieID)
}

// SetRipMovie names an earlier rip after a TMDB movie and saves its
// artwork; uploads (base64 in JSON) win over TMDB paths.
func (w *API) SetRipMovie(ripID string, movieID int, poster,
	backdrop string, posterUpload, backdropUpload []byte) error {
	return w.backend.SetRipMovie(ripID, movieID, model.ArtworkChoice{
		Poster:         poster,
		Backdrop:       backdrop,
		PosterUpload:   posterUpload,
		BackdropUpload: backdropUpload,
	})
}

// EjectDrive opens a drive's tray, cancelling a rip in progress.
func (w *API) EjectDrive(driveID string) error {
	return w.backend.EjectDrive(driveID)
}

// SystemCheck lists what this machine needs and what is missing.
func (w *API) SystemCheck() []setup.Check {
	return w.backend.SystemCheck()
}

// FixSystem repairs one failing check and returns the checks again.
func (w *API) FixSystem(id string) ([]setup.Check, error) {
	return w.backend.FixSystem(id)
}

// CreateWorkerJoinCode returns a one-time code for adding an encode worker.
func (w *API) CreateWorkerJoinCode() string {
	return w.backend.Hub().JoinCode()
}

// GetWorkers lists the encode workers.
func (w *API) GetWorkers() []hub.Info {
	return w.backend.Hub().Workers()
}

// GetStorage reports the size and free space of the library's disk.
func (w *API) GetStorage() []app.StorageInfo {
	return w.backend.GetStorage()
}

// UpdateWorker saves a worker's name, colour, core settings and whether it
// takes jobs.
func (w *API) UpdateWorker(id string, s hub.Settings) error {
	return w.backend.Hub().Update(id, s)
}

// UpdateWorkerVersion asks an encode worker to update to this app's
// version between jobs.
func (w *API) UpdateWorkerVersion(id string) error {
	return w.backend.Hub().UpdateVersion(id)
}

// RevokeWorker removes an encode worker; its job goes back to the queue.
func (w *API) RevokeWorker(id string) error {
	return w.backend.Hub().Revoke(id)
}

// WorkerListen is the address encode workers connect to ("" when off).
func (w *API) WorkerListen() string {
	return w.backend.WorkerListen()
}

// PauseRip suspends the rip on a drive.
func (w *API) PauseRip(driveID string) error {
	return w.backend.PauseRip(driveID)
}

// ResumeRip continues a paused rip.
func (w *API) ResumeRip(driveID string) error {
	return w.backend.ResumeRip(driveID)
}

// PauseAll pauses encoding and every rip; ResumeAll undoes it.
func (w *API) PauseAll() {
	w.backend.PauseAll()
}

// ResumeAll resumes encoding and every paused rip.
func (w *API) ResumeAll() {
	w.backend.ResumeAll()
}

// DeleteMovie deletes a ripped movie's folder from disk.
func (w *API) DeleteMovie(id string) error {
	return w.backend.DeleteMovie(id)
}

// OpenMovieFolder shows a movie's folder in the file manager of the
// machine running mkvauto.
func (w *API) OpenMovieFolder(id string) error {
	return w.backend.OpenMovieFolder(id)
}

// RemoveQueueItem takes an item off the encode list (files are kept).
func (w *API) RemoveQueueItem(id string) error {
	return w.backend.RemoveQueueItem(id)
}

// SetQueueItemHeld holds a waiting movie back from processing, or
// releases it.
func (w *API) SetQueueItemHeld(id string, held bool) error {
	return w.backend.SetQueueItemHeld(id, held)
}

// SetWhenDone sets what this machine does once every movie is processed:
// "", "suspend" or "poweroff".
func (w *API) SetWhenDone(action string) error {
	return w.backend.SetWhenDone(action)
}

// GetWhenDone returns the action set with SetWhenDone.
func (w *API) GetWhenDone() string {
	return w.backend.GetWhenDone()
}

// CreateReport collects what is needed to debug a problem into one file
// (secrets removed) and returns where it is. subject is "" for the app as a
// whole, or "drive:/dev/sr0", "item:<id>", "movie:<id>", "recovery:<id>".
func (w *API) CreateReport(subject, note string) (report.Saved, error) {
	return w.backend.CreateReport(subject, note)
}

// GetLogs returns log lines of a drive, an encode ("encode:<id>") or all.
func (w *API) GetLogs(source string) []logs.Entry {
	return w.backend.GetLogs(source)
}

// GetMovieLog returns the rip log saved with a ripped movie.
func (w *API) GetMovieLog(id string) ([]string, error) {
	return w.backend.GetMovieLog(id)
}

// GetQuality returns what the last check of a movie's encode against its
// raw measured, or nil when there is none.
func (w *API) GetQuality(id string) (*profile.Quality, error) {
	return w.backend.GetQuality(id)
}

// SetSectionVerdict saves what the owner saw in a section of an encode.
func (w *API) SetSectionVerdict(id string, at float64, verdict string) error {
	return w.backend.SetSectionVerdict(id, at, verdict)
}

// GetCalibration compares the owner's verdicts with the measures.
func (w *API) GetCalibration() (profile.Calibration, error) {
	return w.backend.GetCalibration()
}

// AcceptCalibration makes a suggested threshold the setting.
func (w *API) AcceptCalibration(setting string, value float64) error {
	return w.backend.AcceptCalibration(setting, value)
}

// MeasureQuality checks a movie's encode against its raw again.
func (w *API) MeasureQuality(id string) error {
	return w.backend.MeasureQuality(id)
}

// SetDriveMovie names the disc being ripped on a drive after a TMDB movie.
func (w *API) SetDriveMovie(driveID string, movieID int, poster,
	backdrop string, posterUpload, backdropUpload []byte) error {
	return w.backend.SetDriveMovie(driveID, movieID, model.ArtworkChoice{
		Poster:         poster,
		Backdrop:       backdrop,
		PosterUpload:   posterUpload,
		BackdropUpload: backdropUpload,
	})
}

// SearchTMDB searches TMDB by name for the movie dialog's search box.
func (w *API) SearchTMDB(query string) ([]model.MovieCandidate, error) {
	return w.backend.SearchTMDB(query)
}

// SubmitArtworkChoice answers the artwork question with TMDB image paths,
// or with the user's own images (base64 in JSON), which take precedence.
func (w *API) SubmitArtworkChoice(poster, backdrop string,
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
func (w *API) HasKeyDB() bool {
	return makemkv.HasKeyDB()
}

// SubmitKeyDB installs an uploaded KEYDB.cfg (base64 in JSON).
func (w *API) SubmitKeyDB(data []byte) error {
	return w.backend.InstallKeyDB(data)
}

// SubmitLicense submits a MakeMKV license key.
func (w *API) SubmitLicense(key string) error {
	if w.backend != nil {
		return w.backend.SaveLicense(key)
	}
	return makemkv.SetKey(key)
}

// CancelRip cancels the rip for the given drive and ejects the disc.
func (w *API) CancelRip(driveID string) {
	w.backend.SendCancelRip(driveID)
}

// RetryScan scans the disc in a drive again after a failed scan.
func (w *API) RetryScan(driveID string) error {
	return w.backend.RetryScan(driveID)
}

// ScanForMissing queues every rip in the library that has no encode yet.
func (w *API) ScanForMissing() {
	w.backend.SendScanRequest()
}

// PauseEncode pauses the current encode.
func (w *API) PauseEncode() {
	w.backend.PauseEncode()
}

// ResumeEncode resumes a paused encode.
func (w *API) ResumeEncode() {
	w.backend.ResumeEncode()
}

// GetSystemStats reports this machine's CPU, memory and GPU use.
func (w *API) GetSystemStats() sysstats.Stats {
	return w.backend.GetSystemStats()
}

// GetArchiveStatus reports the network storage settings, space and the
// running and waiting movie tasks (checks before deleting raw rips,
// uploads).
func (w *API) GetArchiveStatus() app.TargetStatus {
	return w.backend.GetArchiveStatus()
}

// GetTargetDrives lists this machine's drives for the target drive setting.
func (w *API) GetTargetDrives() []app.TargetDrive {
	return w.backend.GetTargetDrives()
}

// ListFolders lists the folders in a folder of this machine, for the
// target drive's folder browser.
func (w *API) ListFolders(path string) (app.FolderList, error) {
	return w.backend.ListFolders(path)
}

// LogInNetwork logs in to a network folder's server, saves the login on
// this machine and lists the folder.
func (w *API) LogInNetwork(address, user, domain, password string) (app.FolderList, error) {
	return w.backend.LogInNetwork(address, user, domain, password)
}

// SetTargetFolder sets the target drive folder.
func (w *API) SetTargetFolder(dir string) error {
	return w.backend.SetTargetFolder(dir)
}

// SetAutoSend turns sending encoded movies to the target drive on or off.
func (w *API) SetAutoSend(on bool) error {
	return w.backend.SetAutoSend(on)
}

// SetOverwriteTarget turns sending over the same film on the target drive
// without asking on or off.
func (w *API) SetOverwriteTarget(on bool) error {
	return w.backend.SetOverwriteTarget(on)
}

// AnswerSendExists answers the "already on the target drive" question.
func (w *API) AnswerSendExists(overwrite bool) {
	w.backend.AnswerSendExists(overwrite)
}

// SetDeleteRaw turns deleting raw rips once their encode checks out on or
// off.
func (w *API) SetDeleteRaw(on bool) error {
	return w.backend.SetDeleteRaw(on)
}

// GetArchive lists the movies on the network storage.
func (w *API) GetArchive() ([]library.TargetMovie, error) {
	return w.backend.GetArchive()
}

// SetArchiveMovie names a movie on the network storage after a TMDB movie
// and saves its artwork; uploads (base64 in JSON) win over TMDB paths.
func (w *API) SetArchiveMovie(id string, movieID int, poster,
	backdrop string, posterUpload, backdropUpload []byte) error {
	return w.backend.SetArchiveMovie(id, movieID, model.ArtworkChoice{
		Poster:         poster,
		Backdrop:       backdrop,
		PosterUpload:   posterUpload,
		BackdropUpload: backdropUpload,
	})
}

// SendMovie queues moving a Done movie to the network storage.
func (w *API) SendMovie(id string) error {
	return w.backend.SendMovie(id)
}

// CancelMovieTask cancels a movie's waiting or running send, clean or
// report.
func (w *API) CancelMovieTask(id string) error {
	return w.backend.CancelMovieTask(id)
}

// CleanRaw queues deleting a Done movie's raw rip once its encode checks
// out.
func (w *API) CleanRaw(id string) error {
	return w.backend.CleanRaw(id)
}

// StopQueueItem stops a running encode, here or on a worker, and puts it
// back in the queue on hold.
func (w *API) StopQueueItem(id string) error {
	return w.backend.StopQueueItem(id)
}

// RetryQueueItem puts a failed or stopped encode back in the queue.
func (w *API) RetryQueueItem(id string) error {
	return w.backend.RetryQueueItem(id)
}

// MoveQueueItem puts a waiting movie just before another one (last when
// before is ""), which sets the order workers take movies in.
func (w *API) MoveQueueItem(id, before string) error {
	return w.backend.MoveQueueItem(id, before)
}

// AssignPreset assigns a HandBrake preset to a disc type.
// discType: 0=DVD, 1=BluRay, 2=4K UHD
func (w *API) AssignPreset(discType int, file, name string) {
	w.backend.SendPresetAssign(disk.DiscType(discType), file, name)
}

// UpdateAllSettings persists all editable settings to the config file and applies them live.
func (w *API) UpdateAllSettings(s config.AllSettings) error {
	if err := tuningError(s); err != nil {
		return err
	}
	if err := config.WriteAllSettings(w.configPath, s); err != nil {
		return err
	}
	w.backend.ApplyAllSettings(s)
	return nil
}

// GetVisionModel returns the state of the downloadable vision model.
func (w *API) GetVisionModel() (app.VisionModelState, error) {
	return w.backend.GetVisionModel()
}

// DownloadVisionModel starts downloading the vision model.
func (w *API) DownloadVisionModel() error {
	return w.backend.DownloadVisionModel()
}

// CancelVisionDownload stops a download of the vision model.
func (w *API) CancelVisionDownload() error {
	return w.backend.CancelVisionDownload()
}

// RemoveVisionModel deletes the downloaded vision model.
func (w *API) RemoveVisionModel() error {
	return w.backend.RemoveVisionModel()
}

// TestVision reads a sample line with the vision model the settings form
// describes and returns what it read.
func (w *API) TestVision(mode, url, model, key string) (app.VisionTest, error) {
	return w.backend.TestVision(mode, url, model, key)
}

// SetAutoEncodeAll turns auto encode on or off for every encode worker.
func (w *API) SetAutoEncodeAll(on bool) error {
	return w.backend.Hub().SetAutoEncodeAll(on)
}

// UpdatePresetsDir persists the HandBrake presets directory and applies it live.
func (w *API) UpdatePresetsDir(dir string) error {
	w.backend.UpdateConfig(func(c *config.Config) { c.HandBrake.PresetsDir = dir })
	return config.WritePresetsDir(w.configPath, dir)
}

// GetQueueItems returns all items currently in the encode queue.
func (w *API) GetQueueItems() []*encode.QueueItem {
	return w.backend.GetQueueItems()
}

// GetRippedMovies lists the movie folders in the library.
func (w *API) GetRippedMovies() ([]library.Movie, error) {
	return w.backend.GetRippedMovies()
}

// GetConfig returns all config fields for the frontend settings form.
func (w *API) GetConfig() ConfigInfo {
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
		DiscordWebhook:       cfg.DiscordWebhook,
		NtfyURL:              cfg.NtfyURL,
		TMDBEnabled:          cfg.TMDB.Enabled,
		TMDBAPIKey:           cfg.TMDB.APIKey,
		SubtitleOCR:          cfg.Subtitles.OCR,
		Vision:               cfg.Subtitles.Vision,
		VisionURL:            cfg.Subtitles.VisionURL,
		VisionModel:          cfg.Subtitles.VisionModel,
		VisionAPIKey:         cfg.Subtitles.VisionAPIKey,
		ClipsDir:             cfg.ClipsDir,
		TunePipeline:         cfg.HandBrake.TunePipeline,
		TunePreset:           cfg.HandBrake.TunePreset,
		TuneParallel:         cfg.HandBrake.TuneParallel,
		TuningSpots:          cfg.HandBrake.Tuning.Spots,
		TuningPasses:         cfg.HandBrake.Tuning.Passes,
		TuningTolerance:      cfg.HandBrake.Tuning.Tolerance,
		TuningAttempts:       cfg.HandBrake.Tuning.Attempts,
		TuningVMAFMean:       cfg.HandBrake.Tuning.VMAFMean,
		TuningVMAFLow:        cfg.HandBrake.Tuning.VMAFLow,
		TuningCambiMargin:    cfg.HandBrake.Tuning.CambiMargin,
		TuningDetailLoss:     cfg.HandBrake.Tuning.DetailLoss,
		TuningSoftness:       cfg.HandBrake.Tuning.Softness,
		TuningMinSaving:      cfg.HandBrake.Tuning.MinSaving,
		TuningCapHours:       cfg.HandBrake.Tuning.CapHours,
		TuningTargetHours:    cfg.HandBrake.Tuning.TargetHours,
	}
}

// GetRecoveries lists the damaged discs: failed rips that can be
// recovered, recoveries running, and those that are over.
func (w *API) GetRecoveries() []app.RecoveryInfo {
	return w.backend.GetRecoveries()
}

// StartRecovery recovers the disc in the drive whose rip failed.
func (w *API) StartRecovery(device string) error {
	return w.backend.StartRecovery(device)
}

// RetryRecovery starts a failed or cancelled recovery again; the disc
// must be in the drive.
func (w *API) RetryRecovery(id string) error {
	return w.backend.RetryRecovery(id)
}

// CancelRecovery stops a running recovery.
func (w *API) CancelRecovery(id string) error {
	return w.backend.CancelRecovery(id)
}

// DeleteRecoveryFiles deletes the work folder of a recovery that is over.
func (w *API) DeleteRecoveryFiles(id string) error {
	return w.backend.DeleteRecoveryFiles(id)
}

// tuningError refuses encoder tuning settings the loop cannot work with.
func tuningError(s config.AllSettings) error {
	thresholds := profile.Thresholds{VMAFMean: s.TuningVMAFMean, VMAFLow: s.TuningVMAFLow,
		CambiMargin: s.TuningCambiMargin, DetailLoss: s.TuningDetailLoss, Softness: s.TuningSoftness}
	if err := thresholds.Validate(); err != nil {
		return fmt.Errorf("encoder tuning: %w", err)
	}
	if s.TuningAttempts < 0 || s.TuningAttempts > 20 {
		return fmt.Errorf("encoder tuning: attempts %d is not between 1 and 20", s.TuningAttempts)
	}
	if s.TuningMinSaving < 0 || s.TuningMinSaving > 0.5 {
		return fmt.Errorf("encoder tuning: the minimum saving %g is not between 0 and 0.5", s.TuningMinSaving)
	}
	if s.TuningCapHours < 0 || s.TuningCapHours > 24 || s.TuningTargetHours < 0 || s.TuningTargetHours > 24 {
		return fmt.Errorf("encoder tuning: the time budget (cap %g h, target %g h) is not between 0 and 24 hours",
			s.TuningCapHours, s.TuningTargetHours)
	}
	if s.TuningCapHours > 0 && s.TuningTargetHours > s.TuningCapHours {
		return fmt.Errorf("encoder tuning: the target %g h is longer than the cap %g h", s.TuningTargetHours, s.TuningCapHours)
	}
	return nil
}
