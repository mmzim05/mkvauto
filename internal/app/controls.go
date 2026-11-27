package app

import (
	"fmt"
	"os"
	"sync/atomic"

	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/encode"
)

// encodePaused mirrors the worker's pause state for the page.
var encodePaused atomic.Bool

// PauseRip suspends the rip on device.
func (a *App) PauseRip(device string) error {
	if err := a.makemkvClient.PauseRip(device); err != nil {
		return err
	}
	a.emit("drive:paused", map[string]interface{}{"driveID": device, "paused": true})
	return nil
}

// ResumeRip continues a paused rip on device.
func (a *App) ResumeRip(device string) error {
	if err := a.makemkvClient.ResumeRip(device); err != nil {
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
	for _, device := range a.makemkvClient.RippingDevices() {
		if err := a.PauseRip(device); err != nil {
			a.recordLog(fmt.Sprintf("[%s] Could not pause: %v", device, err))
		}
	}
	a.emit("all:paused", map[string]interface{}{"paused": true})
}

// ResumeAll resumes encoding and every paused rip.
func (a *App) ResumeAll() {
	a.ResumeEncode()
	for _, device := range a.makemkvClient.RippingDevices() {
		if err := a.ResumeRip(device); err != nil {
			a.recordLog(fmt.Sprintf("[%s] Could not resume: %v", device, err))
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
	if a.queue.IsEncoding(movie.Path) {
		return fmt.Errorf("%s is encoding right now; stop it first", movie.ID)
	}
	for _, item := range a.queue.GetAll() {
		if item.SourcePath == movie.Path {
			if err := a.queue.Remove(item.ID); err != nil {
				return err
			}
		}
	}
	if err := os.RemoveAll(a.lib().Dir(movie.ID)); err != nil {
		return fmt.Errorf("delete %s: %w", movie.ID, err)
	}
	a.recordLog(fmt.Sprintf("Deleted %s", movie.ID))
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
		if item.Status == encode.StatusEncoding {
			return fmt.Errorf("%s is encoding; stop it first", item.TitleName)
		}
		if err := a.queue.Remove(id); err != nil {
			return err
		}
		a.emit("queue:update", map[string]interface{}{})
		return nil
	}
	return fmt.Errorf("no queue item %s", id)
}

// EjectDrive opens a drive's tray. A disc that is being scanned or ripped
// is cancelled first (the cancel ejects it).
func (a *App) EjectDrive(device string) error {
	configured := false
	for _, path := range a.config.Drive.GetPaths() {
		if path == device {
			configured = true
		}
	}
	if !configured {
		return fmt.Errorf("%s is not a configured drive", device)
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
	a.recordLog(fmt.Sprintf("[%s] Ejected", device))
	a.emit("drive:reset", map[string]interface{}{"driveID": device, "status": "Ejected"})
	return nil
}
