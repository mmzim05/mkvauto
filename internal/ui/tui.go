package ui

import (
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/progress"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/makemkv"
	"github.com/mmzim/mkvauto/internal/setup"
)

// ---------- CardState ----------------------------------------------------------

type CardState int

const (
	CardStateWaiting CardState = iota
	CardStateDiscTypeSelect // inline: transcode Y/N then disc type 1/2/3
	CardStateScanning
	CardStateSelectingTitles
	CardStateRipping
	CardStateComplete // auto-removed after 5s
	CardStateError
)

// ---------- Data types ---------------------------------------------------------

type DiskInfo struct {
	Name     string
	DiscType string
}

// Title represents a disc title for selection.
type Title struct {
	ID       int
	Name     string
	Duration string
	Size     string
	Selected bool
}

// RipCard holds state for one drive's rip lifecycle.
type RipCard struct {
	DriveID           string
	State             CardState
	Status            string
	DiskName          string
	DiskType          string
	Progress          float64
	CurrentTitle      int
	TotalTitles       int
	ETA               string
	StartTime         time.Time
	ProgressBar       progress.Model
	DiscTypeChosen    bool
	AvailableTitles   []Title
	TitleCursor       int
	CompletedAt       time.Time
	Err               error
	LogLines          []string
	SourceFileName    string // source playlist being ripped, e.g. "00802.mpls"
}

// ---------- Messages -----------------------------------------------------------

// ripCardExpiredMsg is sent 5 s after a card enters CardStateComplete.
type ripCardExpiredMsg struct{ DriveID string }

// DiscDetectedMsg is sent immediately when a disc is detected (before acquiring
// the interaction lock), so the card appears right away in CardStateWaiting.
type DiscDetectedMsg struct{ DriveID string }

type DiskInsertedMsg struct{ DriveID string }

type ScanCompleteMsg struct {
	DriveID string
	Info    DiskInfo
}

type StatusUpdateMsg struct {
	DriveID string
	Status  string
}

type ShowTitleSelectionMsg struct {
	DriveID string
	Titles  []Title
}

type TitlesSelectedMsg struct {
	SelectedIDs []int
}

type RipProgressMsg struct {
	DriveID        string
	Progress       float64
	CurrentTitle   int
	TotalTitles    int
	SourceFileName string // e.g. "00802.mpls" — shown on the card while ripping
}

type RipCompleteMsg struct{ DriveID string }

type EncodeProgressMsg struct {
	ItemID   string
	Progress float64
}

type EncodeCompleteMsg struct {
	ItemID string
}

type QueueUpdateMsg struct{}

type ErrorMsg struct {
	DriveID string
	Err     error
}

type LogMsg struct {
	DriveID string // empty = global/system log
	Line    string
}

type CancelAndEjectMsg struct{ DriveID string }
type ScanForMissingMsg struct{}

type TranscodeSettingsMsg struct {
	SkipPrompt bool
	Default    bool
}

// License messages
type ShowLicensePromptMsg struct{}
type LicenseActivatedMsg struct{}

// ShowDiscTypeSelectionMsg kept for backwards compatibility (not used in card model).
type ShowDiscTypeSelectionMsg struct{}

// ---------- Preset types -------------------------------------------------------

// PresetInfo holds the current preset assignment for a disc type.
type PresetInfo struct {
	File string // preset_file value (empty for built-in)
	Name string // preset_name value
}

// PresetAssignment is sent from the TUI to app.go when the user assigns a preset.
type PresetAssignment struct {
	DiscType disk.DiscType
	File     string
	Name     string
}

// PresetOptions groups preset-manager configuration for NewModel.
type PresetOptions struct {
	ConfigPath  string
	HBBinary    string
	Assignments [3]PresetInfo // index 0=Blu-ray, 1=DVD, 2=4K UHD
	AssignCh    chan<- PresetAssignment
}

// Preset manager sub-view constants
const (
	presetOverview = 0
	presetPicker   = 1
	presetInstall  = 2
)

// Preset manager messages
type OpenPresetManagerMsg struct{}

type PresetDataMsg struct {
	Custom  []setup.PresetEntry
	Builtin []setup.PresetEntry
	Err     error
}

type presetFileInstalledMsg struct {
	name   string
	custom []setup.PresetEntry
}

type presetFileDeletedMsg struct {
	name   string
	custom []setup.PresetEntry
	err    error
}

type editorFinishedMsg struct{ err error }

// ---------- Commands -----------------------------------------------------------

func loadPresetsCmd(hbBinary string) tea.Cmd {
	return func() tea.Msg {
		custom, err := setup.ListCustomPresets()
		builtin, builtinErr := setup.ListBuiltinPresets(hbBinary)
		if err == nil {
			err = builtinErr
		}
		return PresetDataMsg{Custom: custom, Builtin: builtin, Err: err}
	}
}

func openConfigInEditor() tea.Cmd {
	return func() tea.Msg {
		home, err := os.UserHomeDir()
		if err != nil {
			return editorFinishedMsg{err: err}
		}
		configPath := filepath.Join(home, ".config", "mkvauto", "config.yaml")
		cmd := exec.Command("xdg-open", configPath)
		err = cmd.Start()
		return editorFinishedMsg{err: err}
	}
}

// ---------- Model --------------------------------------------------------------

type Model struct {
	// Card map
	ripCards    map[string]*RipCard
	cardOrder   []string // stable insertion order
	activeInput string   // DriveID of focused input card

	// Overlays
	showLicense      bool
	showPresets      bool
	showTitleSelect  bool
	titleSelectDrive string // DriveID being selected for
	showSettings     bool
	settingsCursor   int  // 0 = skip_prompt row, 1 = default row

	// Transcode prompt settings (from config, togglable in settings overlay)
	skipTranscodePrompt bool
	defaultTranscode    bool
	settingsCh          chan<- TranscodeSettingsMsg

	// License input
	licenseInput  string
	licenseManual bool // true when opened manually via K, allows Esc cancel
	licenseRespCh chan<- string

	// Response channels (serialized by interactionMu in app.go)
	discTypeRespCh   chan<- disk.DiscSelection
	titleSelectionCh chan<- []int

	// Encoding state
	encodeQueue       *encode.Queue
	currentEncode     *encode.QueueItem
	encodePaused      bool
	encodeStartTime   time.Time
	encodeETA         string
	encodeProgressBar progress.Model

	// Controls
	workerControl chan encode.WorkerControl
	cancelRipCh   chan<- string
	scanRequestCh chan<- struct{}

	// Logs
	showLogs bool
	logLines []string
	maxLogs  int

	// Config
	outputDir string

	// Preset manager
	presetMgrView      int
	presetMgrCursor    int
	presetPickerCursor int
	presetAssignTarget disk.DiscType
	presetCustomList   []setup.PresetEntry
	presetBuiltinList  []setup.PresetEntry
	presetAssignments  [3]PresetInfo
	presetDropBuf      string
	presetStatusMsg    string
	configPath         string
	hbBinary           string
	presetAssignCh     chan<- PresetAssignment

	// Global error (non-drive-specific)
	err error

	// Window size
	width  int
	height int
}

type TranscodeOptions struct {
	SkipPrompt bool
	Default    bool
	Ch         chan<- TranscodeSettingsMsg
}

func NewModel(
	queue *encode.Queue,
	workerControl chan encode.WorkerControl,
	titleSelectionCh chan<- []int,
	outputDir string,
	cancelRipCh chan<- string,
	scanRequestCh chan<- struct{},
	discTypeRespCh chan<- disk.DiscSelection,
	licenseRespCh chan<- string,
	presetOpts PresetOptions,
	transcodeOpts TranscodeOptions,
) Model {
	return Model{
		ripCards:            make(map[string]*RipCard),
		cardOrder:           []string{},
		encodeQueue:         queue,
		workerControl:       workerControl,
		titleSelectionCh:    titleSelectionCh,
		cancelRipCh:         cancelRipCh,
		scanRequestCh:       scanRequestCh,
		discTypeRespCh:      discTypeRespCh,
		licenseRespCh:       licenseRespCh,
		encodeProgressBar:   progress.New(progress.WithDefaultGradient()),
		showLogs:            false,
		logLines:            make([]string, 0),
		maxLogs:             500,
		outputDir:           outputDir,
		width:               80,
		height:              24,
		configPath:          presetOpts.ConfigPath,
		hbBinary:            presetOpts.HBBinary,
		presetAssignments:   presetOpts.Assignments,
		presetAssignCh:      presetOpts.AssignCh,
		skipTranscodePrompt: transcodeOpts.SkipPrompt,
		defaultTranscode:    transcodeOpts.Default,
		settingsCh:          transcodeOpts.Ch,
	}
}

func (m Model) Init() tea.Cmd {
	return nil
}

// ---------- Card helpers -------------------------------------------------------

func (m *Model) getOrCreateCard(driveID string) *RipCard {
	if card, ok := m.ripCards[driveID]; ok {
		return card
	}
	card := &RipCard{
		DriveID:     driveID,
		State:       CardStateWaiting,
		ProgressBar: progress.New(progress.WithDefaultGradient()),
	}
	m.ripCards[driveID] = card
	m.cardOrder = append(m.cardOrder, driveID)
	return card
}

func (m *Model) removeCard(driveID string) {
	delete(m.ripCards, driveID)
	for i, id := range m.cardOrder {
		if id == driveID {
			m.cardOrder = append(m.cardOrder[:i], m.cardOrder[i+1:]...)
			break
		}
	}
	if m.activeInput == driveID {
		m.activeInput = m.nextInputCard()
	}
}

// nextInputCard returns the first card in insertion order that needs input.
func (m *Model) nextInputCard() string {
	for _, id := range m.cardOrder {
		if card, ok := m.ripCards[id]; ok {
			switch card.State {
			case CardStateDiscTypeSelect, CardStateSelectingTitles:
				return id
			}
		}
	}
	return ""
}

// activeDriveID returns the driveID of the first card in Scanning or Ripping state,
// used to target cancel/eject actions when no input card is focused.
func (m *Model) activeDriveID() string {
	for _, id := range m.cardOrder {
		if card, ok := m.ripCards[id]; ok {
			switch card.State {
			case CardStateScanning, CardStateRipping:
				return id
			}
		}
	}
	return ""
}

// cardNeedsInput reports whether the card for driveID is waiting for user input.
func (m *Model) cardNeedsInput(driveID string) bool {
	if card, ok := m.ripCards[driveID]; ok {
		switch card.State {
		case CardStateDiscTypeSelect, CardStateSelectingTitles:
			return true
		}
	}
	return false
}

// cycleInputCard cycles focus only through cards that need input + a "none" position.
// Order: inputCard0 → inputCard1 → ... → "" (none) → inputCard0 → ...
func (m *Model) cycleInputCard() string {
	// Collect only input-needing cards in insertion order
	var inputCards []string
	for _, id := range m.cardOrder {
		if m.cardNeedsInput(id) {
			inputCards = append(inputCards, id)
		}
	}
	if len(inputCards) == 0 {
		return ""
	}
	if m.activeInput == "" {
		return inputCards[0]
	}
	for i, id := range inputCards {
		if id == m.activeInput {
			if i+1 < len(inputCards) {
				return inputCards[i+1]
			}
			return "" // wrap to none
		}
	}
	return inputCards[0]
}

// ---------- Update -------------------------------------------------------------

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		return m.handleKeyPress(msg)

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case ShowLicensePromptMsg:
		m.showLicense = true
		m.licenseInput = ""
		return m, nil

	case LicenseActivatedMsg:
		m.showLicense = false
		return m, nil

	case DiscDetectedMsg:
		// Create card in waiting state without stealing focus.
		// Used for startup cards and pre-lock detection.
		m.getOrCreateCard(msg.DriveID)
		return m, nil

	case DiskInsertedMsg:
		card := m.getOrCreateCard(msg.DriveID)
		card.State = CardStateDiscTypeSelect
		card.Status = ""
		// If skip_prompt is on, jump straight to disc-type selection
		card.DiscTypeChosen = m.skipTranscodePrompt
		// Take focus if nothing currently needs input — or if activeInput points
		// to a card that no longer needs input (e.g. a Scanning card left over
		// from a Tab press), so the new disc always gets keyboard focus.
		if m.activeInput == "" || !m.cardNeedsInput(m.activeInput) {
			m.activeInput = msg.DriveID
		}
		return m, nil

	case ShowDiscTypeSelectionMsg:
		// Legacy message – ignored in card model
		return m, nil

	case StatusUpdateMsg:
		if card, ok := m.ripCards[msg.DriveID]; ok {
			card.Status = msg.Status
		}
		return m, nil

	case ScanCompleteMsg:
		if card, ok := m.ripCards[msg.DriveID]; ok {
			card.DiskName = msg.Info.Name
			card.DiskType = msg.Info.DiscType
			card.State = CardStateRipping
			card.Status = ""
			card.Progress = 0
			card.StartTime = time.Time{}
		}
		return m, nil

	case ShowTitleSelectionMsg:
		if card, ok := m.ripCards[msg.DriveID]; ok {
			card.AvailableTitles = msg.Titles
			card.TitleCursor = 0
			card.State = CardStateSelectingTitles
		}
		m.showTitleSelect = true
		m.titleSelectDrive = msg.DriveID
		return m, nil

	case RipProgressMsg:
		if card, ok := m.ripCards[msg.DriveID]; ok {
			if card.Progress == 0 && msg.Progress > 0 {
				card.StartTime = time.Now()
			}
			card.Progress = msg.Progress
			card.CurrentTitle = msg.CurrentTitle
			card.TotalTitles = msg.TotalTitles
			if msg.SourceFileName != "" {
				card.SourceFileName = msg.SourceFileName
			}
			if msg.Progress > 0 && msg.Progress < 100 {
				card.ETA = calcETA(card.StartTime, msg.Progress)
			} else if msg.Progress >= 100 {
				card.ETA = "Done"
			}
		}
		return m, nil

	case RipCompleteMsg:
		if card, ok := m.ripCards[msg.DriveID]; ok {
			card.State = CardStateComplete
			card.Progress = 100.0
			card.CompletedAt = time.Now()
			driveID := msg.DriveID
			return m, tea.Tick(5*time.Second, func(t time.Time) tea.Msg {
				return ripCardExpiredMsg{DriveID: driveID}
			})
		}
		return m, nil

	case ripCardExpiredMsg:
		// Reset card to waiting state rather than removing it, so the
		// drive card persists for the next disc insertion.
		if card, ok := m.ripCards[msg.DriveID]; ok {
			card.State = CardStateWaiting
			card.Status = ""
			card.DiskName = ""
			card.DiskType = ""
			card.Progress = 0
			card.CurrentTitle = 0
			card.TotalTitles = 0
			card.ETA = ""
			card.Err = nil
			card.DiscTypeChosen = false
		}
		return m, nil

	case EncodeProgressMsg:
		if m.currentEncode == nil || (m.currentEncode.Progress == 0 && msg.Progress > 0) {
			m.encodeStartTime = time.Now()
		}
		m.encodeQueue.UpdateProgress(msg.ItemID, msg.Progress)
		m.currentEncode = m.encodeQueue.GetCurrent()
		if m.currentEncode != nil && msg.Progress > 0 && msg.Progress < 100 {
			elapsed := time.Since(m.encodeStartTime).Seconds()
			total := elapsed / (msg.Progress / 100.0)
			remaining := total - elapsed
			if remaining > 0 {
				m.encodeETA = formatETA(time.Duration(remaining) * time.Second)
			}
		} else if m.currentEncode != nil && msg.Progress >= 100 {
			m.encodeETA = "Complete"
		}
		return m, nil

	case EncodeCompleteMsg:
		m.currentEncode = nil
		return m, nil

	case ErrorMsg:
		if card, ok := m.ripCards[msg.DriveID]; ok {
			card.Err = msg.Err
			card.State = CardStateError
		} else {
			m.err = msg.Err
		}
		return m, nil

	case QueueUpdateMsg:
		return m, nil

	case LogMsg:
		if msg.DriveID != "" {
			if card, ok := m.ripCards[msg.DriveID]; ok {
				card.LogLines = append(card.LogLines, msg.Line)
				if len(card.LogLines) > m.maxLogs {
					card.LogLines = card.LogLines[len(card.LogLines)-m.maxLogs:]
				}
			}
		} else {
			m.logLines = append(m.logLines, msg.Line)
			if len(m.logLines) > m.maxLogs {
				m.logLines = m.logLines[len(m.logLines)-m.maxLogs:]
			}
		}
		return m, nil

	case CancelAndEjectMsg:
		if msg.DriveID != "" {
			select {
			case m.cancelRipCh <- msg.DriveID:
			default:
			}
		}
		return m, nil

	case ScanForMissingMsg:
		select {
		case m.scanRequestCh <- struct{}{}:
		default:
		}
		return m, nil

	case editorFinishedMsg:
		return m, nil

	case OpenPresetManagerMsg:
		m.showPresets = true
		m.presetMgrView = presetOverview
		m.presetMgrCursor = 0
		m.presetDropBuf = ""
		m.presetStatusMsg = ""
		return m, loadPresetsCmd(m.hbBinary)

	case PresetDataMsg:
		if msg.Err != nil {
			m.presetStatusMsg = fmt.Sprintf("Error loading presets: %v", msg.Err)
		}
		m.presetCustomList = msg.Custom
		m.presetBuiltinList = msg.Builtin
		return m, nil

	case presetFileInstalledMsg:
		m.presetCustomList = msg.custom
		m.presetStatusMsg = fmt.Sprintf("Installed: %s", msg.name)
		m.presetMgrView = presetOverview
		m.presetDropBuf = ""
		return m, nil

	case presetFileDeletedMsg:
		if msg.err != nil {
			m.presetStatusMsg = fmt.Sprintf("Error: %v", msg.err)
		} else {
			m.presetStatusMsg = fmt.Sprintf("Deleted: %s", msg.name)
			m.presetCustomList = msg.custom
			maxCursor := 2 + len(m.presetCustomList)
			if m.presetMgrCursor > maxCursor {
				m.presetMgrCursor = maxCursor
			}
		}
		return m, nil
	}

	return m, nil
}

// ---------- Key handlers -------------------------------------------------------

func (m Model) handleKeyPress(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// License overlay takes priority
	if m.showLicense {
		return m.handleLicenseKey(msg)
	}

	// Title selection overlay
	if m.showTitleSelect {
		return m.handleTitleSelectOverlayKey(msg)
	}

	// Settings overlay
	if m.showSettings {
		return m.handleSettingsKey(msg)
	}

	// Preset manager overlay
	if m.showPresets {
		return m.handlePresetManagerKey(msg)
	}

	// Tab cycles focus among input-needing cards
	if msg.String() == "tab" {
		m.activeInput = m.cycleInputCard()
		return m, nil
	}

	// Route to focused card for input states
	if m.activeInput != "" {
		if card, ok := m.ripCards[m.activeInput]; ok {
			switch card.State {
			case CardStateDiscTypeSelect:
				return m.handleDiscTypeKey(card, msg)
			case CardStateSelectingTitles:
				return m.handleTitleSelectKey(card, msg)
			}
		}
	}

	// Global keys
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit

	case "x", "e":
		// Cancel the focused input drive if any, else the first scanning/ripping drive.
		target := m.activeInput
		if target == "" || !m.cardNeedsInput(target) {
			target = m.activeDriveID()
		}
		if target != "" {
			driveID := target
			return m, func() tea.Msg { return CancelAndEjectMsg{DriveID: driveID} }
		}

	case " ":
		if m.currentEncode != nil {
			if m.encodePaused {
				m.workerControl <- encode.WorkerResume
				m.encodePaused = false
			} else {
				m.workerControl <- encode.WorkerPause
				m.encodePaused = true
			}
		}
		return m, nil

	case "s":
		m.showSettings = true
		m.settingsCursor = 0
		return m, nil

	case "esc":
		if m.currentEncode != nil && m.currentEncode.Status == encode.StatusEncoding {
			m.workerControl <- encode.WorkerStop
			m.encodePaused = false
		}
		return m, nil

	case "d":
		if m.currentEncode != nil {
			m.workerControl <- encode.WorkerDelete
			m.encodePaused = false
		}
		return m, nil

	case "c":
		m.encodeQueue.ClearCompleted()
		return m, nil

	case "l":
		m.showLogs = !m.showLogs
		return m, nil

	case "t":
		m.encodeQueue.RetryFailed()
		return m, nil

	case "a":
		return m, func() tea.Msg { return ScanForMissingMsg{} }

	case "m":
		return m, func() tea.Msg { return OpenPresetManagerMsg{} }

	case "k":
		m.showLicense = true
		m.licenseManual = true
		m.licenseInput = ""
		return m, nil
	}

	return m, nil
}

func (m Model) handleLicenseKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyCtrlC:
		return m, tea.Quit
	case tea.KeyEscape:
		if m.licenseManual {
			m.showLicense = false
			m.licenseManual = false
			m.licenseInput = ""
		}
	case tea.KeyEnter:
		if m.licenseInput != "" {
			if m.licenseManual {
				key := m.licenseInput
				m.licenseInput = ""
				m.showLicense = false
				m.licenseManual = false
				return m, func() tea.Msg {
					if err := makemkv.SetKey(key); err != nil {
						return ErrorMsg{Err: err}
					}
					return LicenseActivatedMsg{}
				}
			}
			m.licenseRespCh <- m.licenseInput
			m.licenseInput = ""
		}
	case tea.KeyBackspace:
		if len(m.licenseInput) > 0 {
			m.licenseInput = m.licenseInput[:len(m.licenseInput)-1]
		}
	case tea.KeyRunes:
		m.licenseInput += string(msg.Runes)
	}
	return m, nil
}

func (m Model) handleDiscTypeKey(card *RipCard, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	}

	if !card.DiscTypeChosen {
		switch msg.String() {
		case "y", "Y", "enter":
			card.DiscTypeChosen = true
		case "n", "N":
			card.State = CardStateScanning
			card.Status = "Initializing scan..."
			if m.activeInput == card.DriveID {
				m.activeInput = m.nextInputCard()
			}
			ch := m.discTypeRespCh
			return m, func() tea.Msg {
				ch <- disk.DiscSelection{Type: disk.DiscTypeBluRay, Transcode: false}
				return nil
			}
		}
	} else {
		transcode := true
		if m.skipTranscodePrompt {
			transcode = m.defaultTranscode
		}
		var sel disk.DiscSelection
		switch msg.String() {
		case "1":
			sel = disk.DiscSelection{Type: disk.DiscTypeBluRay, Transcode: transcode}
		case "2":
			sel = disk.DiscSelection{Type: disk.DiscTypeDVD, Transcode: transcode}
		case "3":
			sel = disk.DiscSelection{Type: disk.DiscTypeUHD4K, Transcode: transcode}
		default:
			return m, nil
		}
		card.DiscTypeChosen = false
		card.State = CardStateScanning
		card.Status = "Initializing scan..."
		if m.activeInput == card.DriveID {
			m.activeInput = m.nextInputCard()
		}
		ch := m.discTypeRespCh
		return m, func() tea.Msg {
			ch <- sel
			return nil
		}
	}
	return m, nil
}

func (m Model) handleTitleSelectOverlayKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	card, ok := m.ripCards[m.titleSelectDrive]
	if !ok {
		m.showTitleSelect = false
		m.titleSelectDrive = ""
		return m, nil
	}

	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit

	case "up", "k":
		if card.TitleCursor > 0 {
			card.TitleCursor--
		}

	case "down", "j":
		if card.TitleCursor < len(card.AvailableTitles)-1 {
			card.TitleCursor++
		}

	case " ":
		if card.TitleCursor < len(card.AvailableTitles) {
			card.AvailableTitles[card.TitleCursor].Selected = !card.AvailableTitles[card.TitleCursor].Selected
		}

	case "a":
		for i := range card.AvailableTitles {
			card.AvailableTitles[i].Selected = true
		}

	case "n":
		for i := range card.AvailableTitles {
			card.AvailableTitles[i].Selected = false
		}

	case "enter":
		var selectedIDs []int
		for _, title := range card.AvailableTitles {
			if title.Selected {
				selectedIDs = append(selectedIDs, title.ID)
			}
		}
		if len(selectedIDs) > 0 {
			m.titleSelectionCh <- selectedIDs
			card.State = CardStateRipping
			if m.activeInput == card.DriveID {
				m.activeInput = m.nextInputCard()
			}
			m.showTitleSelect = false
			m.titleSelectDrive = ""
		}
	}
	return m, nil
}

func (m Model) handleTitleSelectKey(card *RipCard, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit

	case "up", "k":
		if card.TitleCursor > 0 {
			card.TitleCursor--
		}

	case "down", "j":
		if card.TitleCursor < len(card.AvailableTitles)-1 {
			card.TitleCursor++
		}

	case " ":
		if card.TitleCursor < len(card.AvailableTitles) {
			card.AvailableTitles[card.TitleCursor].Selected = !card.AvailableTitles[card.TitleCursor].Selected
		}

	case "a":
		for i := range card.AvailableTitles {
			card.AvailableTitles[i].Selected = true
		}

	case "n":
		for i := range card.AvailableTitles {
			card.AvailableTitles[i].Selected = false
		}

	case "enter":
		var selectedIDs []int
		for _, title := range card.AvailableTitles {
			if title.Selected {
				selectedIDs = append(selectedIDs, title.ID)
			}
		}
		if len(selectedIDs) > 0 {
			m.titleSelectionCh <- selectedIDs
			card.State = CardStateRipping
			if m.activeInput == card.DriveID {
				m.activeInput = m.nextInputCard()
			}
		}
	}
	return m, nil
}

// ---------- Settings key handler -----------------------------------------------

func (m Model) handleSettingsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit

	case "up", "k":
		if m.settingsCursor > 0 {
			m.settingsCursor--
		}

	case "down", "j":
		if m.settingsCursor < 1 {
			m.settingsCursor++
		}

	case " ", "enter":
		switch m.settingsCursor {
		case 0:
			m.skipTranscodePrompt = !m.skipTranscodePrompt
		case 1:
			if m.skipTranscodePrompt {
				m.defaultTranscode = !m.defaultTranscode
			}
		}
		// Persist change via channel
		if m.settingsCh != nil {
			ch := m.settingsCh
			skip := m.skipTranscodePrompt
			def := m.defaultTranscode
			return m, func() tea.Msg {
				ch <- TranscodeSettingsMsg{SkipPrompt: skip, Default: def}
				return nil
			}
		}

	case "esc", "b":
		m.showSettings = false
	}
	return m, nil
}

// ---------- Preset key handlers ------------------------------------------------

func (m Model) handlePresetManagerKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch m.presetMgrView {
	case presetInstall:
		return m.handlePresetInstallKey(msg)
	case presetPicker:
		return m.handlePresetPickerKey(msg)
	default:
		return m.handlePresetOverviewKey(msg)
	}
}

func (m Model) handlePresetOverviewKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	maxCursor := 2 + len(m.presetCustomList)

	switch msg.String() {
	case "ctrl+c", "q":
		return m, tea.Quit

	case "b", "esc":
		m.showPresets = false
		m.presetStatusMsg = ""
		return m, nil

	case "up", "k":
		if m.presetMgrCursor > 0 {
			m.presetMgrCursor--
		}

	case "down", "j":
		if m.presetMgrCursor < maxCursor {
			m.presetMgrCursor++
		}

	case "enter":
		if m.presetMgrCursor <= 2 {
			cursorToType := [3]disk.DiscType{disk.DiscTypeBluRay, disk.DiscTypeDVD, disk.DiscTypeUHD4K}
			m.presetAssignTarget = cursorToType[m.presetMgrCursor]
			m.presetMgrView = presetPicker
			m.presetPickerCursor = 0
		}

	case "d", "delete":
		customIdx := m.presetMgrCursor - 3
		if customIdx >= 0 && customIdx < len(m.presetCustomList) {
			name := m.presetCustomList[customIdx].File
			return m, func() tea.Msg {
				if err := setup.DeletePreset(name); err != nil {
					return presetFileDeletedMsg{err: fmt.Errorf("delete failed: %w", err)}
				}
				custom, listErr := setup.ListCustomPresets()
				return presetFileDeletedMsg{name: name, custom: custom, err: listErr}
			}
		}

	case "i":
		m.presetMgrView = presetInstall
		m.presetDropBuf = ""
		m.presetStatusMsg = ""

	case "r":
		return m, loadPresetsCmd(m.hbBinary)
	}

	return m, nil
}

func (m Model) handlePresetPickerKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	total := 1 + len(m.presetCustomList) + len(m.presetBuiltinList)

	switch msg.String() {
	case "ctrl+c", "q":
		return m, tea.Quit

	case "esc", "b":
		m.presetMgrView = presetOverview

	case "up", "k":
		if m.presetPickerCursor > 0 {
			m.presetPickerCursor--
		}

	case "down", "j":
		if m.presetPickerCursor < total-1 {
			m.presetPickerCursor++
		}

	case "enter":
		var file, name string
		switch {
		case m.presetPickerCursor == 0:
			// Clear — both empty
		case m.presetPickerCursor <= len(m.presetCustomList):
			entry := m.presetCustomList[m.presetPickerCursor-1]
			file = entry.File
		default:
			entry := m.presetBuiltinList[m.presetPickerCursor-1-len(m.presetCustomList)]
			name = entry.Name
		}

		m.presetAssignments[m.presetAssignTarget] = PresetInfo{File: file, Name: name}
		m.presetMgrView = presetOverview

		target := m.presetAssignTarget
		if m.presetAssignCh != nil {
			select {
			case m.presetAssignCh <- PresetAssignment{DiscType: target, File: file, Name: name}:
			default:
			}
		}

		if file != "" {
			m.presetStatusMsg = fmt.Sprintf("Assigned %s → %s", discTypeName(target), file)
		} else if name != "" {
			m.presetStatusMsg = fmt.Sprintf("Assigned %s → %s (built-in)", discTypeName(target), name)
		} else {
			m.presetStatusMsg = fmt.Sprintf("Cleared assignment for %s", discTypeName(target))
		}
	}

	return m, nil
}

func (m Model) handlePresetInstallKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyCtrlC:
		return m, tea.Quit
	case tea.KeyEscape:
		m.presetMgrView = presetOverview
		m.presetDropBuf = ""
		m.presetStatusMsg = ""
	case tea.KeyBackspace:
		runes := []rune(m.presetDropBuf)
		if len(runes) > 0 {
			m.presetDropBuf = string(runes[:len(runes)-1])
		}
	case tea.KeyEnter:
		if m.presetDropBuf != "" {
			buf := m.presetDropBuf
			m.presetDropBuf = ""
			return m, func() tea.Msg {
				name, err := setup.InstallPreset(buf)
				if err != nil {
					return presetFileInstalledMsg{name: "", custom: nil}
				}
				custom, _ := setup.ListCustomPresets()
				return presetFileInstalledMsg{name: name, custom: custom}
			}
		}
	case tea.KeyRunes:
		m.presetDropBuf += string(msg.Runes)
	}
	return m, nil
}

// ---------- Helpers ------------------------------------------------------------

func discTypeName(dt disk.DiscType) string {
	switch dt {
	case disk.DiscTypeBluRay:
		return "Blu-ray"
	case disk.DiscTypeDVD:
		return "DVD"
	case disk.DiscTypeUHD4K:
		return "4K UHD"
	default:
		return "Unknown"
	}
}

func shortDevice(s string) string {
	if idx := strings.LastIndex(s, "/"); idx >= 0 {
		return s[idx+1:]
	}
	return s
}

func stateBadge(s CardState) string {
	switch s {
	case CardStateWaiting:
		return "WAITING"
	case CardStateDiscTypeSelect:
		return "INPUT"
	case CardStateScanning:
		return "SCANNING"
	case CardStateSelectingTitles:
		return "INPUT"
	case CardStateRipping:
		return "RIPPING"
	case CardStateComplete:
		return "DONE"
	case CardStateError:
		return "ERROR"
	default:
		return "..."
	}
}

func calcETA(start time.Time, pct float64) string {
	if pct <= 0 || start.IsZero() {
		return ""
	}
	elapsed := time.Since(start).Seconds()
	total := elapsed / (pct / 100.0)
	remaining := total - elapsed
	if remaining <= 0 {
		return ""
	}
	return formatETA(time.Duration(remaining) * time.Second)
}

func formatETA(d time.Duration) string {
	h := int(d.Hours())
	mn := int(d.Minutes()) % 60
	s := int(d.Seconds()) % 60
	if h > 0 {
		return fmt.Sprintf("%dh %dm %ds", h, mn, s)
	} else if mn > 0 {
		return fmt.Sprintf("%dm %ds", mn, s)
	}
	return fmt.Sprintf("%ds", s)
}

func truncate(s string, max int) string {
	if max <= 3 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max-3]) + "..."
}

// ---------- Card rendering -----------------------------------------------------

// cardInnerWidth is the lipgloss Width() (inner content, excluding borders).
const cardInnerWidth = 34

func (m Model) renderRipCard(card *RipCard, focused bool) string {
	hl := lipgloss.NewStyle().Foreground(lipgloss.Color("205")).Bold(true)
	dim := lipgloss.NewStyle().Faint(true)
	okStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("82"))
	errStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("196"))
	warnStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("226"))
	blueStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("39"))

	badge := stateBadge(card.State)
	var badgeStyled string
	switch card.State {
	case CardStateRipping, CardStateScanning:
		badgeStyled = blueStyle.Bold(true).Render(badge)
	case CardStateComplete:
		badgeStyled = okStyle.Bold(true).Render(badge)
	case CardStateError:
		badgeStyled = errStyle.Bold(true).Render(badge)
	case CardStateDiscTypeSelect, CardStateSelectingTitles:
		badgeStyled = warnStyle.Bold(true).Render(badge)
	default:
		badgeStyled = dim.Render(badge)
	}

	// Header: "sr0                [RIPPING]"
	dev := shortDevice(card.DriveID)
	pad := cardInnerWidth - len(dev) - len(badge) - 2
	if pad < 1 {
		pad = 1
	}
	headerLine := hl.Render(dev) + strings.Repeat(" ", pad) + badgeStyled

	var bodyLines []string

	switch card.State {
	case CardStateWaiting:
		bodyLines = append(bodyLines, dim.Render("Waiting for disc..."))

	case CardStateDiscTypeSelect:
		prefix := "  "
		if focused {
			prefix = hl.Render("▶ ")
		}
		if !card.DiscTypeChosen {
			bodyLines = append(bodyLines, prefix+"Transcode after ripping?")
			bodyLines = append(bodyLines, fmt.Sprintf("  %s Yes  %s Rip only", hl.Render("[Y]"), hl.Render("[N]")))
			bodyLines = append(bodyLines, dim.Render("  [Enter]=Yes"))
		} else {
			bodyLines = append(bodyLines, prefix+"Select disc type:")
			bodyLines = append(bodyLines, fmt.Sprintf("  %s Blu-ray", hl.Render("[1]")))
			bodyLines = append(bodyLines, fmt.Sprintf("  %s DVD  %s 4K UHD", hl.Render("[2]"), hl.Render("[3]")))
		}

	case CardStateScanning:
		status := card.Status
		if status == "" {
			status = "Scanning disc..."
		}
		bodyLines = append(bodyLines, truncate(status, cardInnerWidth))
		if card.Progress > 0 {
			barStr := card.ProgressBar.ViewAs(card.Progress / 100.0)
			bodyLines = append(bodyLines, truncate(barStr, cardInnerWidth))
			bodyLines = append(bodyLines, fmt.Sprintf("  %.0f%%", card.Progress))
		}

	case CardStateSelectingTitles:
		prefix := "  "
		if focused {
			prefix = hl.Render("▶ ")
		}
		bodyLines = append(bodyLines, prefix+truncate(card.DiskName, cardInnerWidth-2))
		bodyLines = append(bodyLines, "Select titles:")
		maxShow := 3
		for i, t := range card.AvailableTitles {
			if i >= maxShow {
				bodyLines = append(bodyLines, dim.Render(fmt.Sprintf("  ... %d more", len(card.AvailableTitles)-maxShow)))
				break
			}
			checkbox := "[ ]"
			if t.Selected {
				checkbox = okStyle.Render("[✓]")
			}
			cur := "  "
			if i == card.TitleCursor {
				cur = "→ "
			}
			line := fmt.Sprintf("%s%s %s", cur, checkbox, truncate(t.Duration+" "+t.Name, cardInnerWidth-7))
			if i == card.TitleCursor {
				line = hl.Render(line)
			}
			bodyLines = append(bodyLines, line)
		}

	case CardStateRipping:
		if card.DiskName != "" {
			bodyLines = append(bodyLines, truncate(card.DiskName+" · "+card.DiskType, cardInnerWidth))
		}
		if card.SourceFileName != "" {
			bodyLines = append(bodyLines, dim.Render(truncate("src: "+card.SourceFileName, cardInnerWidth)))
		}
		// ASCII progress bar
		barWidth := cardInnerWidth - 6
		if barWidth < 8 {
			barWidth = 8
		}
		pct := card.Progress
		filled := int(math.Round(float64(barWidth) * pct / 100.0))
		if filled > barWidth {
			filled = barWidth
		}
		bar := blueStyle.Render(strings.Repeat("█", filled)) + dim.Render(strings.Repeat("░", barWidth-filled))
		bodyLines = append(bodyLines, fmt.Sprintf("%s %3.0f%%", bar, pct))

		var metaLine string
		if card.ETA != "" && card.TotalTitles > 0 {
			metaLine = fmt.Sprintf("ETA:%s  %d/%d", card.ETA, card.CurrentTitle, card.TotalTitles)
		} else if card.ETA != "" {
			metaLine = fmt.Sprintf("ETA: %s", card.ETA)
		} else if card.TotalTitles > 0 {
			metaLine = fmt.Sprintf("Title %d/%d", card.CurrentTitle, card.TotalTitles)
		}
		if metaLine != "" {
			bodyLines = append(bodyLines, dim.Render(metaLine))
		}
		if card.Status != "" {
			bodyLines = append(bodyLines, dim.Render("> "+truncate(card.Status, cardInnerWidth-2)))
		}

	case CardStateComplete:
		bodyLines = append(bodyLines, okStyle.Render("✓ Rip complete!"))
		bodyLines = append(bodyLines, dim.Render("Ejected. Removing in 5s..."))

	case CardStateError:
		bodyLines = append(bodyLines, errStyle.Render("Error:"))
		if card.Err != nil {
			bodyLines = append(bodyLines, truncate(card.Err.Error(), cardInnerWidth))
		}
	}

	// Border color
	borderColor := lipgloss.Color("240") // default gray
	if card.State == CardStateComplete {
		borderColor = lipgloss.Color("82") // green
	} else if card.State == CardStateError {
		borderColor = lipgloss.Color("196") // red
	} else if card.State == CardStateDiscTypeSelect || card.State == CardStateSelectingTitles {
		if focused {
			borderColor = lipgloss.Color("205") // magenta = focused input
		} else {
			borderColor = lipgloss.Color("226") // yellow = needs input, not focused
		}
	} else if card.State == CardStateRipping || card.State == CardStateScanning {
		if focused {
			borderColor = lipgloss.Color("205") // magenta = focused
		} else {
			borderColor = lipgloss.Color("39") // blue = active but not focused
		}
	}

	content := headerLine + "\n" + strings.Join(bodyLines, "\n")
	style := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderColor).
		Width(cardInnerWidth).
		Padding(0, 0)

	return style.Render(content)
}

// renderRipSection renders the card grid.
func (m Model) renderRipSection() string {
	if len(m.ripCards) == 0 {
		dim := lipgloss.NewStyle().Faint(true)
		return dim.Render("Waiting for disc insertion...")
	}

	// cardInnerWidth + 2 borders = actual terminal columns per card
	colWidth := cardInnerWidth + 2
	cols := m.width / colWidth
	if cols < 1 {
		cols = 1
	}

	var rows []string
	var rowCards []string

	for _, driveID := range m.cardOrder {
		card, ok := m.ripCards[driveID]
		if !ok {
			continue
		}
		rowCards = append(rowCards, m.renderRipCard(card, m.activeInput == driveID))
		if len(rowCards) == cols {
			rows = append(rows, lipgloss.JoinHorizontal(lipgloss.Top, rowCards...))
			rowCards = []string{}
		}
	}
	// Remaining partial row
	if len(rowCards) > 0 {
		rows = append(rows, lipgloss.JoinHorizontal(lipgloss.Top, rowCards...))
	}

	return strings.Join(rows, "\n")
}

// renderLicensePrompt renders the license input as a full-screen overlay section.
func (m Model) renderLicensePrompt() string {
	warnStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Bold(true)
	dimStyle := lipgloss.NewStyle().Faint(true)
	inputStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("205"))

	var lines []string
	if m.licenseManual {
		lines = append(lines, warnStyle.Render("Change MakeMKV License Key"))
	} else {
		lines = append(lines, warnStyle.Render("MakeMKV is not activated."))
	}
	lines = append(lines, "")
	lines = append(lines, "Enter your MakeMKV license key and press Enter:")
	lines = append(lines, dimStyle.Render("(Beta keys: https://forum.makemkv.com/forum/viewtopic.php?t=1053)"))
	lines = append(lines, "")
	display := m.licenseInput + "█"
	lines = append(lines, fmt.Sprintf("Key: %s", inputStyle.Render(display)))
	lines = append(lines, "")
	lines = append(lines, dimStyle.Render("Written to ~/.MakeMKV/settings.conf, not stored in config.yaml."))
	return strings.Join(lines, "\n")
}

// ---------- View ---------------------------------------------------------------

func (m Model) View() string {
	var sections []string

	headerStyle := lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("205")).
		Padding(0, 1)

	sections = append(sections, headerStyle.Render("MakeMKV Auto-Ripper"))
	sections = append(sections, strings.Repeat("─", m.width))

	if m.showLicense {
		sections = append(sections, m.renderLicensePrompt())
	} else if m.showPresets {
		sections = append(sections, m.renderPresetManager())
	} else if m.showSettings {
		sections = append(sections, m.renderSettings())
	} else if m.showTitleSelect {
		sections = append(sections, m.renderTitleSelection())
	} else {
		sections = append(sections, m.renderRipSection())
	}

	sections = append(sections, strings.Repeat("─", m.width))

	if !m.showPresets {
		sections = append(sections, m.renderEncodingSection())
		sections = append(sections, strings.Repeat("─", m.width))
	}

	sections = append(sections, m.renderControls())

	if m.showLogs {
		currentContent := strings.Join(sections, "\n")
		usedLines := strings.Count(currentContent, "\n") + 1
		sections = append(sections, m.renderLogSection(usedLines))
	}

	return strings.Join(sections, "\n")
}

// ---------- Preset manager render ----------------------------------------------

func (m Model) renderPresetManager() string {
	switch m.presetMgrView {
	case presetPicker:
		return m.renderPresetPicker()
	case presetInstall:
		return m.renderPresetInstall()
	default:
		return m.renderPresetOverview()
	}
}

func (m Model) renderPresetOverview() string {
	hl := lipgloss.NewStyle().Foreground(lipgloss.Color("205")).Bold(true)
	dim := lipgloss.NewStyle().Faint(true)
	ok := lipgloss.NewStyle().Foreground(lipgloss.Color("82"))
	bad := lipgloss.NewStyle().Foreground(lipgloss.Color("196"))
	bold := lipgloss.NewStyle().Bold(true)

	var lines []string
	lines = append(lines, bold.Render("PRESET MANAGER"))
	lines = append(lines, dim.Render(fmt.Sprintf("Directory: %s", setup.DefaultPresetsDir())))
	lines = append(lines, "")

	lines = append(lines, bold.Render("DISC TYPE ASSIGNMENTS"))
	discLabels := []string{"Blu-ray", "DVD    ", "4K UHD "}
	discTypes := [3]disk.DiscType{disk.DiscTypeBluRay, disk.DiscTypeDVD, disk.DiscTypeUHD4K}
	for i, label := range discLabels {
		cur := "  "
		if m.presetMgrCursor == i {
			cur = "→ "
		}
		assign := m.presetAssignments[discTypes[i]]
		row := fmt.Sprintf("%s%s  %s", cur, label, m.formatAssignStr(assign))
		if m.presetMgrCursor == i {
			row = hl.Render(fmt.Sprintf("%s%s  %s", cur, label, m.formatAssignStr(assign)))
		}
		lines = append(lines, row)
	}

	lines = append(lines, "")

	lines = append(lines, bold.Render(fmt.Sprintf("INSTALLED PRESETS (%d)", len(m.presetCustomList))))
	if len(m.presetCustomList) == 0 {
		lines = append(lines, dim.Render("  No presets installed. Press I to install."))
	} else {
		for i, entry := range m.presetCustomList {
			cursorPos := 3 + i
			cur := "  "
			if m.presetMgrCursor == cursorPos {
				cur = "→ "
			}
			row := fmt.Sprintf("%s%s", cur, entry.Name)
			if m.presetMgrCursor == cursorPos {
				row = hl.Render(row)
			}
			lines = append(lines, row)
		}
	}

	lines = append(lines, "")

	if len(m.presetBuiltinList) > 0 {
		lines = append(lines, dim.Render(fmt.Sprintf("HandBrake built-in presets: %d available (select a disc type and press Enter to browse)", len(m.presetBuiltinList))))
	} else {
		lines = append(lines, dim.Render("Built-in presets: not loaded yet (press R to refresh)"))
	}

	if m.presetStatusMsg != "" {
		lines = append(lines, "")
		if strings.HasPrefix(m.presetStatusMsg, "Error") {
			lines = append(lines, bad.Render(m.presetStatusMsg))
		} else {
			lines = append(lines, ok.Render(m.presetStatusMsg))
		}
	}

	return strings.Join(lines, "\n")
}

func (m Model) formatAssignStr(assign PresetInfo) string {
	switch {
	case assign.File != "":
		if assign.Name != "" {
			return assign.File + " / " + assign.Name
		}
		return assign.File
	case assign.Name != "":
		return assign.Name + " (built-in)"
	default:
		return "[not set]"
	}
}

func (m Model) renderPresetPicker() string {
	hl := lipgloss.NewStyle().Foreground(lipgloss.Color("205")).Bold(true)
	dim := lipgloss.NewStyle().Faint(true)
	bold := lipgloss.NewStyle().Bold(true)
	builtinStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("39"))

	type pickerRow struct {
		text      string
		cursorIdx int
	}

	var allRows []pickerRow
	cursorToRow := make(map[int]int)

	addRow := func(idx int, plainName string, rowStyle lipgloss.Style) {
		var text string
		if m.presetPickerCursor == idx {
			text = hl.Render("→ " + plainName)
		} else {
			text = "  " + rowStyle.Render(plainName)
		}
		cursorToRow[idx] = len(allRows)
		allRows = append(allRows, pickerRow{text: text, cursorIdx: idx})
	}
	addHeader := func(text string) {
		allRows = append(allRows, pickerRow{text: text, cursorIdx: -1})
	}
	plain := lipgloss.NewStyle()

	addRow(0, "[Clear assignment]", plain)

	if len(m.presetCustomList) > 0 {
		addHeader("")
		addHeader(bold.Render("INSTALLED PRESETS"))
		for i, entry := range m.presetCustomList {
			addRow(1+i, entry.Name, plain)
		}
	}

	base := 1 + len(m.presetCustomList)
	if len(m.presetBuiltinList) > 0 {
		addHeader("")
		addHeader(bold.Render("BUILT-IN PRESETS"))
		for i, entry := range m.presetBuiltinList {
			addRow(base+i, entry.Name, builtinStyle)
		}
	} else {
		addHeader("")
		addHeader(dim.Render("(No built-in presets loaded — press Esc then R to reload)"))
	}

	const fixedOverhead = 7
	viewHeight := m.height - fixedOverhead
	if viewHeight < 5 {
		viewHeight = 5
	}

	cursorRow := 0
	if r, ok := cursorToRow[m.presetPickerCursor]; ok {
		cursorRow = r
	}

	viewStart := cursorRow - viewHeight/2
	if viewStart < 0 {
		viewStart = 0
	}
	if viewStart+viewHeight > len(allRows) {
		viewStart = len(allRows) - viewHeight
	}
	if viewStart < 0 {
		viewStart = 0
	}
	viewEnd := viewStart + viewHeight
	if viewEnd > len(allRows) {
		viewEnd = len(allRows)
	}

	var lines []string
	lines = append(lines, bold.Render(fmt.Sprintf("SELECT PRESET FOR: %s", discTypeName(m.presetAssignTarget))))
	lines = append(lines, dim.Render("Press Enter to assign, Esc to cancel."))
	lines = append(lines, "")

	if viewStart > 0 {
		lines = append(lines, dim.Render(fmt.Sprintf("  ↑ %d more above", viewStart)))
	}
	for _, row := range allRows[viewStart:viewEnd] {
		lines = append(lines, row.text)
	}
	if viewEnd < len(allRows) {
		lines = append(lines, dim.Render(fmt.Sprintf("  ↓ %d more below", len(allRows)-viewEnd)))
	}

	return strings.Join(lines, "\n")
}

func (m Model) renderPresetInstall() string {
	hl := lipgloss.NewStyle().Foreground(lipgloss.Color("205")).Bold(true)
	dim := lipgloss.NewStyle().Faint(true)
	ok := lipgloss.NewStyle().Foreground(lipgloss.Color("82"))
	bad := lipgloss.NewStyle().Foreground(lipgloss.Color("196"))
	bold := lipgloss.NewStyle().Bold(true)

	var lines []string
	lines = append(lines, bold.Render("INSTALL PRESET"))
	lines = append(lines, "")
	lines = append(lines, "Drag a .json HandBrake preset file onto this window,")
	lines = append(lines, "or type/paste the file path and press Enter.")
	lines = append(lines, "")

	cur := "▌"
	if m.presetDropBuf != "" {
		cur = "█"
	}
	lines = append(lines, fmt.Sprintf("Path: %s", hl.Render(m.presetDropBuf+cur)))
	lines = append(lines, "")
	lines = append(lines, dim.Render(fmt.Sprintf("Presets directory: %s", setup.DefaultPresetsDir())))

	if m.presetStatusMsg != "" {
		lines = append(lines, "")
		if strings.HasPrefix(m.presetStatusMsg, "Error") {
			lines = append(lines, bad.Render(m.presetStatusMsg))
		} else {
			lines = append(lines, ok.Render(m.presetStatusMsg))
		}
	}

	return strings.Join(lines, "\n")
}

// ---------- Encoding section ---------------------------------------------------

func (m Model) renderEncodingSection() string {
	title := lipgloss.NewStyle().Bold(true).Render("ENCODING QUEUE")

	queueItems := m.encodeQueue.GetAll()
	queueSize := len(queueItems)

	var lines []string
	lines = append(lines, fmt.Sprintf("%s (%d items)", title, queueSize))

	if m.currentEncode != nil && m.currentEncode.Status == encode.StatusEncoding {
		lines = append(lines, fmt.Sprintf("▶ Current: %s (%s/AV1)", m.currentEncode.TitleName, m.currentEncode.DiscType))
		if m.encodeETA != "" {
			lines = append(lines, fmt.Sprintf("  ETA: %s", m.encodeETA))
		}
		lines = append(lines, fmt.Sprintf("  %s", m.encodeProgressBar.ViewAs(m.currentEncode.Progress/100.0)))

		if m.encodePaused {
			lines = append(lines, "  [PAUSED] Press Space to resume")
		} else {
			lines = append(lines, "  [Space] Pause/Resume")
		}
		lines = append(lines, "")
	}

	queuedCount := 0
	completedCount := 0
	failedCount := 0

	for _, item := range queueItems {
		if m.currentEncode != nil && item.ID == m.currentEncode.ID && item.Status == encode.StatusEncoding {
			continue
		}
		switch item.Status {
		case encode.StatusQueued:
			lines = append(lines, fmt.Sprintf("⏸ Queued: %s (%s)", item.TitleName, item.DiscType))
			queuedCount++
		case encode.StatusComplete:
			lines = append(lines, fmt.Sprintf("✓ Complete: %s (%s)", item.TitleName, item.DiscType))
			completedCount++
		case encode.StatusFailed:
			errorMsg := item.Error
			if len(errorMsg) > 40 {
				errorMsg = errorMsg[:37] + "..."
			}
			lines = append(lines, fmt.Sprintf("✗ Failed: %s - %s", item.TitleName, errorMsg))
			failedCount++
		}
	}

	hasCurrentEncode := m.currentEncode != nil && m.currentEncode.Status == encode.StatusEncoding
	if queuedCount == 0 && completedCount == 0 && failedCount == 0 && !hasCurrentEncode {
		lines = append(lines, "No items in queue")
	}

	return strings.Join(lines, "\n")
}

// ---------- Log section --------------------------------------------------------

func (m Model) renderLogSection(usedLines int) string {
	logStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
	dim := lipgloss.NewStyle().Faint(true)

	// Pick log source: focused card's log, or global
	var logLines []string
	var label string
	if m.activeInput != "" {
		if card, ok := m.ripCards[m.activeInput]; ok {
			logLines = card.LogLines
			label = shortDevice(m.activeInput)
		}
	}
	if logLines == nil {
		logLines = m.logLines
		label = "system"
	}

	if len(logLines) == 0 {
		return "\n" + dim.Render(fmt.Sprintf("[ %s log — no entries ]", label))
	}

	availableLogLines := m.height - usedLines - 2
	if availableLogLines < 5 {
		availableLogLines = 5
	}

	start := 0
	if len(logLines) > availableLogLines {
		start = len(logLines) - availableLogLines
	}

	var lines []string
	lines = append(lines, dim.Render(fmt.Sprintf("[ %s log ]", label)))
	for _, line := range logLines[start:] {
		if len(line) > m.width-2 {
			line = line[:m.width-5] + "..."
		}
		lines = append(lines, logStyle.Render(line))
	}

	return "\n" + strings.Join(lines, "\n")
}

// ---------- Settings overlay ---------------------------------------------------

func (m Model) renderSettings() string {
	hl := lipgloss.NewStyle().Foreground(lipgloss.Color("205")).Bold(true)
	dim := lipgloss.NewStyle().Faint(true)
	bold := lipgloss.NewStyle().Bold(true)
	on := lipgloss.NewStyle().Foreground(lipgloss.Color("82")).Bold(true)
	off := lipgloss.NewStyle().Faint(true)

	toggle := func(v bool) string {
		if v {
			return on.Render("[ON] ")
		}
		return off.Render("[OFF]")
	}

	var lines []string
	lines = append(lines, bold.Render("SETTINGS"))
	lines = append(lines, "")
	lines = append(lines, bold.Render("Transcode Prompt"))

	rows := []struct {
		label string
		value bool
		desc  string
	}{
		{"Skip transcode prompt", m.skipTranscodePrompt, "Skip Y/N question — use default below"},
		{"Default: transcode", m.defaultTranscode, "Used when skip prompt is ON"},
	}

	for i, row := range rows {
		cur := "  "
		if i == m.settingsCursor {
			cur = "→ "
		}
		disabled := i == 1 && !m.skipTranscodePrompt
		label := row.label
		desc := row.desc
		if disabled {
			label = dim.Render(label)
			desc = dim.Render(desc)
		}
		rowStr := fmt.Sprintf("%s%s %s  %s", cur, toggle(row.value), label, dim.Render(desc))
		if i == m.settingsCursor && !disabled {
			rowStr = hl.Render(fmt.Sprintf("%s%s %s  %s", cur, toggle(row.value), row.label, row.desc))
		}
		lines = append(lines, rowStr)
	}

	return strings.Join(lines, "\n")
}

// ---------- Title selection overlay --------------------------------------------

func (m Model) renderTitleSelection() string {
	card, ok := m.ripCards[m.titleSelectDrive]
	if !ok {
		return "No title data."
	}

	hl := lipgloss.NewStyle().Foreground(lipgloss.Color("205")).Bold(true)
	dim := lipgloss.NewStyle().Faint(true)
	bold := lipgloss.NewStyle().Bold(true)
	check := lipgloss.NewStyle().Foreground(lipgloss.Color("82"))

	var lines []string
	lines = append(lines, bold.Render("SELECT TITLES"))

	driveLabel := card.DriveID
	if card.DiskName != "" {
		driveLabel = fmt.Sprintf("%s  —  %s", card.DriveID, card.DiskName)
	}
	lines = append(lines, dim.Render(driveLabel))
	lines = append(lines, "")

	if len(card.AvailableTitles) == 0 {
		lines = append(lines, dim.Render("No titles available."))
	} else {
		for i, title := range card.AvailableTitles {
			checkbox := "[ ]"
			if title.Selected {
				checkbox = check.Render("[✓]")
			}
			cursor := "  "
			if i == card.TitleCursor {
				cursor = "→ "
			}
			meta := ""
			if title.Duration != "" && title.Size != "" {
				meta = fmt.Sprintf("  %s  %s", title.Duration, title.Size)
			} else if title.Duration != "" {
				meta = fmt.Sprintf("  %s", title.Duration)
			}
			row := fmt.Sprintf("%s%s %s%s", cursor, checkbox, title.Name, meta)
			if i == card.TitleCursor {
				row = hl.Render(row)
			}
			lines = append(lines, row)
		}
	}

	return strings.Join(lines, "\n")
}

// ---------- Controls -----------------------------------------------------------

func (m Model) renderControls() string {
	logStatus := "Show"
	if m.showLogs {
		logStatus = "Hide"
	}

	var controls string

	if m.showLicense {
		if m.licenseManual {
			controls = "[Type key]  [Enter] Save  [Esc] Cancel  [Ctrl+C] Quit"
		} else {
			controls = "[Type key]  [Enter] Activate  [Ctrl+C] Quit"
		}
	} else if m.showSettings {
		controls = "[↑↓/JK] Navigate  [Space/Enter] Toggle  [Esc/B] Back  [Q] Quit"
	} else if m.showTitleSelect {
		controls = "[↑↓/JK] Navigate  [Space] Toggle  [A] All  [N] None  [Enter] Confirm  [Q] Quit"
	} else if m.showPresets {
		switch m.presetMgrView {
		case presetInstall:
			controls = "[Enter] Install  [Esc] Cancel  [Ctrl+C] Quit"
		case presetPicker:
			controls = "[↑↓/JK] Navigate  [Enter] Assign  [Esc/B] Cancel"
		default:
			controls = "[↑↓/JK] Navigate  [Enter] Change preset  [D] Delete  [I] Install  [R] Reload  [B/Esc] Back"
		}
	} else {
		// Determine controls from focused card state
		var focusedCard *RipCard
		if m.activeInput != "" {
			focusedCard = m.ripCards[m.activeInput]
		}

		if focusedCard != nil {
			switch focusedCard.State {
			case CardStateDiscTypeSelect:
				if !focusedCard.DiscTypeChosen {
					controls = "[Y] Transcode  [N] Rip only  [Tab] Switch drive  [Q] Quit"
				} else {
					controls = "[1] Blu-ray  [2] DVD  [3] 4K UHD  [Tab] Switch drive  [Q] Quit"
				}
			case CardStateSelectingTitles:
				controls = "[↑↓/JK] Navigate  [Space] Toggle  [A] All  [N] None  [Enter] Confirm  [Tab] Switch"
		}
		}

		if controls == "" {
			if m.currentEncode != nil && m.currentEncode.Status == encode.StatusEncoding {
				pauseText := "Pause"
				if m.encodePaused {
					pauseText = "Resume"
				}
				controls = fmt.Sprintf("[Q] Quit  [Space] %s  [Esc] Stop  [D] Delete  [C] Clear  [T] Retry  [A] Scan  [L] %s Logs  [S] Settings  [M] Presets  [K] License Key", pauseText, logStatus)
			} else {
				controls = fmt.Sprintf("[Q] Quit  [C] Clear  [T] Retry  [A] Scan for Missing  [L] %s Logs  [S] Settings  [M] Presets  [K] License Key", logStatus)
			}
		}
	}

	controlsStyle := lipgloss.NewStyle().Faint(true)
	return controlsStyle.Render(controls)
}
