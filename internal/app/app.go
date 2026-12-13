package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/library"
	"github.com/mmzim/mkvauto/internal/makemkv"
	"github.com/mmzim/mkvauto/internal/model"
	"github.com/mmzim/mkvauto/internal/network"
	"github.com/mmzim/mkvauto/internal/notify"
	"github.com/mmzim/mkvauto/internal/profile"
	"github.com/mmzim/mkvauto/internal/setup"
	"github.com/mmzim/mkvauto/internal/tmdb"
)

type App struct {
	config        *config.Config
	configPath    string
	queue         *encode.Queue
	makemkvClient *makemkv.Client
	notifier      notify.Notifier
	tmdbClient    *tmdb.Client
	workerControl chan encode.WorkerControl
	// encoder is this machine's HandBrake, once its encode worker runs.
	encoder         atomic.Pointer[encode.HandBrake]
	titleSelectCh   chan []int
	movieSelectCh   chan int
	artworkSelectCh chan model.ArtworkChoice
	overwriteCh     chan bool
	// sendOverwriteCh answers "send:exists" questions.
	sendOverwriteCh chan bool
	promptHoldCh    chan struct{}
	cancelRipCh     chan string
	scanRequestCh   chan struct{}
	licenseRespCh   chan string
	presetAssignCh  chan model.PresetAssignment
	settingsCh      chan model.TranscodeSettingsMsg
	activeDrives    map[string]bool
	logs            *logStore
	cluster         *cluster
	driveRipsMu     sync.Mutex
	// renameMu serializes movie renames: two edits of one movie at once
	// would race on its folder.
	renameMu  sync.Mutex
	driveRips map[string]*driveRip
	// rescanCh carries manual retries; they go through the same path as an
	// inserted disc, so they never block or duplicate a detector scan.
	rescanCh       chan disk.DetectedDisc
	activeDrivesMu sync.Mutex
	power          powerPlan
	update         updater
	vision         visionModel
	archiveTasks   archiveRunner
	// archiveIndex speeds up listing the target drive's movies.
	archiveIndex *library.ArchiveIndex
	// archiveArt fetches artwork for target drive movies with none.
	archiveArt archiveArt
	// targetSpaceCache keeps the target drive's last space answer.
	targetSpaceCache struct {
		mu   sync.Mutex
		root string
		at   time.Time
		stat diskStat
	}
	drivesMu      sync.Mutex
	drives        map[string]bool // connected optical drives (watchDrives)
	interactionMu sync.Mutex
	scanMu        sync.Mutex
	logFile       *os.File
	emit          func(string, interface{})
}

func New(cfg *config.Config, configPath string) (*App, error) {
	stateDir, err := stateDir()
	if err != nil {
		return nil, err
	}
	statePath := filepath.Join(stateDir, "queue.json")
	// Logins for network folders, readable by the user only.
	network.UseLoginFile(filepath.Join(stateDir, "network-logins.json"))

	return &App{
		config:        cfg,
		configPath:    configPath,
		queue:         encode.NewQueue(statePath),
		makemkvClient: makemkv.NewClient(cfg.MakeMKV.BinaryPath),
		notifier: notify.NewMulti(
			notify.NewDiscordWebhook(cfg.DiscordWebhook),
			notify.NewNtfy(cfg.NtfyURL),
		),
		tmdbClient:      newTMDBClient(cfg),
		workerControl:   make(chan encode.WorkerControl, 10),
		titleSelectCh:   make(chan []int, 1),
		movieSelectCh:   make(chan int, 1),
		artworkSelectCh: make(chan model.ArtworkChoice, 1),
		overwriteCh:     make(chan bool, 1),
		sendOverwriteCh: make(chan bool, 1),
		promptHoldCh:    make(chan struct{}, 1),
		cancelRipCh:     make(chan string, 1),
		scanRequestCh:   make(chan struct{}, 1),
		licenseRespCh:   make(chan string, 1),
		presetAssignCh:  make(chan model.PresetAssignment, 1),
		settingsCh:      make(chan model.TranscodeSettingsMsg, 1),
		activeDrives:    make(map[string]bool),
		drives:          make(map[string]bool),
		logs:            newLogStore(),
		cluster:         newCluster(filepath.Join(stateDir, "workers.json")),
		archiveIndex:    library.NewArchiveIndex(filepath.Join(stateDir, "archive-index.json")),
		driveRips:       map[string]*driveRip{},
		rescanCh:        make(chan disk.DetectedDisc, 1),
		emit:            func(string, interface{}) {},
		archiveTasks: archiveRunner{wake: make(chan struct{}, 1),
			path: filepath.Join(stateDir, "movie-tasks.json")},
	}, nil
}

// stateDir is ~/.mkvauto, where the queue, lock, log and workers live.
func stateDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("state directory: %w", err)
	}
	return filepath.Join(home, ".mkvauto"), nil
}

// Startup initialises the app and launches all background goroutines.
// emitFn is called to push events to the frontend (e.g. runtime.EventsEmit).
// It blocks until ctx is cancelled.
func (a *App) Startup(ctx context.Context, emitFn func(string, interface{})) error {
	a.emit = emitFn

	dir, err := stateDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create state directory: %w", err)
	}
	lockPath := filepath.Join(dir, "mkvauto.lock")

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
	a.logSystemProblems()

	logPath := filepath.Join(dir, "mkvauto.log")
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

	if network.IsRemote(a.config.RawDir) {
		resolved, err := network.Resolve(a.config.RawDir)
		if err != nil {
			return fmt.Errorf("could not mount raw_dir: %w", err)
		}
		fmt.Fprintf(logFile, "raw_dir %s → %s\n", a.config.RawDir, resolved)
		a.config.RawDir = resolved
	}
	if network.IsRemote(a.config.EncodedDir) {
		resolved, err := network.Resolve(a.config.EncodedDir)
		if err != nil {
			return fmt.Errorf("could not mount encoded_dir: %w", err)
		}
		fmt.Fprintf(logFile, "encoded_dir %s → %s\n", a.config.EncodedDir, resolved)
		a.config.EncodedDir = resolved
	}
	a.removeLeftovers()

	if a.config.RawDir != "" {
		if err := os.MkdirAll(a.config.RawDir, 0755); err != nil {
			return fmt.Errorf("failed to create raw_dir %s: %w", a.config.RawDir, err)
		}
	}
	if err := os.MkdirAll(a.config.EncodedDir, 0755); err != nil {
		return fmt.Errorf("failed to create encoded_dir %s: %w", a.config.EncodedDir, err)
	}

	progressCh := make(chan encode.ProgressUpdate, 10)
	logCh := make(chan string, 100)
	go a.startEncodingWorker(ctx, progressCh, logCh)

	diskCh := a.watchDrives(ctx)

	go a.checkAndPromptLicense(ctx, logCh)
	go a.watchUpdates(ctx)
	if err := a.cluster.load(); err != nil {
		a.recordLog(fmt.Sprintf("Could not read the worker list: %v", err))
	}
	if addr := a.WorkerListen(); addr != "" {
		go a.serveWorkers(ctx, addr)
	}
	go a.handleDisks(ctx, diskCh, logCh)
	go a.handleEncodeProgress(ctx, progressCh)
	go a.handleLogs(ctx, logCh)
	go a.handleScanRequests(ctx, logCh)
	go a.handlePresetAssignments(ctx, logCh)
	go a.handleSettingsChanges(ctx, logCh)
	go a.watchPower(ctx)
	a.archiveTasks.load()
	go a.runMovieTasks(ctx)

	<-ctx.Done()
	return nil
}

// --- Exported channel-write methods called by WailsApp ---

func (a *App) SendTitleSelection(titleIDs []int) {
	select {
	case a.titleSelectCh <- titleIDs:
	default:
	}
}

// SendMovieChoice answers a "tmdb:select" question; 0 means none match.
func (a *App) SendMovieChoice(movieID int) {
	select {
	case a.movieSelectCh <- movieID:
	default:
	}
}

// SendArtworkChoice answers an "artwork:select" question.
func (a *App) SendArtworkChoice(choice model.ArtworkChoice) {
	select {
	case a.artworkSelectCh <- choice:
	default:
	}
}

// InstallKeyDB saves a KEYDB.cfg for MakeMKV. Discs whose scan failed for
// lack of a key must be reinserted to be scanned again.
func (a *App) InstallKeyDB(data []byte) error {
	if err := makemkv.InstallKeyDB(data); err != nil {
		return err
	}
	path, _ := makemkv.KeyDBPath()
	a.recordLog("Installed MakeMKV key file " + path)
	return nil
}

// SaveLicense writes the MakeMKV registration key and wakes the startup
// license prompt if it is waiting. It works whether or not a prompt is up.
func (a *App) SaveLicense(key string) error {
	if err := makemkv.SetKey(key); err != nil {
		return err
	}
	select {
	case a.licenseRespCh <- key:
	default:
	}
	a.recordLog("MakeMKV license key saved to ~/.MakeMKV/settings.conf")
	a.emit("license:activated", map[string]interface{}{})
	return nil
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

// GetQueueItems returns the queue for the page. The settings' bulky parts
// (text subtitles, grain table) stay behind: the page does not show them
// and refetches the queue on every update.
func (a *App) GetQueueItems() []*encode.QueueItem {
	items := a.queue.GetAll()
	for index, item := range items {
		if item.Settings == nil ||
			len(item.Settings.TextSubtitles) == 0 && item.Settings.GrainTable == "" {
			continue
		}
		light := *item
		settings := *item.Settings
		settings.GrainTable = ""
		settings.GrainScenes = nil
		settings.TextSubtitles = make([]profile.TextSubtitle,
			len(item.Settings.TextSubtitles))
		for track, text := range item.Settings.TextSubtitles {
			text.SRT = ""
			settings.TextSubtitles[track] = text
		}
		light.Settings = &settings
		items[index] = &light
	}
	return items
}

// lib is the Jellyfin movie library under encoded_dir.
func (a *App) lib() *library.Library {
	return library.New(a.config.EncodedDir)
}

// removeLeftovers deletes what a killed session left in the movie
// folders: partial encodes and inspection work folders. It runs at start,
// before any encode or inspection.
func (a *App) removeLeftovers() {
	patterns := append([]string{encode.PartialPattern}, profile.WorkPatterns...)
	// The encode the previous session left running keeps its files.
	var running string
	if a.queue != nil {
		if item := a.queue.GetCurrent(); item != nil {
			running = encode.PartialPath(item.DestPath)
		}
	}
	movies := a.lib().Dir("")
	folders, err := os.ReadDir(movies)
	if err != nil {
		return // no library yet
	}
	for _, folder := range folders {
		if !folder.IsDir() {
			continue
		}
		dir := filepath.Join(movies, folder.Name())
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			for _, pattern := range patterns {
				if ok, _ := filepath.Match(pattern, entry.Name()); !ok {
					continue
				}
				path := filepath.Join(dir, entry.Name())
				if running != "" && strings.HasPrefix(path, running) {
					break
				}
				if err := os.RemoveAll(path); err != nil {
					a.recordLog(fmt.Sprintf("Could not remove leftover %s: %v", path, err))
				} else {
					a.recordLog("Removed leftover " + path)
				}
				break
			}
		}
	}
}

// GetRippedMovies lists the movie folders in the library (the Ripped list).
func (a *App) GetRippedMovies() ([]library.Movie, error) {
	return a.lib().Movies()
}

func (a *App) GetConfig() *config.Config {
	return a.config
}

// ApplyAllSettings updates the live config struct so changes take effect without restart.
func (a *App) ApplyAllSettings(s config.AllSettings) {
	a.config.RawDir = s.RawDir
	a.config.EncodedDir = s.EncodedDir
	a.config.HandBrake.BinaryPath = s.HBBinary
	a.config.HandBrake.Threads = s.HBThreads
	a.config.HandBrake.BluRay.AudioLanguages = s.BlurayAudio
	a.config.HandBrake.BluRay.SubtitleLanguages = s.BluraySubtitle
	a.config.HandBrake.DVD.AudioLanguages = s.DVDAudio
	a.config.HandBrake.DVD.SubtitleLanguages = s.DVDSubtitle
	a.config.HandBrake.UHD4K.AudioLanguages = s.UHD4KAudio
	a.config.HandBrake.UHD4K.SubtitleLanguages = s.UHD4KSubtitle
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
	a.tmdbClient = newTMDBClient(a.config)
	a.config.Subtitles = config.SubtitlesConfig{OCR: s.SubtitleOCR,
		Vision: s.Vision, VisionURL: s.VisionURL, VisionModel: s.VisionModel,
		VisionAPIKey: s.VisionAPIKey}
	a.config.HandBrake.Tuning = config.TuningConfig{Spots: s.TuningSpots,
		Passes: s.TuningPasses, Tolerance: s.TuningTolerance}
}

// newTMDBClient returns nil when TMDB lookups are off or have no key.
func newTMDBClient(cfg *config.Config) *tmdb.Client {
	if !cfg.TMDB.Enabled || cfg.TMDB.APIKey == "" {
		return nil
	}
	return tmdb.NewClient(cfg.TMDB.APIKey)
}

// --- Internal goroutines ---

func (a *App) startEncodingWorker(ctx context.Context, progressCh chan<- encode.ProgressUpdate, logCh chan<- string) {
	if a.config.HandBrake.NoLocalEncode {
		a.recordLog("This machine does not encode (handbrake.no_local_encode); encode workers take the jobs")
		if item := a.queue.GetCurrent(); item != nil {
			// An encode left running by the previous session is not
			// followed here: it starts over on a worker.
			if err := a.queue.Requeue(item.ID); err != nil {
				a.recordLog("Requeue " + item.ID + ": " + err.Error())
			}
		}
		return
	}
	handbrake := encode.NewHandBrake(a.config)
	handbrake.RunFile = a.queue.RunFile()
	handbrake.Step = a.encodeStep
	a.encoder.Store(handbrake)
	worker := encode.NewWorker(a.queue, handbrake, progressCh, a.workerControl, logCh)
	worker.TakeJobs = a.takesJobs
	worker.Detect = a.detectNext
	worker.EncodeFirst = a.localEncodeFirst
	worker.Finished = a.encodeFinished
	worker.Run(ctx)
}

// drivePollInterval is how often the drive list is read, so drives that
// are plugged in or out show up and go without a restart.
const drivePollInterval = 3 * time.Second

// watchDrives finds the optical drives (disk.Drives) and keeps finding
// them: each drive that appears gets a card and a disc detector, and one
// that is unplugged loses both. Discs from every drive arrive on the
// returned channel.
func (a *App) watchDrives(ctx context.Context) <-chan disk.DetectedDisc {
	merged := make(chan disk.DetectedDisc, 4)
	go func() {
		stops := map[string]context.CancelFunc{}
		update := func() {
			present := map[string]bool{}
			for _, device := range disk.Drives() {
				present[device] = true
				if stops[device] != nil {
					continue
				}
				driveCtx, stop := context.WithCancel(ctx)
				stops[device] = stop
				a.setDrive(device, true)
				a.recordLog(fmt.Sprintf("[%s] Drive found", device))
				a.emit("disc:detected", map[string]interface{}{"driveID": device})
				go forwardDiscs(driveCtx, disk.NewDetector(device).Start(driveCtx), merged)
			}
			for device, stop := range stops {
				if !present[device] {
					stop()
					delete(stops, device)
					a.setDrive(device, false)
					a.recordLog(fmt.Sprintf("[%s] Drive unplugged", device))
					a.emit("drive:removed", map[string]interface{}{"driveID": device})
				}
			}
		}
		update()
		ticker := time.NewTicker(drivePollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				update()
			}
		}
	}()
	return merged
}

// forwardDiscs passes one drive's discs on until its detector stops.
func forwardDiscs(ctx context.Context, from <-chan disk.DetectedDisc, to chan<- disk.DetectedDisc) {
	for disc := range from {
		select {
		case to <- disc:
		case <-ctx.Done():
			return
		}
	}
}

// setDrive records whether a drive is connected.
func (a *App) setDrive(device string, present bool) {
	a.drivesMu.Lock()
	defer a.drivesMu.Unlock()
	if present {
		a.drives[device] = true
	} else {
		delete(a.drives, device)
	}
}

// Drives lists the connected optical drives.
func (a *App) Drives() []string {
	a.drivesMu.Lock()
	defer a.drivesMu.Unlock()
	drives := make([]string, 0, len(a.drives))
	for device := range a.drives {
		drives = append(drives, device)
	}
	sort.Strings(drives)
	return drives
}

// hasDrive reports whether device is a connected optical drive; only those
// may be ejected or scanned on request.
func (a *App) hasDrive(device string) bool {
	a.drivesMu.Lock()
	defer a.drivesMu.Unlock()
	return a.drives[device]
}

func (a *App) checkAndPromptLicense(ctx context.Context, logCh chan<- string) {
	if makemkv.IsActivated() {
		return
	}

	a.emit("license:needed", map[string]interface{}{})

	select {
	case <-ctx.Done():
		return
	case <-a.licenseRespCh:
		// SaveLicense already wrote the key and told the frontend.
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
			if disc.Removed {
				a.discRemoved(disc.Device)
				continue
			}
			a.startDisc(ctx, disc, logCh)
		case disc := <-a.rescanCh:
			logCh <- fmt.Sprintf("[%s] Retrying scan", disc.Device)
			a.startDisc(ctx, disc, logCh)
		}
	}
}

// RetryScan scans the disc in device again, e.g. after a failed scan.
func (a *App) RetryScan(device string) error {
	if !a.hasDrive(device) {
		return fmt.Errorf("%s is not a connected drive", device)
	}
	if !disk.NewDetector(device).IsDiscPresent() {
		return fmt.Errorf("no disc in %s", device)
	}
	a.activeDrivesMu.Lock()
	busy := a.activeDrives[device]
	a.activeDrivesMu.Unlock()
	if busy {
		return fmt.Errorf("%s is already being scanned or ripped", device)
	}
	select {
	case a.rescanCh <- disk.DetectedDisc{Device: device}:
		return nil
	default:
		return fmt.Errorf("a retry is already pending")
	}
}

// startDisc processes a disc unless its drive is already being processed.
func (a *App) startDisc(ctx context.Context, disc disk.DetectedDisc, logCh chan<- string) {
	a.activeDrivesMu.Lock()
	if a.activeDrives[disc.Device] {
		a.activeDrivesMu.Unlock()
		logCh <- fmt.Sprintf("Drive %s is already being processed, ignoring duplicate detection", disc.Device)
		return
	}
	a.activeDrives[disc.Device] = true
	a.activeDrivesMu.Unlock()

	go func() {
		defer func() {
			a.activeDrivesMu.Lock()
			delete(a.activeDrives, disc.Device)
			a.activeDrivesMu.Unlock()
		}()
		a.processDisc(ctx, disc, logCh)
	}()
}

func (a *App) handleLogs(ctx context.Context, logCh <-chan string) {
	for {
		select {
		case <-ctx.Done():
			return
		case logLine := <-logCh:
			a.recordLog(logLine)
		}
	}
}

// recordLog stores a log line (for the per-card log popups), writes it to
// the log file and sends it to the page with its source.
func (a *App) recordLog(line string) {
	source := a.logs.add(line)
	a.emit("log", map[string]interface{}{"line": line, "source": source})
	if a.logFile != nil {
		fmt.Fprintln(a.logFile, line)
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
	a.logs.reset(disc.Device) // a drive's log covers its current disc
	ripCtx, cancelRip := context.WithCancel(ctx)
	defer cancelRip()

	// Set by the cancel goroutine, read here: atomic.
	var cancelled atomic.Bool
	// A cancelled drive goes back to waiting on the page once everything
	// for this disc has stopped.
	defer func() {
		if cancelled.Load() {
			a.emit("drive:reset", map[string]interface{}{"driveID": disc.Device, "status": "Cancelled"})
		}
	}()

	go func() {
		for {
			select {
			case driveID := <-a.cancelRipCh:
				if driveID == disc.Device {
					cancelled.Store(true)
					cancelRip()
					a.ejectDisc(disc.Device)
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
		notice := err.Error()
		var noTitles *makemkv.NoTitlesError
		if errors.As(err, &noTitles) && noTitles.KeyUnknown {
			keyDB, _ := makemkv.KeyDBPath()
			a.emit("keydb:needed", map[string]interface{}{
				"driveID":   disc.Device,
				"path":      keyDB,
				"sourceURL": makemkv.KeyDBSourceURL,
			})
			notice = fmt.Sprintf("MakeMKV has no decryption key for the disc in %s. "+
				"Download the latest keydb_eng.zip from FindVUK (%s), drop it on the "+
				"mkvauto page, then reinsert the disc.", disc.Device, makemkv.KeyDBSourceURL)
		}
		if !cancelled.Load() {
			a.notifier.SendError("Disc Scan", notice)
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

	// Every rip is queued for encoding. Whether it is encoded right away
	// is up to the workers: each one with auto encode on takes queued jobs
	// by itself. With no preset set for the disc type, the profile
	// selector picks the settings.
	discSel.Transcode = true
	discSel.PresetFile = profile.PresetFile
	if profile.PresetFile != "" {
		logCh <- fmt.Sprintf("[%s] Will queue the %s rip with preset %s", disc.Device, disc.DiscType.String(), profile.PresetFile)
	} else {
		logCh <- fmt.Sprintf("[%s] Will queue the rip; the profile selector picks the encoder settings", disc.Device)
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
		case selectedIDs = <-a.titleSelectCh:
		}
		// Close the question in every window and browser.
		a.emit("prompt:expired", map[string]interface{}{
			"driveID": disc.Device,
			"event":   "title:select",
		})
		a.interactionMu.Unlock()
		if ripCtx.Err() != nil {
			return
		}

		if len(selectedIDs) == 0 {
			a.emit("error", map[string]interface{}{"driveID": disc.Device, "error": "no titles selected"})
			a.ejectDisc(disc.Device)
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

	// Without a raw_dir the rip stages in a hidden folder inside the
	// library, so finished titles move into their movie folder with a
	// rename instead of a copy.
	rawFolder := a.config.RawDir
	if rawFolder == "" {
		rawFolder = a.config.EncodedDir
	}
	// The TMDB lookup runs first: a single match is taken at once, other
	// questions time out after a few seconds, and editing the drive card
	// settles the movie too (see driveRip). The duplicate check needs the
	// movie; the artwork question then runs while the disc rips.
	lookupCtx, cancelLookup := context.WithCancel(ripCtx)
	defer cancelLookup()
	movieState := a.startDriveRip(disc.Device, cancelLookup)
	defer a.endDriveRip(disc.Device, movieState)
	// Keep this disc's log in its movie folder for the Ripped card.
	defer func() { a.writeRipLog(disc.Device, movieState.placedFolder()) }()
	if tmdbClient := a.tmdbClient; tmdbClient != nil {
		go func() {
			found := a.fetchArtwork(lookupCtx, tmdbClient, disc.Device,
				scanResult.DiscName, logCh, movieState.identified)
			if discarded := movieState.lookupDone(found); discarded != "" {
				a.removeArtworkOnly(disc.Device, discarded)
			}
		}()
	} else {
		movieState.lookupDone(movieMatch{})
	}
	// awaitMovie is called when a ripped title is recorded; by then the
	// questions have usually been answered or timed out.
	awaitMovie := func() movieMatch { return movieState.await(ripCtx) }

	a.emit("status", map[string]interface{}{
		"driveID": disc.Device,
		"status":  "Identifying the movie...",
	})
	identity := movieState.awaitIdentity(ripCtx)
	if ripCtx.Err() != nil {
		return
	}
	overwrite, skip := a.askIfRippedBefore(ripCtx, disc.Device, scanResult.DiscName, identity, logCh)
	if ripCtx.Err() != nil {
		return
	}
	if skip {
		a.emit("rip:skipped", map[string]interface{}{
			"driveID": disc.Device,
			"status":  "Already ripped; kept the existing files",
		})
		a.ejectDisc(disc.Device)
		return
	}

	// MakeMKV writes into a folder of its own for this rip, so it can never
	// overwrite an earlier rip; finished titles are moved into the library.
	staging := filepath.Join(rawFolder, ".mkvauto-rip-"+uuid.New().String())
	if err := os.MkdirAll(staging, 0755); err != nil {
		a.emit("error", map[string]interface{}{"driveID": disc.Device, "error": fmt.Sprintf("cannot create rip folder: %v", err)})
		return
	}
	defer os.Remove(staging) // only removes it once it is empty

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
			"titleName":      title.Name,
		})

		ripProgressCh := make(chan float64, 10)
		go func() {
			for progress := range ripProgressCh {
				a.emit("rip:progress", map[string]interface{}{
					"driveID":      disc.Device,
					"progress":     progress,
					"currentTitle": i + 1,
					"totalTitles":  len(selectedTitles),
					"titleName":    title.Name,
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
		keepCtx, stopKeep := context.WithCancel(ctx)
		partial := keepPartial(keepCtx, staging,
			filepath.Join(rawFolder, ".partial-"+filepath.Base(staging)+".mkv"))
		err := a.makemkvClient.RipTitle(ripCtx, disc.Device, title.ID, staging, ripProgressCh, ripLogCh)
		close(ripProgressCh)
		close(ripLogCh)
		kept, keptSize := partial.finish(stopKeep, err != nil && !cancelled.Load(),
			filepath.Join(rawFolder, partialName(scanResult.DiscName)))
		if kept != "" {
			logCh <- fmt.Sprintf("[%s] Kept what was read of the failed rip: %s (%.1f GB; play it, or remux it with ffmpeg -c copy)",
				disc.Device, kept, float64(keptSize)/1e9)
		}

		if err != nil {
			if cancelled.Load() {
				return
			}
			a.emit("error", map[string]interface{}{"driveID": disc.Device, "error": fmt.Sprintf("rip failed: %v", err)})
			a.notifier.SendError("Disc Rip", err.Error())
			continue
		}

		ripped := filepath.Join(staging, title.OutputFileName)
		if title.OutputFileName == "" || !fileExists(ripped) {
			ripped, err = findNewestMKVFile(staging, ripStarted)
		}
		if err != nil {
			a.emit("error", map[string]interface{}{"driveID": disc.Device, "error": fmt.Sprintf("could not find ripped file: %v", err)})
			continue
		}

		// The movie folder is named after the TMDB movie, or the disc label.
		match := awaitMovie()
		name := match.folder
		if name == "" {
			name = library.LabelFolderName(scanResult.DiscName)
		}
		if rippedCount > 0 {
			// Further titles from the disc are extras of the movie.
			if dest, err := a.lib().AddExtra(name, ripped); err != nil {
				a.emit("error", map[string]interface{}{"driveID": disc.Device, "error": fmt.Sprintf("could not store %s: %v", title.OutputFileName, err)})
			} else {
				logCh <- fmt.Sprintf("[%s] Saved extra %s", disc.Device, dest)
			}
			rippedCount++
			continue
		}
		movie, err := a.lib().AddRaw(name, ripped, library.Info{
			DiscName:   scanResult.DiscName,
			DiscType:   disc.DiscType,
			Drive:      disc.Device,
			TitleName:  title.Name,
			MovieTitle: match.title,
			TMDBID:     match.tmdbID,
			RippedAt:   time.Now(),
		}, overwrite)
		if err != nil {
			a.emit("error", map[string]interface{}{"driveID": disc.Device, "error": fmt.Sprintf("could not store the rip: %v (it is still in %s)", err, staging)})
			continue
		}
		rippedCount++
		movieState.setPlaced(movie.ID)
		logCh <- fmt.Sprintf("[%s] Saved %s", disc.Device, movie.Path)
		a.emit("rips:update", map[string]interface{}{})

		if !discSel.Transcode {
			logCh <- fmt.Sprintf("[%s] Not encoding %s (auto encode off)", disc.Device, movie.ID)
		} else {
			a.queueEncode(movie, discSel.PresetFile)
		}
	}

	if !cancelled.Load() && ripCtx.Err() == nil && rippedCount > 0 {
		a.emit("rip:complete", map[string]interface{}{"driveID": disc.Device})
		a.notifier.SendRipComplete(scanResult.DiscName, len(selectedTitles), disc.DiscType.String())
	}

	a.ejectDisc(disc.Device)
}

// discRemoved puts an idle drive's card back to waiting once its disc is
// out. A drive still working on the disc reports through its own events.
func (a *App) discRemoved(device string) {
	a.activeDrivesMu.Lock()
	busy := a.activeDrives[device]
	a.activeDrivesMu.Unlock()
	if !busy {
		a.emit("drive:reset", map[string]interface{}{"driveID": device, "status": "No disc"})
	}
}

// ejectDisc opens a drive's tray, logging (not hiding) a failure.
func (a *App) ejectDisc(device string) {
	if err := disk.Eject(device); err != nil {
		a.recordLog(fmt.Sprintf("[%s] Could not eject: %v", device, err))
	}
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func getRunningPID(lockPath string) int {
	data, err := os.ReadFile(lockPath)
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
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}

	var newestFile string
	var newestTime time.Time

	for _, entry := range entries {
		if entry.IsDir() ||
			!strings.HasSuffix(strings.ToLower(entry.Name()), ".mkv") {
			continue
		}
		file, err := entry.Info()
		if err != nil || !file.ModTime().After(newerThan) {
			continue // gone since the listing, or older than the rip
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
	logCh <- "Looking for ripped movies without an encode..."
	missing, err := a.moviesMissingEncodes()
	if err != nil {
		return fmt.Errorf("failed to read the library: %w", err)
	}
	added := 0
	for _, movie := range missing {
		a.queueEncode(movie, a.presetFor(movie.DiscType))
		logCh <- fmt.Sprintf("Added to queue: %s", movie.ID)
		added++
	}
	if added == 0 {
		logCh <- "No missing encodes found"
	} else {
		logCh <- fmt.Sprintf("Added %d item(s) to encoding queue", added)
	}
	return nil
}
