package app

import (
	"testing"
	"time"
)

func TestPowerActionWaitsForWorkThenGrace(t *testing.T) {
	a, _ := recordingApp()
	if err := a.SetWhenDone("reboot"); err == nil {
		t.Fatal("an unknown power action was accepted")
	}
	if err := a.SetWhenDone(powerOff); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if a.powerDue(false, start) != "" {
		t.Fatal("powered off while nothing had run since it was set")
	}
	a.powerDue(true, start) // work runs
	if a.powerDue(false, start) != "" {
		t.Fatal("powered off without the grace period")
	}
	if a.powerDue(true, start.Add(10*time.Second)) != "" {
		t.Fatal("powered off while work was pending")
	}
	a.powerDue(false, start.Add(20*time.Second))
	if got := a.powerDue(false, start.Add(20*time.Second+powerGrace)); got != powerOff {
		t.Fatalf("action = %q after the grace period, want %q", got, powerOff)
	}
	if a.GetWhenDone() != powerNone {
		t.Fatal("the action stayed set after it ran")
	}
}
