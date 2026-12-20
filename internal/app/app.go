package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/detach"
	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/hub"
	"github.com/mmzim/mkvauto/internal/library"
	"github.com/mmzim/mkvauto/internal/logs"
	"github.com/mmzim/mkvauto/internal/makemkv"
	"github.com/mmzim/mkvauto/internal/model"
	"github.com/mmzim/mkvauto/internal/network"
	"github.com/mmzim/mkvauto/internal/notify"
	"github.com/mmzim/mkvauto/internal/profile"
	"github.com/mmzim/mkvauto/internal/tasks"
	"github.com/mmzim/mkvauto/internal/tmdb"
)

type App struct {
	settings   *config.Store
	configPath string
	queue      *encode.Queue
	// ripper reads discs; tests stand in for MakeMKV with a fake.
	ripper        ripper
	notifier      notify.Notifier
	tmdbClient    *tmdb.Client
	workerControl chan encode.WorkerControl
	// encoder is this machine's HandBrake, once its encode worker runs.
	encoder         atomic.Pointer[encode.HandBrake]
	titleSelectCh   chan []int
	movieSelectCh   chan int
	artworkSelectCh chan model.ArtworkChoice
	overwriteCh     chan bool
	tunePresetCh    chan string
	// sendOverwriteCh answers "send:exists" questions.
	sendOverwriteCh chan bool
	promptHoldCh    chan struct{}
	cancelRipCh     chan string
	scanRequestCh   chan struct{}
	licenseRespCh   chan string
	presetAssignCh  chan model.PresetAssignment
	activeDrives    map[string]bool
	logs            *logStore
	hub             *hub.Hub
	driveRipsMu     sync.Mutex
	// rips are the discs being ripped, by device (ripstate.go).
	ripsMu sync.Mutex
	rips   map[string]*discRip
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
	tasks          *tasks.Runner
	// recoveries are the damaged discs being or already recovered;
	// offers are failed rips whose disc is still in the drive, by device.
	recoveries recoveryStore
	offersMu   sync.Mutex
	offers     map[string]*RecoveryRecord
	// appCtx ends when the app does; set by Startup.
	appCtx context.Context
	// targetIndex speeds up listing the target drive's movies.
	targetIndex *library.TargetIndex
	// targetArt fetches artwork for target drive movies with none.
	targetArt targetArt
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
	// journal keeps the warnings and errors on disk for the problem report.
	journal *logs.Journal
	emit    func(string, interface{})
}

// New builds the app from its config; Startup starts its work.
func New(cfg *config.Config, configPath string) (*App, error) {
	stateDir, err := stateDir()
	if err != nil {
		return nil, err
	}
	statePath := filepath.Join(stateDir, "queue.json")
	// Logins for network folders, readable by the user only.
	network.UseLoginFile(filepath.Join(stateDir, "network-logins.json"))

	a := &App{
		settings:   config.NewStore(cfg),
		configPath: configPath,
		queue:      encode.NewQueue(statePath),
		ripper:     makemkv.NewClient(cfg.MakeMKV.BinaryPath),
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
		tunePresetCh:    make(chan string, 1),
		sendOverwriteCh: make(chan bool, 1),
		promptHoldCh:    make(chan struct{}, 1),
		cancelRipCh:     make(chan string, 1),
		scanRequestCh:   make(chan struct{}, 1),
		licenseRespCh:   make(chan string, 1),
		presetAssignCh:  make(chan model.PresetAssignment, 1),
		activeDrives:    make(map[string]bool),
		drives:          make(map[string]bool),
		logs:            newLogStore(),
		targetIndex:     library.NewTargetIndex(filepath.Join(stateDir, "archive-index.json")),
		driveRips:       map[string]*driveRip{},
		rescanCh:        make(chan disk.DetectedDisc, 1),
		emit:            func(string, interface{}) {},
	}
	a.hub = a.newHub(filepath.Join(stateDir, "workers.json"))
	a.tasks = a.newTasks(filepath.Join(stateDir, "movie-tasks.json"))
	return a, nil
}

// stateDir is ~/.mkvauto, where the queue, lock, log and workers live.
// runCtx is the app's context, or a background one before it starts.
func (a *App) runCtx() context.Context {
	if a.appCtx != nil {
		return a.appCtx
	}
	return context.Background()
}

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
	a.appCtx = ctx

	dir, err := stateDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create state directory: %w", err)
	}
	unlock, err := lockInstance(filepath.Join(dir, "mkvauto.lock"))
	if err != nil {
		return err
	}
	defer unlock()

	if err := a.queue.LoadState(); err != nil {
		return fmt.Errorf("failed to load queue state: %w", err)
	}
	a.logSystemProblems()

	logFile, err := openSessionLog(dir)
	if err != nil {
		return err
	}
	defer logFile.Close()
	a.logFile = logFile
	a.journal = logs.NewJournal(filepath.Join(dir, errorsFile), 512<<10)
	profile.SetCandidatesFile(filepath.Join(dir, "knowledge-candidates.jsonl"))
	profile.SetCalibrationFile(filepath.Join(dir, "size-calibration.jsonl"))
	profile.SetClipsDir(a.cfg().ClipsDir)
	fmt.Fprintf(logFile, "=== Session started at %s ===\n", time.Now().Format(time.RFC3339))

	if err := a.mountFolders(logFile); err != nil {
		return err
	}
	a.removeLeftovers()
	if err := a.makeFolders(); err != nil {
		return err
	}
	a.launchWork(ctx, dir)

	<-ctx.Done()
	// Quitting ends the rips (an update restart detached them first).
	a.ripper.Shutdown()
	return nil
}

// lockInstance takes the single-instance lock file at path, ending the
// instance that holds it (a stale file is replaced). The returned function
// gives the lock up.
func lockInstance(path string) (unlock func(), err error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if os.IsExist(err) {
		if pid := getRunningPID(path); pid != 0 {
			if err := killProcess(pid); err != nil {
				return nil, fmt.Errorf("another instance is running (PID %d)", pid)
			}
			time.Sleep(500 * time.Millisecond)
		}
		os.Remove(path)
		file, err = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to create lock file: %w", err)
	}
	fmt.Fprintf(file, "%d\n", os.Getpid())
	return func() {
		file.Close()
		os.Remove(path)
	}, nil
}

// mountFolders mounts the configured network folders and turns network
// addresses of raw_dir and encoded_dir into their local paths.
func (a *App) mountFolders(logFile io.Writer) error {
	for _, mount := range a.cfg().Mounts {
		fmt.Fprintf(logFile, "Mounting %s %s → %s\n", mount.Type, mount.URI, mount.MountPoint)
		if err := network.EnsureMounted(mount); err != nil {
			fmt.Fprintf(logFile, "WARNING: mount failed: %v\n", err)
		}
	}
	cfg := a.cfg()
	rawDir, err := resolveFolder("raw_dir", cfg.RawDir, logFile)
	if err != nil {
		return err
	}
	encodedDir, err := resolveFolder("encoded_dir", cfg.EncodedDir, logFile)
	if err != nil {
		return err
	}
	a.UpdateConfig(func(c *config.Config) { c.RawDir, c.EncodedDir = rawDir, encodedDir })
	return nil
}

// resolveFolder is the local path of a folder that may be a network
// address; name says which setting it is, for the log.
func resolveFolder(name, path string, logFile io.Writer) (string, error) {
	if !network.IsRemote(path) {
		return path, nil
	}
	resolved, err := network.Resolve(path)
	if err != nil {
		return "", fmt.Errorf("could not mount %s: %w", name, err)
	}
	fmt.Fprintf(logFile, "%s %s → %s\n", name, path, resolved)
	return resolved, nil
}

// makeFolders creates the rip staging folder and the library.
func (a *App) makeFolders() error {
	if a.cfg().RawDir != "" {
		if err := os.MkdirAll(a.cfg().RawDir, 0755); err != nil {
			return fmt.Errorf("failed to create raw_dir %s: %w", a.cfg().RawDir, err)
		}
	}
	if err := os.MkdirAll(a.cfg().EncodedDir, 0755); err != nil {
		return fmt.Errorf("failed to create encoded_dir %s: %w", a.cfg().EncodedDir, err)
	}
	return nil
}

// launchWork starts every background job of the app; dir is its state
// folder.
func (a *App) launchWork(ctx context.Context, dir string) {
	progressCh := make(chan encode.ProgressUpdate, 10)
	logCh := make(chan logs.Entry, 100)
	go a.startEncodingWorker(ctx, progressCh, logCh)

	a.adoptRips(ctx, logCh)
	diskCh := a.watchDrives(ctx)

	go a.checkAndPromptLicense(ctx, logCh)
	go a.watchUpdates(ctx)
	if err := a.hub.Load(); err != nil {
		a.recordLog(logs.Errorf("", "Could not read the worker list: %v", err))
	}
	if addr := a.WorkerListen(); addr != "" {
		go a.hub.Serve(ctx, addr)
	}
	go a.handleDisks(ctx, diskCh, logCh)
	go a.handleEncodeProgress(ctx, progressCh)
	go a.handleLogs(ctx, logCh)
	go a.handleScanRequests(ctx, logCh)
	go a.handlePresetAssignments(ctx, logCh)
	go a.watchPower(ctx)
	a.tasks.Load()
	go a.tasks.Run(ctx)
	a.recoveries.path = filepath.Join(dir, "recovery.json")
	go a.resumeRecoveries(ctx)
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
	a.recordLog(logs.Infof("", "Installed MakeMKV key file %s", path))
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
	a.recordLog(logs.Infof("", "MakeMKV license key saved to ~/.MakeMKV/settings.conf"))
	a.emit("license:activated", map[string]interface{}{})
	return nil
}

// SendCancelRip asks the rip on a drive to stop.
func (a *App) SendCancelRip(driveID string) {
	select {
	case a.cancelRipCh <- driveID:
	default:
	}
}

// SendScanRequest asks every drive to be scanned again.
func (a *App) SendScanRequest() {
	select {
	case a.scanRequestCh <- struct{}{}:
	default:
	}
}

// SendWorkerControl pauses, resumes or stops this machine's encoder.
func (a *App) SendWorkerControl(ctrl encode.WorkerControl) {
	select {
	case a.workerControl <- ctrl:
	default:
	}
}

// SendPresetAssign sets the HandBrake preset of a disc type and saves it.
func (a *App) SendPresetAssign(discType disk.DiscType, file, name string) {
	select {
	case a.presetAssignCh <- model.PresetAssignment{DiscType: discType, File: file, Name: name}:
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
	return library.New(a.cfg().EncodedDir)
}

// removeLeftoversIn deletes the files of dir that match a pattern, except
// the partial encode that is running.
func (a *App) removeLeftoversIn(dir string, patterns []string, running string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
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
				a.recordLog(logs.Errorf("", "Could not remove leftover %s: %v", path, err))
			} else {
				a.recordLog(logs.Infof("", "Removed leftover %s", path))
			}
			break
		}
	}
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
		// The extras are encoded in their own folders (extras/ holds the
		// partial encodes, the hidden raw folder the inspection files).
		for _, where := range []string{dir, filepath.Join(dir, "extras"),
			filepath.Join(dir, ".raw-extras")} {
			a.removeLeftoversIn(where, patterns, running)
		}
	}
}

// GetRippedMovies lists the movie folders in the library (the Ripped list).
func (a *App) GetRippedMovies() ([]library.Movie, error) {
	movies, err := a.lib().Movies()
	if err != nil {
		return nil, err
	}
	ripping := a.rippingFolders()
	for i := range movies {
		movies[i].Ripping = ripping[movies[i].ID]
		_, err := os.Stat(profile.ClipsPath(movies[i].ID))
		movies[i].Clips = err == nil
	}
	return movies, nil
}

// rippingFolders are the movie folders of discs still being ripped.
func (a *App) rippingFolders() map[string]bool {
	a.driveRipsMu.Lock()
	defer a.driveRipsMu.Unlock()
	folders := map[string]bool{}
	for _, rip := range a.driveRips {
		if folder := rip.placedFolder(); folder != "" {
			folders[folder] = true
		}
	}
	return folders
}

// GetConfig is the live config: a snapshot that must not be changed.
func (a *App) GetConfig() *config.Config {
	return a.cfg()
}

// cfg is the config snapshot a job reads when it starts.
func (a *App) cfg() *config.Config {
	return a.settings.Get()
}

// jobs is the registry of the detached processes (encodes, uploads,
// recoveries) that outlive a restart of the app.
func (a *App) jobs() *detach.Registry {
	return a.queue.Jobs()
}

// UpdateConfig publishes a changed copy of the live config.
func (a *App) UpdateConfig(change func(*config.Config)) {
	a.settings.Update(change)
}

// ApplyAllSettings publishes the saved settings as the live config; jobs
// that already started keep the snapshot they took.
func (a *App) ApplyAllSettings(s config.AllSettings) {
	a.settings.Update(func(c *config.Config) {
		c.RawDir = s.RawDir
		c.EncodedDir = s.EncodedDir
		c.Recovery = config.RecoveryConfig{Dir: s.RecoveryDir,
			RetryMinutes: s.RecoveryRetryMinutes, Auto: s.RecoveryAuto}
		c.HandBrake.BinaryPath = s.HBBinary
		c.HandBrake.Threads = s.HBThreads
		c.HandBrake.BluRay.AudioLanguages = s.BlurayAudio
		c.HandBrake.BluRay.SubtitleLanguages = s.BluraySubtitle
		c.HandBrake.DVD.AudioLanguages = s.DVDAudio
		c.HandBrake.DVD.SubtitleLanguages = s.DVDSubtitle
		c.HandBrake.UHD4K.AudioLanguages = s.UHD4KAudio
		c.HandBrake.UHD4K.SubtitleLanguages = s.UHD4KSubtitle
		c.MakeMKV.BinaryPath = s.MKVBinary
		c.Thresholds.MovieMinMinutes = s.MovieMinMins
		c.Thresholds.EpisodeMinMinutes = s.EpisodeMinMins
		c.Thresholds.MainFeatureSizeToleranceGB = s.SizeTolerance
		c.DiscordWebhook = s.DiscordWebhook
		c.NtfyURL = s.NtfyURL
		c.TMDB.Enabled = s.TMDBEnabled
		c.TMDB.APIKey = s.TMDBAPIKey
		c.Subtitles = config.SubtitlesConfig{OCR: s.SubtitleOCR,
			Vision: s.Vision, VisionURL: s.VisionURL, VisionModel: s.VisionModel,
			VisionAPIKey: s.VisionAPIKey}
		c.ClipsDir = s.ClipsDir
		c.HandBrake.TunePipeline = s.TunePipeline
		c.HandBrake.TunePreset = s.TunePreset
		c.HandBrake.TuneParallel = s.TuneParallel
		c.HandBrake.Tuning = config.TuningConfig{Spots: s.TuningSpots,
			Passes: s.TuningPasses, Tolerance: s.TuningTolerance,
			Attempts: s.TuningAttempts, VMAFMean: s.TuningVMAFMean,
			VMAFLow: s.TuningVMAFLow, CambiMargin: s.TuningCambiMargin,
			DetailLoss: s.TuningDetailLoss, Softness: s.TuningSoftness,
			MinSaving: s.TuningMinSaving,
			CapHours:  s.TuningCapHours, TargetHours: s.TuningTargetHours}
	})
	profile.SetClipsDir(s.ClipsDir)
	a.notifier = notify.NewMulti(
		notify.NewDiscordWebhook(s.DiscordWebhook),
		notify.NewNtfy(s.NtfyURL),
	)
	a.tmdbClient = newTMDBClient(a.cfg())
}

// newTMDBClient returns nil when TMDB lookups are off or have no key.
func newTMDBClient(cfg *config.Config) *tmdb.Client {
	if !cfg.TMDB.Enabled || cfg.TMDB.APIKey == "" {
		return nil
	}
	return tmdb.NewClient(cfg.TMDB.APIKey)
}

// --- Internal goroutines ---

func (a *App) startEncodingWorker(ctx context.Context, progressCh chan<- encode.ProgressUpdate, logCh chan<- logs.Entry) {
	if a.cfg().HandBrake.NoLocalEncode {
		a.recordLog(logs.Infof("", "This machine does not encode (handbrake.no_local_encode); encode workers take the jobs"))
		if item := a.queue.GetCurrent(); item != nil {
			// An encode left running by the previous session is not
			// followed here: it starts over on a worker.
			if err := a.queue.Requeue(item.ID); err != nil {
				a.recordLog(logs.Errorf("encode:"+item.ID, "Requeue: %v", err))
			}
		}
		return
	}
	handbrake := encode.NewLiveHandBrake(a.settings)
	handbrake.Jobs = a.queue.Jobs()
	handbrake.Step = a.encodeStep
	a.encoder.Store(handbrake)
	worker := encode.NewWorker(a.queue, handbrake, progressCh, a.workerControl, logCh)
	worker.TakeJobs = a.takesJobs
	worker.Detect = a.detectNext
	worker.Tuned = a.encodeTuned
	worker.EncodeFirst = a.hub.LocalEncodeFirst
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
				a.recordLog(logs.Infof(device, "Drive found"))
				a.emit("disc:detected", map[string]interface{}{"driveID": device})
				go forwardDiscs(driveCtx, disk.NewDetector(device).Start(driveCtx), merged)
			}
			for device, stop := range stops {
				if !present[device] {
					stop()
					delete(stops, device)
					a.setDrive(device, false)
					a.recordLog(logs.Infof(device, "Drive unplugged"))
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

func (a *App) checkAndPromptLicense(ctx context.Context, logCh chan<- logs.Entry) {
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

func (a *App) handleDisks(ctx context.Context, diskCh <-chan disk.DetectedDisc, logCh chan<- logs.Entry) {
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
			logCh <- logs.Infof(disc.Device, "Retrying scan")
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
func (a *App) startDisc(ctx context.Context, disc disk.DetectedDisc, logCh chan<- logs.Entry) {
	a.activeDrivesMu.Lock()
	if a.activeDrives[disc.Device] {
		a.activeDrivesMu.Unlock()
		logCh <- logs.Infof("", "Drive %s is already being processed, ignoring duplicate detection", disc.Device)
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

func (a *App) handleLogs(ctx context.Context, logCh <-chan logs.Entry) {
	for {
		select {
		case <-ctx.Done():
			return
		case logLine := <-logCh:
			a.recordLog(logLine)
		}
	}
}

// recordLog stores an entry (for the per-card log popups), writes it to
// the log file and sends it to the page.
func (a *App) recordLog(entry logs.Entry) {
	if entry.Time.IsZero() {
		entry.Time = time.Now()
	}
	a.logs.add(entry)
	a.emit("log", entry)
	if a.logFile != nil {
		fmt.Fprintln(a.logFile, entry.Line())
	}
	if a.journal != nil {
		if err := a.journal.Append(entry); err != nil && a.logFile != nil {
			fmt.Fprintf(a.logFile, "could not journal an error: %v\n", err)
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

func (a *App) handleScanRequests(ctx context.Context, logCh chan<- logs.Entry) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.scanRequestCh:
			go a.scanForMissingEncodes(logCh)
		}
	}
}

func (a *App) handlePresetAssignments(ctx context.Context, logCh chan<- logs.Entry) {
	for {
		select {
		case <-ctx.Done():
			return
		case assignment, ok := <-a.presetAssignCh:
			if !ok {
				return
			}
			a.settings.Update(func(c *config.Config) {
				switch assignment.DiscType {
				case disk.DiscTypeBluRay:
					c.HandBrake.BluRay.PresetFile = assignment.File
					c.HandBrake.BluRay.PresetName = assignment.Name
				case disk.DiscTypeDVD:
					c.HandBrake.DVD.PresetFile = assignment.File
					c.HandBrake.DVD.PresetName = assignment.Name
				case disk.DiscTypeUHD4K:
					c.HandBrake.UHD4K.PresetFile = assignment.File
					c.HandBrake.UHD4K.PresetName = assignment.Name
				}
			})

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
			if err := config.WriteDiscTypePreset(a.configPath, discTypeName, assignment.File, assignment.Name); err != nil {
				logCh <- logs.Errorf("", "Failed to persist preset assignment: %v", err)
			} else {
				if assignment.File != "" {
					logCh <- logs.Infof("", "Preset for %s set to %s", discTypeName, assignment.File)
				} else if assignment.Name != "" {
					logCh <- logs.Infof("", "Preset for %s set to %s (built-in)", discTypeName, assignment.Name)
				} else {
					logCh <- logs.Infof("", "Preset for %s cleared", discTypeName)
				}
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
		a.recordLog(logs.Errorf(device, "Could not eject: %v", err))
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

func (a *App) scanForMissingEncodes(logCh chan<- logs.Entry) error {
	logCh <- logs.Infof("", "Looking for ripped movies without an encode...")
	missing, err := a.moviesMissingEncodes()
	if err != nil {
		return fmt.Errorf("failed to read the library: %w", err)
	}
	added := 0
	for _, movie := range missing {
		a.queueEncode(movie, a.presetFor(movie.DiscType))
		logCh <- logs.Infof("", "Added to queue: %s", movie.ID)
		added++
	}
	if added == 0 {
		logCh <- logs.Infof("", "No missing encodes found")
	} else {
		logCh <- logs.Infof("", "Added %d item(s) to encoding queue", added)
	}
	return nil
}
