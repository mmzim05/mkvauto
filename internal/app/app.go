package app

import (
	"context"
	"fmt"
	"io/ioutil"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/makemkv"
	"github.com/mmzim/mkvauto/internal/network"
	"github.com/mmzim/mkvauto/internal/notify"
	"github.com/mmzim/mkvauto/internal/setup"
	"github.com/mmzim/mkvauto/internal/tmdb"
	"github.com/mmzim/mkvauto/internal/model"
)

type App struct {
	config         *config.Config
	configPath     string
	queue          *encode.Queue
	makemkvClient  *makemkv.Client
	diskDetectors  []*disk.Detector
	notifier       notify.Notifier
	tmdbClient     *tmdb.Client
	workerControl  chan encode.WorkerControl
	titleSelectCh  chan []int
	cancelRipCh    chan string
	scanRequestCh  chan struct{}
	discTypeRespCh chan disk.DiscSelection
	licenseRespCh  chan string
	presetAssignCh chan model.PresetAssignment
	settingsCh     chan model.TranscodeSettingsMsg
	activeDrives   map[string]bool
	activeDrivesMu sync.Mutex
	interactionMu  sync.Mutex
	scanMu         sync.Mutex
	logFile        *os.File
	emit           func(string, interface{})
}

func New(cfg *config.Config, configPath string) *App {
	homeDir, _ := os.UserHomeDir()
	stateDir := filepath.Join(homeDir, ".mkvauto")
	statePath := filepath.Join(stateDir, "queue.json")

	var tmdbClient *tmdb.Client
	if cfg.TMDB.Enabled && cfg.TMDB.APIKey != "" {
		tmdbClient = tmdb.NewClient(cfg.TMDB.APIKey)
	}

	var detectors []*disk.Detector
	for _, path := range cfg.Drive.GetPaths() {
		detectors = append(detectors, disk.NewDetector(path))
	}

	return &App{
		config:         cfg,
		configPath:     configPath,
		queue:          encode.NewQueue(statePath),
		makemkvClient:  makemkv.NewClient(cfg.MakeMKV.BinaryPath),
		diskDetectors:  detectors,
		notifier:       notify.NewMulti(
			notify.NewDiscordWebhook(cfg.DiscordWebhook),
			notify.NewNtfy(cfg.NtfyURL),
		),
		tmdbClient:     tmdbClient,
		workerControl:  make(chan encode.WorkerControl, 10),
		titleSelectCh:  make(chan []int, 1),
		cancelRipCh:    make(chan string, 1),
		scanRequestCh:  make(chan struct{}, 1),
		discTypeRespCh: make(chan disk.DiscSelection, 1),
		licenseRespCh:  make(chan string, 1),
		presetAssignCh: make(chan model.PresetAssignment, 1),
		settingsCh:     make(chan model.TranscodeSettingsMsg, 1),
		activeDrives:   make(map[string]bool),
		emit:           func(string, interface{}) {},
	}
}

// Startup initialises the app and launches all background goroutines.
// emitFn is called to push events to the frontend (e.g. runtime.EventsEmit).
// It blocks until ctx is cancelled.
func (a *App) Startup(ctx context.Context, emitFn func(string, interface{})) error {
	a.emit = emitFn

	homeDir, _ := os.UserHomeDir()
	lockPath := filepath.Join(homeDir, ".mkvauto", "mkvauto.lock")
	os.MkdirAll(filepath.Dir(lockPath), 0755)

	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		if os.IsExist(err) {
			if pid := getRunningPID(lockPath); pid != 0 {
				if err := killProcess(pid); err != nil {
					return fmt.Errorf("another instance is running (PID %d)", pid)
				}
				time.Sleep(500 * time.Millisecond)
			}
			os.Remove(lockPath)
			lockFile, err = os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return fmt.Errorf("failed to create lock file: %w", err)
			}
		} else {
			return fmt.Errorf("failed to create lock file: %w", err)
		}
	}
	defer func() {
		lockFile.Close()
		os.Remove(lockPath)
	}()

	fmt.Fprintf(lockFile, "%d\n", os.Getpid())

	if err := a.queue.LoadState(); err != nil {
		return fmt.Errorf("failed to load queue state: %w", err)
	}

	logPath := filepath.Join(homeDir, ".mkvauto", "mkvauto.log")
	os.MkdirAll(filepath.Dir(logPath), 0755)
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return fmt.Errorf("failed to open log file: %w", err)
	}
	defer logFile.Close()
	a.logFile = logFile
	fmt.Fprintf(logFile, "=== Session started at %s ===\n", time.Now().Format(time.RFC3339))

	for _, mount := range a.config.Mounts {
		fmt.Fprintf(logFile, "Mounting %s %s → %s\n", mount.Type, mount.URI, mount.MountPoint)
		if err := network.EnsureMounted(mount); err != nil {
			fmt.Fprintf(logFile, "WARNING: mount failed: %v\n", err)
		}
	}

	if network.IsSMBPath(a.config.RawDir) {
		resolved, err := network.ResolveSMBPath(a.config.RawDir)
		if err != nil {
			return fmt.Errorf("could not mount raw_dir: %w", err)
		}
		fmt.Fprintf(logFile, "raw_dir %s → %s\n", a.config.RawDir, resolved)
		a.config.RawDir = resolved
	}
	if network.IsSMBPath(a.config.EncodedDir) {
		resolved, err := network.ResolveSMBPath(a.config.EncodedDir)
		if err != nil {
			return fmt.Errorf("could not mount encoded_dir: %w", err)
		}
		fmt.Fprintf(logFile, "encoded_dir %s → %s\n", a.config.EncodedDir, resolved)
		a.config.EncodedDir = resolved
	}

	if err := os.MkdirAll(a.config.RawDir, 0755); err != nil {
		return fmt.Errorf("failed to create raw_dir %s: %w", a.config.RawDir, err)
	}
	if err := os.MkdirAll(a.config.EncodedDir, 0755); err != nil {
		return fmt.Errorf("failed to create encoded_dir %s: %w", a.config.EncodedDir, err)
	}

	progressCh := make(chan encode.ProgressUpdate, 10)
	logCh := make(chan string, 100)
	go a.startEncodingWorker(ctx, progressCh, logCh)

	diskCh := a.startDetectors(ctx)

	// Emit startup cards for all configured drives immediately.
	go func() {
		for _, path := range a.config.Drive.GetPaths() {
			a.emit("disc:detected", map[string]interface{}{"driveID": path})
		}
	}()

	go a.checkAndPromptLicense(ctx, logCh)
	go a.handleDisks(ctx, diskCh, logCh)
	go a.handleEncodeProgress(ctx, progressCh)
	go a.handleLogs(ctx, logCh)
	go a.handleScanRequests(ctx, logCh)
	go a.handlePresetAssignments(ctx, logCh)
	go a.handleSettingsChanges(ctx, logCh)

	<-ctx.Done()
	return nil
}

// --- Exported channel-write methods called by WailsApp ---

func (a *App) SendDiscType(discType int, transcode bool, presetFile string) {
	select {
	case a.discTypeRespCh <- disk.DiscSelection{
		Type:       disk.DiscType(discType),
		Transcode:  transcode,
		PresetFile: presetFile,
	}:
	default:
	}
}

func (a *App) SendTitleSelection(titleIDs []int) {
	select {
	case a.titleSelectCh <- titleIDs:
	default:
	}
}

func (a *App) SendLicense(key string) {
	select {
	case a.licenseRespCh <- key:
	default:
	}
}

func (a *App) SendCancelRip(driveID string) {
	select {
	case a.cancelRipCh <- driveID:
	default:
	}
}

func (a *App) SendScanRequest() {
	select {
	case a.scanRequestCh <- struct{}{}:
	default:
	}
}

func (a *App) SendWorkerControl(ctrl encode.WorkerControl) {
	select {
	case a.workerControl <- ctrl:
	default:
	}
}

func (a *App) ClearCompleted() error {
	return a.queue.ClearCompleted()
}

func (a *App) RetryFailed() error {
	return a.queue.RetryFailed()
}

func (a *App) SendPresetAssign(discType disk.DiscType, file, name string) {
	select {
	case a.presetAssignCh <- model.PresetAssignment{DiscType: discType, File: file, Name: name}:
	default:
	}
}

func (a *App) SendSettings(skipPrompt, defaultTranscode bool) {
	select {
	case a.settingsCh <- model.TranscodeSettingsMsg{SkipPrompt: skipPrompt, Default: defaultTranscode}:
	default:
	}
}

func (a *App) GetQueueItems() []*encode.QueueItem {
	return a.queue.GetAll()
}

func (a *App) GetConfig() *config.Config {
	return a.config
}

// ApplyAllSettings updates the live config struct so changes take effect without restart.
func (a *App) ApplyAllSettings(s config.AllSettings) {
	a.config.RawDir = s.RawDir
	a.config.EncodedDir = s.EncodedDir
	if len(s.Drives) == 1 {
		a.config.Drive.Path = s.Drives[0]
		a.config.Drive.Paths = nil
	} else if len(s.Drives) > 1 {
		a.config.Drive.Paths = s.Drives
		a.config.Drive.Path = ""
	}
	a.config.HandBrake.BinaryPath = s.HBBinary
	a.config.HandBrake.Threads = s.HBThreads
	a.config.HandBrake.BluRay.AudioLanguages = s.BlurayAudio
	a.config.HandBrake.BluRay.SubtitleLanguages = s.BluraySubtitle
	a.config.HandBrake.BluRay.AutoTranscode = s.AutoBluray
	a.config.HandBrake.DVD.AudioLanguages = s.DVDAudio
	a.config.HandBrake.DVD.SubtitleLanguages = s.DVDSubtitle
	a.config.HandBrake.DVD.AutoTranscode = s.AutoDVD
	a.config.HandBrake.UHD4K.AudioLanguages = s.UHD4KAudio
	a.config.HandBrake.UHD4K.SubtitleLanguages = s.UHD4KSubtitle
	a.config.HandBrake.UHD4K.AutoTranscode = s.AutoUHD4K
	a.config.MakeMKV.BinaryPath = s.MKVBinary
	a.config.Thresholds.MovieMinMinutes = s.MovieMinMins
	a.config.Thresholds.EpisodeMinMinutes = s.EpisodeMinMins
	a.config.Thresholds.MainFeatureSizeToleranceGB = s.SizeTolerance
	a.config.Transcode.SkipPrompt = s.SkipPrompt
	a.config.DiscordWebhook = s.DiscordWebhook
	a.config.NtfyURL = s.NtfyURL
	a.notifier = notify.NewMulti(
		notify.NewDiscordWebhook(s.DiscordWebhook),
		notify.NewNtfy(s.NtfyURL),
	)
	a.config.TMDB.Enabled = s.TMDBEnabled
	a.config.TMDB.APIKey = s.TMDBAPIKey
}

// --- Internal goroutines ---

func (a *App) startEncodingWorker(ctx context.Context, progressCh chan<- encode.ProgressUpdate, logCh chan<- string) {
	handbrake := encode.NewHandBrake(a.config)
	worker := encode.NewWorker(a.queue, handbrake, progressCh, a.workerControl, logCh)
	worker.Run(ctx)
}

func (a *App) startDetectors(ctx context.Context) <-chan disk.DetectedDisc {
	merged := make(chan disk.DetectedDisc, len(a.diskDetectors))
	var wg sync.WaitGroup

	for _, d := range a.diskDetectors {
		wg.Add(1)
		ch := d.Start(ctx)
		go func(ch <-chan disk.DetectedDisc) {
			defer wg.Done()
			for {
				select {
				case disc, ok := <-ch:
					if !ok {
						return
					}
					select {
					case merged <- disc:
					case <-ctx.Done():
						return
					}
				case <-ctx.Done():
					return
				}
			}
		}(ch)
	}

	go func() {
		wg.Wait()
		close(merged)
	}()

	return merged
}

func (a *App) checkAndPromptLicense(ctx context.Context, logCh chan<- string) {
	if makemkv.IsActivated() {
		return
	}

	a.emit("license:needed", map[string]interface{}{})

	select {
	case <-ctx.Done():
		return
	case key := <-a.licenseRespCh:
		if err := makemkv.SetKey(key); err != nil {
			logCh <- fmt.Sprintf("Failed to write MakeMKV key: %v", err)
			a.emit("error", map[string]interface{}{"error": fmt.Sprintf("failed to save MakeMKV key: %v", err)})
			return
		}
		logCh <- "MakeMKV license key saved to ~/.MakeMKV/settings.conf"
		a.emit("license:activated", map[string]interface{}{})
	}
}

func (a *App) handleDisks(ctx context.Context, diskCh <-chan disk.DetectedDisc, logCh chan<- string) {
	for {
		select {
		case <-ctx.Done():
			return
		case disc, ok := <-diskCh:
			if !ok {
				return
			}

			a.activeDrivesMu.Lock()
			if a.activeDrives[disc.Device] {
				a.activeDrivesMu.Unlock()
				logCh <- fmt.Sprintf("Drive %s is already being processed, ignoring duplicate detection", disc.Device)
				continue
			}
			a.activeDrives[disc.Device] = true
			a.activeDrivesMu.Unlock()

			go func(d disk.DetectedDisc) {
				defer func() {
					a.activeDrivesMu.Lock()
					delete(a.activeDrives, d.Device)
					a.activeDrivesMu.Unlock()
				}()
				a.processDisc(ctx, d, logCh)
			}(disc)
		}
	}
}

func (a *App) handleLogs(ctx context.Context, logCh <-chan string) {
	for {
		select {
		case <-ctx.Done():
			return
		case logLine := <-logCh:
			a.emit("log", map[string]interface{}{"line": logLine})
			if a.logFile != nil {
				fmt.Fprintln(a.logFile, logLine)
			}
		}
	}
}

func (a *App) handleEncodeProgress(ctx context.Context, progressCh <-chan encode.ProgressUpdate) {
	for {
		select {
		case <-ctx.Done():
			return
		case update := <-progressCh:
			if update.Done {
				a.emit("queue:update", map[string]interface{}{})
				continue
			}
			a.emit("encode:progress", map[string]interface{}{
				"itemID":   update.ItemID,
				"progress": update.Progress,
			})

			if update.Progress >= 100.0 {
				item := a.queue.GetCurrent()
				if item != nil {
					a.notifier.SendEncodeComplete(item.TitleName, item.DiscType.String())
					a.emit("encode:complete", map[string]interface{}{"itemID": item.ID})
				}
			}
		}
	}
}

func (a *App) handleScanRequests(ctx context.Context, logCh chan<- string) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.scanRequestCh:
			go a.scanForMissingEncodes(logCh)
		}
	}
}

func (a *App) handlePresetAssignments(ctx context.Context, logCh chan<- string) {
	for {
		select {
		case <-ctx.Done():
			return
		case assignment, ok := <-a.presetAssignCh:
			if !ok {
				return
			}
			switch assignment.DiscType {
			case disk.DiscTypeBluRay:
				a.config.HandBrake.BluRay.PresetFile = assignment.File
				a.config.HandBrake.BluRay.PresetName = assignment.Name
			case disk.DiscTypeDVD:
				a.config.HandBrake.DVD.PresetFile = assignment.File
				a.config.HandBrake.DVD.PresetName = assignment.Name
			case disk.DiscTypeUHD4K:
				a.config.HandBrake.UHD4K.PresetFile = assignment.File
				a.config.HandBrake.UHD4K.PresetName = assignment.Name
			}

			var discTypeName string
			switch assignment.DiscType {
			case disk.DiscTypeBluRay:
				discTypeName = "bluray"
			case disk.DiscTypeDVD:
				discTypeName = "dvd"
			case disk.DiscTypeUHD4K:
				discTypeName = "uhd4k"
			}

			if a.configPath == "" {
				continue
			}
			if err := setup.UpdateDiscTypePreset(a.configPath, discTypeName, assignment.File, assignment.Name); err != nil {
				logCh <- fmt.Sprintf("Failed to persist preset assignment: %v", err)
			} else {
				if assignment.File != "" {
					logCh <- fmt.Sprintf("Preset for %s set to %s", discTypeName, assignment.File)
				} else if assignment.Name != "" {
					logCh <- fmt.Sprintf("Preset for %s set to %s (built-in)", discTypeName, assignment.Name)
				} else {
					logCh <- fmt.Sprintf("Preset for %s cleared", discTypeName)
				}
			}
		}
	}
}

func (a *App) handleSettingsChanges(ctx context.Context, logCh chan<- string) {
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-a.settingsCh:
			if !ok {
				return
			}
			a.config.Transcode.SkipPrompt = msg.SkipPrompt
			a.config.Transcode.Default = msg.Default
			if a.configPath == "" {
				continue
			}
			if err := config.WriteTranscodeSettings(a.configPath, msg.SkipPrompt, msg.Default); err != nil {
				logCh <- fmt.Sprintf("Failed to save settings: %v", err)
			} else {
				logCh <- fmt.Sprintf("Settings saved: skip_prompt=%v default_transcode=%v", msg.SkipPrompt, msg.Default)
			}
		}
	}
}

func formatDuration(d time.Duration) string {
	hours := int(d.Hours())
	minutes := int(d.Minutes()) % 60
	seconds := int(d.Seconds()) % 60
	return fmt.Sprintf("%d:%02d:%02d", hours, minutes, seconds)
}

func formatSize(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	div, exp := int64(unit), 0
	for n := bytes / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(bytes)/float64(div), "KMGTPE"[exp])
}

func (a *App) processDisc(ctx context.Context, disc disk.DetectedDisc, logCh chan<- string) {
	ripCtx, cancelRip := context.WithCancel(ctx)
	defer cancelRip()

	manuallyCancelled := false

	go func() {
		for {
			select {
			case driveID := <-a.cancelRipCh:
				if driveID == disc.Device {
					manuallyCancelled = true
					cancelRip()
					disk.Eject(disc.Device)
					return
				}
				select {
				case a.cancelRipCh <- driveID:
				default:
				}
			case <-ripCtx.Done():
				return
			}
		}
	}()

	a.emit("disc:detected", map[string]interface{}{"driveID": disc.Device})

	// Scan first so we know the disc type before deciding whether to prompt.
	scanStatusCh := make(chan string, 10)
	scanProgressCh := make(chan float64, 10)
	go func() {
		for status := range scanStatusCh {
			a.emit("status", map[string]interface{}{"driveID": disc.Device, "status": "Scan: " + status})
		}
	}()
	go func() {
		for pct := range scanProgressCh {
			a.emit("rip:progress", map[string]interface{}{
				"driveID":      disc.Device,
				"progress":     pct,
				"currentTitle": 0,
				"totalTitles":  0,
			})
		}
	}()

	if !a.scanMu.TryLock() {
		a.emit("status", map[string]interface{}{"driveID": disc.Device, "status": "Waiting for other drive to finish scanning..."})
		a.scanMu.Lock()
	}

	scanResult, err := a.makemkvClient.ScanDisc(ripCtx, disc.Device, scanStatusCh, scanProgressCh)
	a.scanMu.Unlock()
	close(scanStatusCh)
	close(scanProgressCh)

	if err != nil {
		if ripCtx.Err() != nil {
			return
		}
		a.emit("error", map[string]interface{}{"driveID": disc.Device, "error": fmt.Sprintf("scan failed: %v", err)})
		if !manuallyCancelled {
			a.notifier.SendError("Disc Scan", err.Error())
		}
		return
	}

	disc.DiscType = mapDiscTypeString(scanResult.DiscType)
	disc.Name = disk.SanitizeFilename(scanResult.DiscName)

	a.emit("scan:complete", map[string]interface{}{
		"driveID":  disc.Device,
		"discName": scanResult.DiscName,
		"discType": disc.DiscType.String(),
	})

	// Decide: auto-transcode, rip-only, or show prompt.
	var discSel disk.DiscSelection
	discSel.Type = disc.DiscType

	var profile *config.HandBrakeProfile
	switch disc.DiscType {
	case disk.DiscTypeDVD:
		profile = &a.config.HandBrake.DVD
	case disk.DiscTypeUHD4K:
		profile = &a.config.HandBrake.UHD4K
	default:
		profile = &a.config.HandBrake.BluRay
	}

	if profile.AutoTranscode && profile.PresetFile != "" {
		discSel.Transcode = true
		discSel.PresetFile = profile.PresetFile
		logCh <- fmt.Sprintf("[%s] Auto-transcode: %s using preset %s", disc.Device, disc.DiscType.String(), profile.PresetFile)
	} else if a.config.Transcode.SkipPrompt {
		discSel.Transcode = false
		logCh <- fmt.Sprintf("[%s] Transcode prompt disabled; ripping only", disc.Device)
	} else {
		a.interactionMu.Lock()
		a.emit("disc:inserted", map[string]interface{}{"driveID": disc.Device})

		select {
		case <-ripCtx.Done():
			a.interactionMu.Unlock()
			return
		case resp := <-a.discTypeRespCh:
			discSel.Transcode = resp.Transcode
			discSel.PresetFile = resp.PresetFile
		}
		a.interactionMu.Unlock()
	}

	movieThreshold := time.Duration(a.config.Thresholds.MovieMinMinutes) * time.Minute
	episodeThreshold := time.Duration(a.config.Thresholds.EpisodeMinMinutes) * time.Minute
	selectedTitles := makemkv.SelectTitles(scanResult.Titles, movieThreshold, episodeThreshold, a.config.Thresholds.MainFeatureSizeToleranceGB)

	if len(selectedTitles) == 0 {
		uiTitles := make([]model.Title, len(scanResult.Titles))
		for i, t := range scanResult.Titles {
			uiTitles[i] = model.Title{
				ID:       t.ID,
				Name:     t.Name,
				Duration: formatDuration(t.Duration),
				Size:     formatSize(t.Size),
				Selected: false,
			}
		}

		a.interactionMu.Lock()
		a.emit("title:select", map[string]interface{}{
			"driveID": disc.Device,
			"titles":  uiTitles,
		})

		var selectedIDs []int
		select {
		case <-ripCtx.Done():
			a.interactionMu.Unlock()
			return
		case selectedIDs = <-a.titleSelectCh:
		}
		a.interactionMu.Unlock()

		if len(selectedIDs) == 0 {
			a.emit("error", map[string]interface{}{"driveID": disc.Device, "error": "no titles selected"})
			disk.Eject(disc.Device)
			return
		}

		selectedTitles = nil
		for _, id := range selectedIDs {
			for _, t := range scanResult.Titles {
				if t.ID == id {
					selectedTitles = append(selectedTitles, t)
					break
				}
			}
		}
	}

	folderName := disc.Name
	var movieInfo *tmdb.MovieInfo
	if a.tmdbClient != nil {
		a.emit("status", map[string]interface{}{"driveID": disc.Device, "status": "Looking up movie on TMDB..."})
		info, err := a.tmdbClient.GetMovieInfo(scanResult.DiscName)
		if err != nil {
			logCh <- fmt.Sprintf("[%s] TMDB lookup failed: %v (using disc name)", disc.Device, err)
		} else if info == nil {
			logCh <- fmt.Sprintf("[%s] No TMDB match found (using disc name)", disc.Device)
		} else {
			movieInfo = info
			folderName = disk.SanitizeFilename(info.FolderName)
			logCh <- fmt.Sprintf("[%s] TMDB match: %s -> %s", disc.Device, scanResult.DiscName, folderName)
			logCh <- fmt.Sprintf("[%s] TMDB URL: %s", disc.Device, info.WebURL)
		}
	}

	rawFolder := a.config.RawDir
	encodedFolder := a.config.EncodedDir

	if movieInfo != nil && a.tmdbClient != nil {
		a.emit("status", map[string]interface{}{"driveID": disc.Device, "status": "Downloading movie artwork from TMDB..."})
		if err := a.tmdbClient.DownloadMovieAssets(movieInfo, encodedFolder); err != nil {
			logCh <- fmt.Sprintf("[%s] Failed to download TMDB assets: %v", disc.Device, err)
		} else {
			logCh <- fmt.Sprintf("[%s] Downloaded movie artwork and info to encoded folder", disc.Device)
		}
	}

	rippedCount := 0
	for i, title := range selectedTitles {
		a.emit("status", map[string]interface{}{
			"driveID": disc.Device,
			"status":  fmt.Sprintf("Preparing to rip title %d of %d...", i+1, len(selectedTitles)),
		})

		a.emit("rip:progress", map[string]interface{}{
			"driveID":        disc.Device,
			"progress":       0,
			"currentTitle":   i + 1,
			"totalTitles":    len(selectedTitles),
			"sourceFileName": title.SourceFileName,
		})

		ripProgressCh := make(chan float64, 10)
		go func() {
			for progress := range ripProgressCh {
				a.emit("rip:progress", map[string]interface{}{
					"driveID":      disc.Device,
					"progress":     progress,
					"currentTitle": i + 1,
					"totalTitles":  len(selectedTitles),
				})
			}
		}()

		ripLogCh := make(chan string, 100)
		go func() {
			for line := range ripLogCh {
				if strings.HasPrefix(line, "STATUS: ") {
					status := strings.TrimPrefix(line, "STATUS: ")
					a.emit("status", map[string]interface{}{"driveID": disc.Device, "status": "Rip: " + status})
				}
				logCh <- fmt.Sprintf("[%s] %s", disc.Device, line)
			}
		}()

		ripStarted := time.Now()
		err := a.makemkvClient.RipTitle(ripCtx, disc.Device, title.ID, rawFolder, ripProgressCh, ripLogCh)
		close(ripProgressCh)
		close(ripLogCh)

		if err != nil {
			a.emit("error", map[string]interface{}{"driveID": disc.Device, "error": fmt.Sprintf("rip failed: %v", err)})
			if !manuallyCancelled {
				a.notifier.SendError("Disc Rip", err.Error())
			}
			continue
		}

		actualRawPath, err := findNewestMKVFile(rawFolder, ripStarted)
		if err != nil {
			a.emit("error", map[string]interface{}{"driveID": disc.Device, "error": fmt.Sprintf("could not find ripped file: %v", err)})
			continue
		}

		rippedCount++

		if !discSel.Transcode {
			logCh <- fmt.Sprintf("[%s] Skipping encoding for %s (rip-only selected)", disc.Device, filepath.Base(actualRawPath))
		} else {
			actualFilename := filepath.Base(actualRawPath)
			actualEncodedPath := filepath.Join(encodedFolder, actualFilename)

			presetLabel := strings.TrimSuffix(discSel.PresetFile, ".json")
			queueItem := &encode.QueueItem{
				ID:          uuid.New().String(),
				SourcePath:  actualRawPath,
				DestPath:    actualEncodedPath,
				DiscType:    disc.DiscType,
				DiscName:    scanResult.DiscName,
				TitleName:   title.Name,
				PresetFile:  discSel.PresetFile,
				PresetLabel: presetLabel,
				Status:      encode.StatusQueued,
				Progress:    0,
				CreatedAt:   time.Now(),
			}
			a.queue.Add(queueItem)
			a.emit("queue:update", map[string]interface{}{})
		}
	}

	if !manuallyCancelled && ripCtx.Err() == nil && rippedCount > 0 {
		a.emit("rip:complete", map[string]interface{}{"driveID": disc.Device})
		a.notifier.SendRipComplete(scanResult.DiscName, len(selectedTitles), disc.DiscType.String())
	}

	disk.Eject(disc.Device)
}

func getRunningPID(lockPath string) int {
	data, err := ioutil.ReadFile(lockPath)
	if err != nil {
		return 0
	}
	pidStr := strings.TrimSpace(string(data))
	pid, err := strconv.Atoi(pidStr)
	// A stale lock can carry our own PID after a container restart (PID 1 again).
	if err != nil || pid == os.Getpid() {
		return 0
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return 0
	}
	if err := process.Signal(syscall.Signal(0)); err != nil {
		return 0
	}
	return pid
}

func killProcess(pid int) error {
	process, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return process.Signal(syscall.SIGTERM)
}

func findNewestMKVFile(dir string, newerThan time.Time) (string, error) {
	files, err := ioutil.ReadDir(dir)
	if err != nil {
		return "", err
	}

	var newestFile string
	var newestTime time.Time

	for _, file := range files {
		if file.IsDir() {
			continue
		}
		if !strings.HasSuffix(strings.ToLower(file.Name()), ".mkv") {
			continue
		}
		if !file.ModTime().After(newerThan) {
			continue
		}
		fullPath := filepath.Join(dir, file.Name())
		if file.ModTime().After(newestTime) {
			newestTime = file.ModTime()
			newestFile = fullPath
		}
	}

	if newestFile == "" {
		return "", fmt.Errorf("no new MKV files found in %s", dir)
	}

	return newestFile, nil
}

func mapDiscTypeString(s string) disk.DiscType {
	lower := strings.ToLower(s)
	if strings.Contains(lower, "dvd") {
		return disk.DiscTypeDVD
	}
	if strings.Contains(lower, "uhd") || strings.Contains(lower, "4k") {
		return disk.DiscTypeUHD4K
	}
	return disk.DiscTypeBluRay
}

func (a *App) scanForMissingEncodes(logCh chan<- string) error {
	logCh <- "Scanning for raw files missing encoded versions..."

	rawFiles, err := ioutil.ReadDir(a.config.RawDir)
	if err != nil {
		return fmt.Errorf("failed to read raw_dir: %w", err)
	}

	addedCount := 0

	for _, rawFile := range rawFiles {
		if rawFile.IsDir() || !strings.HasSuffix(strings.ToLower(rawFile.Name()), ".mkv") {
			continue
		}

		sourcePath := filepath.Join(a.config.RawDir, rawFile.Name())
		destPath := filepath.Join(a.config.EncodedDir, rawFile.Name())

		if _, err := os.Stat(destPath); err == nil {
			continue
		}

		if a.queue.HasSourcePath(sourcePath) {
			continue
		}

		discType := disk.DiscTypeDVD
		if rawFile.Size() > 8*1024*1024*1024 {
			discType = disk.DiscTypeBluRay
		}

		item := &encode.QueueItem{
			ID:         uuid.New().String(),
			SourcePath: sourcePath,
			DestPath:   destPath,
			DiscType:   discType,
			DiscName:   rawFile.Name(),
			TitleName:  rawFile.Name(),
			Status:     encode.StatusQueued,
		}

		if err := a.queue.Add(item); err != nil {
			logCh <- fmt.Sprintf("Failed to add %s to queue: %v", rawFile.Name(), err)
			continue
		}

		logCh <- fmt.Sprintf("Added to queue: %s", rawFile.Name())
		addedCount++
	}

	if addedCount == 0 {
		logCh <- "No missing encodes found"
	} else {
		logCh <- fmt.Sprintf("Added %d item(s) to encoding queue", addedCount)
		a.emit("queue:update", map[string]interface{}{})
	}

	return nil
}
