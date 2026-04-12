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

	tea "github.com/charmbracelet/bubbletea"
	"github.com/google/uuid"
	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/makemkv"
	"github.com/mmzim/mkvauto/internal/network"
	"github.com/mmzim/mkvauto/internal/notify"
	"github.com/mmzim/mkvauto/internal/setup"
	"github.com/mmzim/mkvauto/internal/tmdb"
	"github.com/mmzim/mkvauto/internal/ui"
)

type App struct {
	config           *config.Config
	configPath       string
	queue            *encode.Queue
	makemkvClient    *makemkv.Client
	diskDetectors    []*disk.Detector
	notifier         *notify.DiscordWebhook
	tmdbClient       *tmdb.Client
	workerControl    chan encode.WorkerControl
	titleSelectionCh chan []int
	cancelRipCh      chan string // sends DriveID of the drive to cancel
	scanRequestCh    chan struct{}
	discTypeRespCh   chan disk.DiscSelection
	licenseRespCh    chan string
	presetAssignCh   chan ui.PresetAssignment
	settingsCh       chan ui.TranscodeSettingsMsg
	activeDrives     map[string]bool // Drives currently being processed
	activeDrivesMu   sync.Mutex
	interactionMu    sync.Mutex // Serializes user-interaction steps (disc type, title select)
	scanMu           sync.Mutex // Serializes makemkvcon scan (info) invocations — prevents concurrent scans from interfering
	program          *tea.Program
	logFile          *os.File
}

func New(cfg *config.Config, configPath string) *App {
	// Create queue state directory
	homeDir, _ := os.UserHomeDir()
	stateDir := filepath.Join(homeDir, ".mkvauto")
	statePath := filepath.Join(stateDir, "queue.json")

	// Initialize TMDB client if enabled
	var tmdbClient *tmdb.Client
	if cfg.TMDB.Enabled && cfg.TMDB.APIKey != "" {
		tmdbClient = tmdb.NewClient(cfg.TMDB.APIKey)
	}

	// Create one detector per configured drive
	var detectors []*disk.Detector
	for _, path := range cfg.Drive.GetPaths() {
		detectors = append(detectors, disk.NewDetector(path))
	}

	return &App{
		config:           cfg,
		configPath:       configPath,
		queue:            encode.NewQueue(statePath),
		makemkvClient:    makemkv.NewClient(cfg.MakeMKV.BinaryPath),
		diskDetectors:    detectors,
		notifier:         notify.NewDiscordWebhook(cfg.DiscordWebhook),
		tmdbClient:       tmdbClient,
		workerControl:    make(chan encode.WorkerControl, 10),
		titleSelectionCh: make(chan []int, 1),
		cancelRipCh:      make(chan string, 1),
		scanRequestCh:    make(chan struct{}, 1),
		discTypeRespCh:   make(chan disk.DiscSelection, 1),
		licenseRespCh:    make(chan string, 1),
		presetAssignCh:   make(chan ui.PresetAssignment, 1),
		settingsCh:       make(chan ui.TranscodeSettingsMsg, 1),
		activeDrives:     make(map[string]bool),
	}
}

func (a *App) Run() error {
	// Create lock file to prevent multiple instances
	homeDir, _ := os.UserHomeDir()
	lockPath := filepath.Join(homeDir, ".mkvauto", "mkvauto.lock")
	os.MkdirAll(filepath.Dir(lockPath), 0755)

	// Try to create lock file
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		if os.IsExist(err) {
			// Lock file exists, check if process is still running
			if pid := getRunningPID(lockPath); pid != 0 {
				fmt.Printf("\nAnother instance of mkvauto is already running (PID %d).\n", pid)
				fmt.Print("Do you want to close it? [Y/n]: ")
				var response string
				fmt.Scanln(&response)
				response = strings.ToLower(strings.TrimSpace(response))
				if response != "" && response != "y" && response != "yes" {
					return fmt.Errorf("another instance is running")
				}
				fmt.Println("Closing other instance...")
				if err := killProcess(pid); err != nil {
					fmt.Printf("Warning: could not close other instance: %v\n", err)
				}
				// Wait briefly for process to exit
				time.Sleep(500 * time.Millisecond)
			}
			// Remove lock file and try again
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

	// Write PID to lock file
	fmt.Fprintf(lockFile, "%d\n", os.Getpid())

	// Load queue state from disk
	if err := a.queue.LoadState(); err != nil {
		return fmt.Errorf("failed to load queue state: %w", err)
	}

	// Create log file (truncate existing)
	logPath := filepath.Join(homeDir, ".mkvauto", "mkvauto.log")
	os.MkdirAll(filepath.Dir(logPath), 0755)

	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return fmt.Errorf("failed to open log file: %w", err)
	}
	defer logFile.Close()
	a.logFile = logFile

	// Write session start marker
	fmt.Fprintf(logFile, "=== Session started at %s ===\n", time.Now().Format(time.RFC3339))

	// Mount any configured network drives
	for _, mount := range a.config.Mounts {
		fmt.Fprintf(logFile, "Mounting %s %s → %s\n", mount.Type, mount.URI, mount.MountPoint)
		if err := network.EnsureMounted(mount); err != nil {
			fmt.Fprintf(logFile, "WARNING: mount failed: %v\n", err)
			fmt.Printf("Warning: could not mount %s: %v\n", mount.URI, err)
		}
	}

	// Resolve smb:// URIs in raw_dir / encoded_dir via GVFS (gio mount, no root needed)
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

	// Ensure output directories exist (after mounts, so network paths are accessible)
	if err := os.MkdirAll(a.config.RawDir, 0755); err != nil {
		return fmt.Errorf("failed to create raw_dir %s: %w", a.config.RawDir, err)
	}
	if err := os.MkdirAll(a.config.EncodedDir, 0755); err != nil {
		return fmt.Errorf("failed to create encoded_dir %s: %w", a.config.EncodedDir, err)
	}

	// Create context for goroutines
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Start encoding worker
	progressCh := make(chan encode.ProgressUpdate, 10)
	logCh := make(chan string, 100)
	go a.startEncodingWorker(ctx, progressCh, logCh)

	// Start all disk detectors and merge their channels
	diskCh := a.startDetectors(ctx)

	// Build initial preset assignments from config
	presetOpts := ui.PresetOptions{
		ConfigPath: a.configPath,
		HBBinary:   a.config.HandBrake.BinaryPath,
		// Indexed by disk.DiscType iota: DVD=0, BluRay=1, UHD4K=2
		Assignments: [3]ui.PresetInfo{
			{File: a.config.HandBrake.DVD.PresetFile, Name: a.config.HandBrake.DVD.PresetName},
			{File: a.config.HandBrake.BluRay.PresetFile, Name: a.config.HandBrake.BluRay.PresetName},
			{File: a.config.HandBrake.UHD4K.PresetFile, Name: a.config.HandBrake.UHD4K.PresetName},
		},
		AssignCh: a.presetAssignCh,
	}

	transcodeOpts := ui.TranscodeOptions{
		SkipPrompt: a.config.Transcode.SkipPrompt,
		Default:    a.config.Transcode.Default,
		Ch:         a.settingsCh,
	}

	// Initialize TUI
	model := ui.NewModel(a.queue, a.workerControl, a.titleSelectionCh, a.config.RawDir, a.cancelRipCh, a.scanRequestCh, a.discTypeRespCh, a.licenseRespCh, presetOpts, transcodeOpts)
	a.program = tea.NewProgram(model, tea.WithAltScreen())

	// Emit startup cards for all configured drives so they appear immediately.
	go func() {
		for _, path := range a.config.Drive.GetPaths() {
			a.program.Send(ui.DiscDetectedMsg{DriveID: path})
		}
	}()

	// Start background goroutines
	go a.checkAndPromptLicense(ctx, a.program, logCh)
	go a.handleDisks(ctx, diskCh, a.program, logCh)
	go a.handleEncodeProgress(ctx, progressCh, a.program)
	go a.handleLogs(ctx, logCh, a.program)
	go a.handleScanRequests(ctx, logCh)
	go a.handlePresetAssignments(ctx, logCh)
	go a.handleSettingsChanges(ctx, logCh)

	// Run the TUI
	if _, err := a.program.Run(); err != nil {
		return fmt.Errorf("TUI error: %w", err)
	}

	return nil
}

func (a *App) startEncodingWorker(ctx context.Context, progressCh chan<- encode.ProgressUpdate, logCh chan<- string) {
	handbrake := encode.NewHandBrake(a.config)
	worker := encode.NewWorker(a.queue, handbrake, progressCh, a.workerControl, logCh)
	worker.Run(ctx)
}

// startDetectors starts all configured drive detectors and merges their output into one channel.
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

// checkAndPromptLicense checks whether MakeMKV is activated. If not, it shows
// a prompt in the TUI so the user can enter their license key. The key is written
// directly to ~/.MakeMKV/settings.conf and is never stored in config.yaml.
func (a *App) checkAndPromptLicense(ctx context.Context, program *tea.Program, logCh chan<- string) {
	if makemkv.IsActivated() {
		return
	}

	program.Send(ui.ShowLicensePromptMsg{})

	select {
	case <-ctx.Done():
		return
	case key := <-a.licenseRespCh:
		if err := makemkv.SetKey(key); err != nil {
			logCh <- fmt.Sprintf("Failed to write MakeMKV key: %v", err)
			program.Send(ui.ErrorMsg{Err: fmt.Errorf("failed to save MakeMKV key: %w", err)})
			return
		}
		logCh <- "MakeMKV license key saved to ~/.MakeMKV/settings.conf"
		program.Send(ui.LicenseActivatedMsg{})
	}
}

func (a *App) handleDisks(ctx context.Context, diskCh <-chan disk.DetectedDisc, program *tea.Program, logCh chan<- string) {
	for {
		select {
		case <-ctx.Done():
			return
		case disc, ok := <-diskCh:
			if !ok {
				return
			}

			// Prevent the same drive from being processed twice simultaneously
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
				a.processDisc(ctx, d, program, logCh)
			}(disc)
		}
	}
}

func (a *App) handleLogs(ctx context.Context, logCh <-chan string, program *tea.Program) {
	for {
		select {
		case <-ctx.Done():
			return
		case logLine := <-logCh:
			// Send to TUI
			program.Send(ui.LogMsg{Line: logLine})

			// Write to log file
			if a.logFile != nil {
				fmt.Fprintln(a.logFile, logLine)
			}
		}
	}
}

func (a *App) handleEncodeProgress(ctx context.Context, progressCh <-chan encode.ProgressUpdate, program *tea.Program) {
	for {
		select {
		case <-ctx.Done():
			return
		case update := <-progressCh:
			program.Send(ui.EncodeProgressMsg{
				ItemID:   update.ItemID,
				Progress: update.Progress,
			})

			// Check if encode just completed
			if update.Progress >= 100.0 {
				item := a.queue.GetCurrent()
				if item != nil {
					// Send Discord notification
					a.notifier.SendEncodeComplete(item.TitleName, item.DiscType.String())
					program.Send(ui.EncodeCompleteMsg{ItemID: item.ID})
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
			// Run scan in goroutine to avoid blocking
			go a.scanForMissingEncodes(logCh)
		}
	}
}

// handlePresetAssignments receives preset assignment events from the TUI,
// updates the in-memory config, and persists the change to the config file.
func (a *App) handlePresetAssignments(ctx context.Context, logCh chan<- string) {
	for {
		select {
		case <-ctx.Done():
			return
		case assignment, ok := <-a.presetAssignCh:
			if !ok {
				return
			}
			// Update in-memory config so the encode worker picks up the new preset immediately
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

			// Persist to config file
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

// handleSettingsChanges persists transcode prompt settings changes from the TUI.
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

func (a *App) processDisc(ctx context.Context, disc disk.DetectedDisc, program *tea.Program, logCh chan<- string) {
	// Create cancellable context for this disc processing
	ripCtx, cancelRip := context.WithCancel(ctx)
	defer cancelRip()

	// Track if manually cancelled
	manuallyCancelled := false

	// Monitor for cancel requests — only respond to cancels for this specific drive.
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
				// Not for us — put it back so the correct drive's goroutine can see it.
				select {
				case a.cancelRipCh <- driveID:
				default:
				}
			case <-ripCtx.Done():
				return
			}
		}
	}()

	// Show the drive card immediately (before acquiring the interaction lock) so
	// the user can see it even while another drive's prompt is being handled.
	program.Send(ui.DiscDetectedMsg{DriveID: disc.Device})

	// Acquire interaction lock so only one disc uses the TUI interaction channels at a time.
	// This allows ripping on multiple drives concurrently while keeping the UI consistent.
	a.interactionMu.Lock()

	// Prompt user to select disc type
	program.Send(ui.DiskInsertedMsg{DriveID: disc.Device})

	// Wait for user to select disc type and transcode preference
	var discSel disk.DiscSelection
	select {
	case <-ripCtx.Done():
		a.interactionMu.Unlock()
		return
	case discSel = <-a.discTypeRespCh:
	}
	disc.DiscType = discSel.Type

	// Release lock immediately after disc type selection so another drive can prompt
	a.interactionMu.Unlock()

	// Create status + progress channels for scan phase
	scanStatusCh := make(chan string, 10)
	scanProgressCh := make(chan float64, 10)
	go func() {
		for status := range scanStatusCh {
			program.Send(ui.StatusUpdateMsg{DriveID: disc.Device, Status: "Scan: " + status})
		}
	}()
	go func() {
		for pct := range scanProgressCh {
			program.Send(ui.RipProgressMsg{
				DriveID:      disc.Device,
				Progress:     pct,
				CurrentTitle: 0,
				TotalTitles:  0,
			})
		}
	}()

	// Serialize scan step: only one makemkvcon info process runs at a time.
	// Running concurrent scans on different drives can cause MakeMKV to interfere
	// with itself (shared settings file, internal drive enumeration, etc.).
	if !a.scanMu.TryLock() {
		program.Send(ui.StatusUpdateMsg{DriveID: disc.Device, Status: "Waiting for other drive to finish scanning..."})
		a.scanMu.Lock()
	}

	// Scan disc with MakeMKV
	scanResult, err := a.makemkvClient.ScanDisc(ripCtx, disc.Device, scanStatusCh, scanProgressCh)
	a.scanMu.Unlock()
	close(scanStatusCh)
	close(scanProgressCh)

	if err != nil {
		// Check if context was cancelled (manual cancellation)
		if ripCtx.Err() != nil {
			return
		}

		program.Send(ui.ErrorMsg{DriveID: disc.Device, Err: fmt.Errorf("scan failed: %w", err)})
		// Don't send Discord notification if manually cancelled
		if !manuallyCancelled {
			a.notifier.SendError("Disc Scan", err.Error())
		}
		return
	}

	// Update disc name (keep user-selected disc type)
	disc.Name = disk.SanitizeFilename(scanResult.DiscName)

	program.Send(ui.ScanCompleteMsg{
		DriveID: disc.Device,
		Info: ui.DiskInfo{
			Name:     scanResult.DiscName,
			DiscType: disc.DiscType.String(),
		},
	})

	// Select titles based on duration logic
	movieThreshold := time.Duration(a.config.Thresholds.MovieMinMinutes) * time.Minute
	episodeThreshold := time.Duration(a.config.Thresholds.EpisodeMinMinutes) * time.Minute
	selectedTitles := makemkv.SelectTitles(scanResult.Titles, movieThreshold, episodeThreshold, a.config.Thresholds.MainFeatureSizeToleranceGB)

	// If no titles matched, show manual selection UI (serialize with interaction lock)
	if len(selectedTitles) == 0 {
		uiTitles := make([]ui.Title, len(scanResult.Titles))
		for i, t := range scanResult.Titles {
			uiTitles[i] = ui.Title{
				ID:       t.ID,
				Name:     t.Name,
				Duration: formatDuration(t.Duration),
				Size:     formatSize(t.Size),
				Selected: false,
			}
		}

		a.interactionMu.Lock()
		program.Send(ui.ShowTitleSelectionMsg{DriveID: disc.Device, Titles: uiTitles})

		var selectedIDs []int
		select {
		case <-ripCtx.Done():
			a.interactionMu.Unlock()
			return
		case selectedIDs = <-a.titleSelectionCh:
		}
		a.interactionMu.Unlock()

		if len(selectedIDs) == 0 {
			program.Send(ui.ErrorMsg{DriveID: disc.Device, Err: fmt.Errorf("no titles selected")})
			disk.Eject(disc.Device)
			return
		}

		// Build selectedTitles from IDs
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

	// Determine folder name - try TMDB first, fall back to disc name
	folderName := disc.Name
	var movieInfo *tmdb.MovieInfo
	if a.tmdbClient != nil {
		program.Send(ui.StatusUpdateMsg{DriveID: disc.Device, Status: "Looking up movie on TMDB..."})
		info, err := a.tmdbClient.GetMovieInfo(scanResult.DiscName)
		if err != nil {
			program.Send(ui.LogMsg{DriveID: disc.Device, Line: fmt.Sprintf("TMDB lookup failed: %v (using disc name)", err)})
		} else if info == nil {
			program.Send(ui.LogMsg{DriveID: disc.Device, Line: "No TMDB match found (using disc name)"})
		} else {
			movieInfo = info
			folderName = disk.SanitizeFilename(info.FolderName)
			program.Send(ui.LogMsg{DriveID: disc.Device, Line: fmt.Sprintf("TMDB match: %s -> %s", scanResult.DiscName, folderName)})
			program.Send(ui.LogMsg{DriveID: disc.Device, Line: fmt.Sprintf("TMDB URL: %s", info.WebURL)})
		}
	}

	// Files rip directly into the base directories (no per-disc subfolder)
	rawFolder := a.config.RawDir
	encodedFolder := a.config.EncodedDir

	// Download TMDB assets (logos, posters, backdrops) to encoded folder
	if movieInfo != nil && a.tmdbClient != nil {
		program.Send(ui.StatusUpdateMsg{DriveID: disc.Device, Status: "Downloading movie artwork from TMDB..."})
		if err := a.tmdbClient.DownloadMovieAssets(movieInfo, encodedFolder); err != nil {
			program.Send(ui.LogMsg{DriveID: disc.Device, Line: fmt.Sprintf("Failed to download TMDB assets: %v", err)})
		} else {
			program.Send(ui.LogMsg{DriveID: disc.Device, Line: "Downloaded movie artwork and info to encoded folder"})
		}
	}

	// Rip each selected title
	rippedCount := 0
	for i, title := range selectedTitles {
		// Notify that we're starting to rip this title
		program.Send(ui.StatusUpdateMsg{DriveID: disc.Device, Status: fmt.Sprintf("Preparing to rip title %d of %d...", i+1, len(selectedTitles))})

		program.Send(ui.RipProgressMsg{
			DriveID:        disc.Device,
			Progress:       0,
			CurrentTitle:   i + 1,
			TotalTitles:    len(selectedTitles),
			SourceFileName: title.SourceFileName,
		})

		// Note: We don't know the exact filename MakeMKV will create yet,
		// it uses disc name + _t## format, so we'll find it after ripping

		// Rip with progress updates
		ripProgressCh := make(chan float64, 10)
		go func() {
			for progress := range ripProgressCh {
				program.Send(ui.RipProgressMsg{
					DriveID:      disc.Device,
					Progress:     progress,
					CurrentTitle: i + 1,
					TotalTitles:  len(selectedTitles),
				})
			}
		}()

		// Create log channel that also sends status updates
		ripLogCh := make(chan string, 100)
		go func() {
			for line := range ripLogCh {
				// Check if it's a status line and send to TUI
				if strings.HasPrefix(line, "STATUS: ") {
					status := strings.TrimPrefix(line, "STATUS: ")
					program.Send(ui.StatusUpdateMsg{DriveID: disc.Device, Status: "Rip: " + status})
				}
				// Route to per-drive log
				program.Send(ui.LogMsg{DriveID: disc.Device, Line: line})
			}
		}()

		ripStarted := time.Now()
		err := a.makemkvClient.RipTitle(ripCtx, disc.Device, title.ID, rawFolder, ripProgressCh, ripLogCh)
		close(ripProgressCh)
		close(ripLogCh)

		if err != nil {
			program.Send(ui.ErrorMsg{DriveID: disc.Device, Err: fmt.Errorf("rip failed: %w", err)})
			// Don't send Discord notification if manually cancelled
			if !manuallyCancelled {
				a.notifier.SendError("Disc Rip", err.Error())
			}
			continue
		}

		// Find the actual file that MakeMKV created (it uses its own naming scheme)
		actualRawPath, err := findNewestMKVFile(rawFolder, ripStarted)
		if err != nil {
			program.Send(ui.ErrorMsg{DriveID: disc.Device, Err: fmt.Errorf("could not find ripped file: %w", err)})
			continue
		}

		rippedCount++

		// Queue for encoding if not skipped for this disc type
		if !discSel.Transcode {
			program.Send(ui.LogMsg{DriveID: disc.Device, Line: fmt.Sprintf("Skipping encoding for %s (rip-only selected)", filepath.Base(actualRawPath))})
		} else {
			actualFilename := filepath.Base(actualRawPath)
			actualEncodedPath := filepath.Join(encodedFolder, actualFilename)

			queueItem := &encode.QueueItem{
				ID:         uuid.New().String(),
				SourcePath: actualRawPath,
				DestPath:   actualEncodedPath,
				DiscType:   disc.DiscType,
				DiscName:   scanResult.DiscName,
				TitleName:  title.Name,
				Status:     encode.StatusQueued,
				Progress:   0,
				CreatedAt:  time.Now(),
			}
			a.queue.Add(queueItem)
		}
	}

	// Check if manually cancelled before sending completion
	// Only send RipCompleteMsg if at least one title was successfully ripped
	if !manuallyCancelled && ripCtx.Err() == nil && rippedCount > 0 {
		program.Send(ui.RipCompleteMsg{DriveID: disc.Device})
		a.notifier.SendRipComplete(scanResult.DiscName, len(selectedTitles), disc.DiscType.String())
	}

	// Eject disc
	disk.Eject(disc.Device)
}

// getRunningPID returns the PID from the lock file if the process is still running, 0 otherwise
func getRunningPID(lockPath string) int {
	data, err := ioutil.ReadFile(lockPath)
	if err != nil {
		return 0
	}

	pidStr := strings.TrimSpace(string(data))
	pid, err := strconv.Atoi(pidStr)
	if err != nil {
		return 0
	}

	// Check if process exists by sending signal 0
	process, err := os.FindProcess(pid)
	if err != nil {
		return 0
	}

	// Signal 0 doesn't actually send a signal, just checks if process exists
	if err := process.Signal(syscall.Signal(0)); err != nil {
		return 0
	}

	return pid
}

// killProcess terminates a process by PID
func killProcess(pid int) error {
	process, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return process.Signal(syscall.SIGTERM)
}

// findNewestMKVFile finds the MKV file in dir created after newerThan.
// This is used when ripping directly to a flat directory to identify the
// file just produced by MakeMKV without relying on a per-disc subfolder.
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

// scanForMissingEncodes scans the output directory for raw files that don't have corresponding encoded files
func (a *App) scanForMissingEncodes(logCh chan<- string) error {
	logCh <- "Scanning for raw files missing encoded versions..."

	// Read MKV files directly from raw_dir (flat layout)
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

		// Check if encoded version already exists
		if _, err := os.Stat(destPath); err == nil {
			continue // Encoded file exists, skip
		}

		// Check if already in queue
		if a.queue.HasSourcePath(sourcePath) {
			continue // Already in queue, skip
		}

		// Determine disc type based on file size
		discType := disk.DiscTypeDVD
		if rawFile.Size() > 8*1024*1024*1024 { // >8GB = BluRay
			discType = disk.DiscTypeBluRay
		}

		// Add to queue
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
	}

	return nil
}
