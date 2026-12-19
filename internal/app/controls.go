package app

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"sync/atomic"

	"github.com/godbus/dbus/v5"
	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/logs"
)

// encodePaused mirrors the worker's pause state for the page.
var encodePaused atomic.Bool

// PauseRip suspends the rip on device.
func (a *App) PauseRip(device string) error {
	if err := a.ripper.PauseRip(device); err != nil {
		return err
	}
	a.emit("drive:paused", map[string]interface{}{"driveID": device, "paused": true})
	return nil
}

// ResumeRip continues a paused rip on device.
func (a *App) ResumeRip(device string) error {
	if err := a.ripper.ResumeRip(device); err != nil {
		return err
	}
	a.emit("drive:paused", map[string]interface{}{"driveID": device, "paused": false})
	return nil
}

// PauseEncode pauses the running encode and stops new ones from starting.
func (a *App) PauseEncode() {
	a.SendWorkerControl(encode.WorkerPause)
	encodePaused.Store(true)
	a.emit("encode:paused", map[string]interface{}{"paused": true})
}

// ResumeEncode undoes PauseEncode.
func (a *App) ResumeEncode() {
	a.SendWorkerControl(encode.WorkerResume)
	encodePaused.Store(false)
	a.emit("encode:paused", map[string]interface{}{"paused": false})
}

// PauseAll pauses encoding and every running rip.
func (a *App) PauseAll() {
	a.PauseEncode()
	for _, device := range a.ripper.RippingDevices() {
		if err := a.PauseRip(device); err != nil {
			a.recordLog(logs.Errorf(device, "Could not pause: %v", err))
		}
	}
	a.emit("all:paused", map[string]interface{}{"paused": true})
}

// ResumeAll resumes encoding and every paused rip.
func (a *App) ResumeAll() {
	a.ResumeEncode()
	for _, device := range a.ripper.RippingDevices() {
		if err := a.ResumeRip(device); err != nil {
			a.recordLog(logs.Errorf(device, "Could not resume: %v", err))
		}
	}
	a.emit("all:paused", map[string]interface{}{"paused": false})
}

// DeleteMovie deletes a ripped movie's folder (raw rip, encode, extras and
// artwork) from disk, and drops its waiting queue items.
func (a *App) DeleteMovie(id string) error {
	movie, err := a.lib().Get(id)
	if err != nil {
		return err
	}
	if a.queue.IsEncoding(movie.Path) || a.queue.ExtraEncoding(movie.ID) {
		return fmt.Errorf("%s is encoding right now; stop it first", movie.ID)
	}
	for _, item := range a.queue.GetAll() {
		if movie.Path != "" && item.SourcePath == movie.Path {
			if err := a.queue.Remove(item.ID); err != nil {
				return err
			}
		}
	}
	if err := a.queue.RemoveExtras(movie.ID); err != nil {
		return err
	}
	if err := os.RemoveAll(a.lib().Dir(movie.ID)); err != nil {
		return fmt.Errorf("delete %s: %w", movie.ID, err)
	}
	a.recordLog(logs.Infof("", "Deleted %s", movie.ID))
	a.emit("rips:update", map[string]interface{}{})
	a.emit("queue:update", map[string]interface{}{})
	return nil
}

// RemoveQueueItem takes a finished or waiting item off the encode list.
// Files are kept.
func (a *App) RemoveQueueItem(id string) error {
	for _, item := range a.queue.GetAll() {
		if item.ID != id {
			continue
		}
		if item.Status == encode.StatusEncoding || item.Worker != "" {
			return fmt.Errorf("%s is being processed; stop it first", item.TitleName)
		}
		if err := a.queue.Remove(id); err != nil {
			return err
		}
		a.emit("queue:update", map[string]interface{}{})
		return nil
	}
	return fmt.Errorf("no queue item %s", id)
}

// SetQueueItemHeld holds a waiting movie back from detection and encoding,
// or releases it.
func (a *App) SetQueueItemHeld(id string, held bool) error {
	if err := a.queue.SetHeld(id, held); err != nil {
		return err
	}
	a.emit("queue:update", map[string]interface{}{})
	return nil
}

// StopQueueItem stops a running encode and puts it back in the queue on
// hold. This machine's encode is cancelled through its encoder, which then
// requeues it; a remote worker's job is taken back at once (the worker
// stops at its next heartbeat).
func (a *App) StopQueueItem(id string) error {
	for _, item := range a.queue.GetAll() {
		if item.ID != id {
			continue
		}
		if item.Worker == "" {
			a.SendWorkerControl(encode.WorkerStop)
			return nil
		}
		if err := a.queue.Stop(id); err != nil {
			return err
		}
		a.recordLog(logs.Infof("encode:"+id, "Stopped on %s, queued on hold", item.WorkerName))
		a.emit("queue:update", map[string]interface{}{})
		return nil
	}
	return fmt.Errorf("no queue item %s", id)
}

// RetryQueueItem puts a failed or stopped encode back in the queue.
func (a *App) RetryQueueItem(id string) error {
	if err := a.queue.Retry(id); err != nil {
		return err
	}
	a.emit("queue:update", map[string]interface{}{})
	return nil
}

// MoveQueueItem puts a waiting movie just before another one, or last
// when before is "": workers take movies in queue order.
func (a *App) MoveQueueItem(id, before string) error {
	if err := a.queue.Move(id, before); err != nil {
		return err
	}
	a.emit("queue:update", map[string]interface{}{})
	return nil
}

// EjectDrive opens a drive's tray. A disc that is being scanned or ripped
// is cancelled first (the cancel ejects it).
func (a *App) EjectDrive(device string) error {
	if !a.hasDrive(device) {
		return fmt.Errorf("%s is not a connected drive", device)
	}
	a.activeDrivesMu.Lock()
	busy := a.activeDrives[device]
	a.activeDrivesMu.Unlock()
	if busy {
		a.SendCancelRip(device)
		return nil
	}
	if err := disk.Eject(device); err != nil {
		return fmt.Errorf("eject %s: %w", device, err)
	}
	a.recordLog(logs.Infof(device, "Ejected"))
	a.emit("drive:reset", map[string]interface{}{"driveID": device, "status": "Ejected"})
	return nil
}

// OpenMovieFolder shows a library movie in the file manager of the machine
// running mkvauto, with its raw file selected. It takes a movie id, never
// a path, so a browser cannot open other folders.
func (a *App) OpenMovieFolder(id string) error {
	movie, err := a.lib().Get(id)
	if err != nil {
		return err
	}
	dir := a.lib().Dir(movie.ID)
	target := dir
	if movie.Path != "" {
		target = movie.Path
	}
	// FileManager1 (Nautilus, Dolphin, Thunar...) opens the folder with
	// the file selected; without it xdg-open shows the folder.
	if conn, err := dbus.SessionBus(); err == nil {
		uri := (&url.URL{Scheme: "file", Path: target}).String()
		call := conn.Object("org.freedesktop.FileManager1",
			"/org/freedesktop/FileManager1").Call(
			"org.freedesktop.FileManager1.ShowItems", 0, []string{uri}, "")
		if call.Err == nil {
			return nil
		}
	}
	cmd := exec.Command("xdg-open", dir)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("cannot open a file manager: %w", err)
	}
	go cmd.Wait()
	return nil
}
