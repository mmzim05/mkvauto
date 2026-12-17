package app

import (
	"testing"

	"github.com/mmzim/mkvauto/internal/config"
)

func TestAJobKeepsTheSettingsItStartedWith(t *testing.T) {
	a, _ := recordingApp()
	a.settings = config.NewStore(&config.Config{RawDir: "/old"})
	started := a.cfg()
	a.ApplyAllSettings(config.AllSettings{RawDir: "/new"})
	if started.RawDir != "/old" {
		t.Errorf("the running job's snapshot changed to %q", started.RawDir)
	}
	if got := a.cfg().RawDir; got != "/new" {
		t.Errorf("the next job sees %q; want /new", got)
	}
}
