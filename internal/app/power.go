package app

import (
	"context"
	"fmt"
	"os/exec"
	"sync"
	"time"

	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/logs"
)

// Power actions a user can ask for once every movie is processed.
const (
	powerNone    = ""
	powerSuspend = "suspend"
	powerOff     = "poweroff"
)

// powerGrace is how long the UI shows "shutting down" with a Cancel
// before the action runs; powerPoll is how often the work is checked.
const (
	powerGrace = time.Minute
	powerPoll  = 5 * time.Second
)

// powerPlan is the action to take when the work is done. It is armed only
// once some work was seen after it was set, so choosing it while nothing
// runs never powers off at once.
type powerPlan struct {
	mu        sync.Mutex
	action    string
	armed     bool
	idleSince time.Time
}

// SetWhenDone sets what this machine does once every rip, detection and
// encode is done (held movies do not count): "", "suspend" or "poweroff".
func (a *App) SetWhenDone(action string) error {
	switch action {
	case powerNone, powerSuspend, powerOff:
	default:
		return fmt.Errorf("unknown power action %q", action)
	}
	a.power.mu.Lock()
	a.power.action, a.power.armed = action, false
	a.power.idleSince = time.Time{}
	a.power.mu.Unlock()
	a.emit("power:update", map[string]interface{}{"action": action})
	return nil
}

// GetWhenDone returns the action set with SetWhenDone.
func (a *App) GetWhenDone() string {
	a.power.mu.Lock()
	defer a.power.mu.Unlock()
	return a.power.action
}

// workPending reports whether a drive is busy or a movie still waits to
// be detected or encoded.
func (a *App) workPending() bool {
	a.activeDrivesMu.Lock()
	drives := len(a.activeDrives)
	a.activeDrivesMu.Unlock()
	if drives > 0 || a.tasks.Pending() {
		return true
	}
	for _, item := range a.queue.GetAll() {
		switch item.Status {
		case encode.StatusEncoding, encode.StatusPaused:
			return true
		case encode.StatusQueued:
			if !item.Held {
				return true
			}
		}
	}
	return false
}

// watchPower runs the chosen power action once the work is done and has
// stayed done for powerGrace.
func (a *App) watchPower(ctx context.Context) {
	ticker := time.NewTicker(powerPoll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if action := a.powerDue(a.workPending(), time.Now()); action != "" {
			a.recordLog(logs.Infof("", "All movies processed: %s", action))
			if err := exec.Command("systemctl", action).Run(); err != nil {
				a.recordLog(logs.Errorf("", "systemctl %s failed: %v", action, err))
			}
		}
	}
}

// powerDue advances the plan by one check and returns the action to run
// now, if any. The action is cleared once it is due.
func (a *App) powerDue(pending bool, now time.Time) string {
	a.power.mu.Lock()
	defer a.power.mu.Unlock()
	switch {
	case a.power.action == powerNone:
		return ""
	case pending:
		a.power.armed, a.power.idleSince = true, time.Time{}
		return ""
	case !a.power.armed:
		return ""
	case a.power.idleSince.IsZero():
		a.power.idleSince = now
		a.emit("power:pending", map[string]interface{}{
			"action": a.power.action, "seconds": int(powerGrace.Seconds())})
		return ""
	case now.Sub(a.power.idleSince) < powerGrace:
		return ""
	}
	action := a.power.action
	a.power.action, a.power.armed = powerNone, false
	a.power.idleSince = time.Time{}
	a.emit("power:update", map[string]interface{}{"action": powerNone})
	return action
}
