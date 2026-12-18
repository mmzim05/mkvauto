package app

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/mmzim/mkvauto/internal/logs"
	"github.com/mmzim/mkvauto/internal/update"
)

// updateEvery is how often GitHub is asked for a newer release, so the
// update card and a desktop notification show within a minute of a
// release (one request for where releases/latest redirects, not the
// rate-limited API);
// restartPoll how often a pending restart checks whether work is done.
const (
	updateEvery = time.Minute
	restartPoll = 2 * time.Second
)

// UpdateState is what the page shows about updates.
type UpdateState struct {
	Current string `json:"current"`
	// Status: "", "checking", "current", "available", "downloading",
	// "installed" or "failed".
	Status  string `json:"status"`
	Version string `json:"version,omitempty"` // the newer release
	Error   string `json:"error,omitempty"`
	// Kind is how this copy was installed (update.KindSelf, …); only a
	// "self" copy installs updates itself.
	Kind string `json:"kind"`
	URL  string `json:"url,omitempty"` // the release page
	// Restarting: the update is in and mkvauto restarts once the running
	// rips, detections and encodes are done; it takes no new ones.
	Restarting bool `json:"restarting"`
}

// updater holds the update state and what a restart needs.
type updater struct {
	mu         sync.Mutex
	state      UpdateState
	webDir     string
	quit       func()
	restarting atomic.Bool
}

// SetUpdateWebDir names the folder the page is served from; an update
// stages its new page beside it.
func (a *App) SetUpdateWebDir(dir string) {
	a.update.mu.Lock()
	a.update.webDir = dir
	a.update.mu.Unlock()
}

// SetQuit gives the app the way to quit (the window's or the server's),
// for restarting into an update.
func (a *App) SetQuit(quit func()) {
	a.update.mu.Lock()
	a.update.quit = quit
	a.update.mu.Unlock()
}

// GetUpdate returns the update state.
func (a *App) GetUpdate() UpdateState {
	a.update.mu.Lock()
	defer a.update.mu.Unlock()
	state := a.update.state
	state.Current = update.Version
	state.Kind = update.Kind(a.update.webDir)
	state.Restarting = a.update.restarting.Load()
	if state.Version != "" {
		state.URL = update.ReleaseURL(state.Version)
	}
	return state
}

// setUpdate changes the state and tells the page.
func (a *App) setUpdate(change func(*UpdateState)) {
	a.update.mu.Lock()
	change(&a.update.state)
	a.update.mu.Unlock()
	a.emit("update:state", a.GetUpdate())
}

// watchUpdates asks GitHub for a newer release at start and then every
// updateEvery. MKVAUTO_NO_UPDATE_CHECK=1 turns it off.
func (a *App) watchUpdates(ctx context.Context) {
	if os.Getenv("MKVAUTO_NO_UPDATE_CHECK") == "1" {
		return
	}
	ticker := time.NewTicker(updateEvery)
	defer ticker.Stop()
	for {
		a.checkUpdate(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// checkUpdate asks for the newest release, unless an update is being
// installed or is in.
func (a *App) checkUpdate(ctx context.Context) {
	switch a.GetUpdate().Status {
	case "downloading", "installed":
		return
	}
	latest, err := update.Latest(ctx)
	found := false
	a.setUpdate(func(s *UpdateState) {
		switch {
		case err != nil:
			// Offline or no release yet: keep what is known, say nothing.
			if s.Status == "" {
				s.Status = "current"
			}
		case update.IsNewer(latest, update.Version):
			found = s.Version != latest
			s.Status, s.Version, s.Error = "available", latest, ""
		default:
			s.Status, s.Version, s.Error = "current", "", ""
		}
	})
	if found {
		desktopNotify("mkvauto "+latest+" is available",
			"Install it from the update card beside Settings.")
	}
}

// desktopNotify shows a desktop notification (notify-send), when this
// machine has a desktop to show it on.
func desktopNotify(title, body string) {
	if _, err := exec.LookPath("notify-send"); err != nil {
		return
	}
	cmd := exec.Command("notify-send", "--app-name=mkvauto",
		"--icon=mkvauto", title, body)
	if out, err := cmd.CombinedOutput(); err != nil {
		log.Printf("desktop notification: %v: %s", err, out)
	}
}

// InstallUpdate downloads the newer release and puts it in place in the
// background. Running rips and encodes go on; it applies on restart.
func (a *App) InstallUpdate() error {
	state := a.GetUpdate()
	if state.Status != "available" && state.Status != "failed" {
		return fmt.Errorf("no update to install")
	}
	if state.Kind != update.KindSelf {
		return fmt.Errorf("this copy is a %s install; update it that way", state.Kind)
	}
	a.setUpdate(func(s *UpdateState) { s.Status, s.Error = "downloading", "" })
	go func() {
		a.update.mu.Lock()
		webDir := a.update.webDir
		a.update.mu.Unlock()
		err := update.Install(context.Background(), state.Version, webDir)
		a.setUpdate(func(s *UpdateState) {
			if err != nil {
				s.Status, s.Error = "failed", err.Error()
				return
			}
			s.Status = "installed"
		})
		if err != nil {
			a.recordLog(logs.Errorf("", "Update to %s failed: %v", state.Version, err))
			return
		}
		a.recordLog(logs.Infof("", "Update %s installed; it runs from the next start", state.Version))
	}()
	return nil
}

// RestartForUpdate restarts into the installed update once nothing runs:
// until then no worker takes a new rip, detection or encode, and the ones
// running finish. Queued movies wait for the new version.
func (a *App) RestartForUpdate(ctx context.Context) error {
	if a.GetUpdate().Status != "installed" {
		return fmt.Errorf("no update is installed")
	}
	if !a.update.restarting.CompareAndSwap(false, true) {
		return nil
	}
	a.emit("update:state", a.GetUpdate())
	a.recordLog(logs.Infof("", "Restarting for the update once the running work is done"))
	go func() {
		ticker := time.NewTicker(restartPoll)
		defer ticker.Stop()
		for {
			if !a.busyNow() {
				a.restartNow()
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return nil
}

// OpenUpdatePage opens the newer release's page in this computer's
// browser.
func (a *App) OpenUpdatePage() error {
	state := a.GetUpdate()
	if state.URL == "" {
		return fmt.Errorf("no newer release")
	}
	return exec.Command("xdg-open", state.URL).Start()
}

// busyNow reports work that a restart would cut short: a drive scanning,
// asking questions or filing a rip, this machine detecting a movie's
// settings, or a movie task (an upload or a check). Encodes go on through
// a restart (this machine's is followed by the next session, remote
// workers keep their leases), and so do remote detections, and rips that
// are only makemkvcon running (ripstate.go).
func (a *App) busyNow() bool {
	if a.drivesBusy() || a.tasks.Working() {
		return true
	}
	for _, item := range a.queue.GetAll() {
		if item.Analyzing && item.Worker == localWorkerID {
			return true
		}
	}
	return false
}

// drivesBusy reports a drive with work a restart would cut short.
func (a *App) drivesBusy() bool {
	a.activeDrivesMu.Lock()
	devices := make([]string, 0, len(a.activeDrives))
	for device := range a.activeDrives {
		devices = append(devices, device)
	}
	a.activeDrivesMu.Unlock()
	for _, device := range devices {
		if !a.ripOnlyFollowed(device) {
			return true
		}
	}
	return false
}

// takesJobs reports whether this machine takes new work: not while a
// restart for an update waits for the running work.
func (a *App) takesJobs() bool {
	return !a.update.restarting.Load() && a.hub.LocalAutoEncode()
}

// restartNow starts the new version once this process has exited, then
// quits.
func (a *App) restartNow() {
	a.update.mu.Lock()
	quit := a.update.quit
	a.update.mu.Unlock()
	if quit == nil {
		return
	}
	// This machine's encode and rips keep running; the new session follows
	// them.
	if encoder := a.encoder.Load(); encoder != nil {
		encoder.Detach()
	}
	a.saveRips()
	a.ripper.Detach()
	if err := startAfterExit(); err != nil {
		a.recordLog(logs.Errorf("", "Could not restart for the update: %v", err))
		a.update.restarting.Store(false)
		a.emit("update:state", a.GetUpdate())
		return
	}
	quit()
}

// startAfterExit starts mkvauto again, with the same arguments, as soon as
// this process has exited (a new instance would otherwise just show the
// running window). Tests replace it.
var startAfterExit = func() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	script := `while kill -0 "$1" 2>/dev/null; do sleep 0.5; done; shift; exec "$@"`
	args := append([]string{"-c", script, "mkvauto-restart",
		strconv.Itoa(os.Getpid()), exe}, os.Args[1:]...)
	cmd := exec.Command("sh", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}
