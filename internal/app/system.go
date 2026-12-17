package app

import (
	"fmt"

	"github.com/mmzim/mkvauto/internal/logs"
	"github.com/mmzim/mkvauto/internal/setup"
)

// checkOptions are the programs and drives this app is configured to use.
func (a *App) checkOptions() setup.CheckOptions {
	return setup.CheckOptions{
		MakeMKV:   a.cfg().MakeMKV.BinaryPath,
		HandBrake: a.cfg().HandBrake.BinaryPath,
		Drives:    a.Drives(),
	}
}

// SystemCheck lists what this machine needs for mkvauto to work (programs,
// the sg kernel module, drive access) and which of it is missing.
func (a *App) SystemCheck() []setup.Check {
	return setup.RunChecks(a.checkOptions())
}

// FixSystem repairs one failing check with a desktop password prompt and
// returns the checks again.
func (a *App) FixSystem(id string) ([]setup.Check, error) {
	err := setup.FixCheck(id, a.checkOptions())
	return a.SystemCheck(), err
}

// logSystemProblems writes each failing check to the log, for runs with no
// window to show them in (Docker).
func (a *App) logSystemProblems() {
	for _, c := range setup.Failing(a.SystemCheck()) {
		line := fmt.Sprintf("Setup problem: %s: %s", c.Name, c.Detail)
		if c.Fix != "" {
			line += ". Fix: " + c.Fix
		}
		a.recordLog(logs.Warnf("", "%s", line))
	}
}
