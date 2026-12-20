package app

import (
	"context"
	"testing"
	"time"

	"github.com/mmzim/mkvauto/internal/profile"
)

func TestTunePresetQuestionTakesTheAnswerOrBalanced(t *testing.T) {
	old := promptTimeout
	promptTimeout = 20 * time.Millisecond
	defer func() { promptTimeout = old }()
	plans := []profile.PresetPlan{{Name: "quality"}, {Name: "balanced"}, {Name: "saver"}}

	a, events := recordingApp()
	a.tunePresetCh = make(chan string, 1)
	go func() { time.Sleep(5 * time.Millisecond); a.SubmitTunePreset("saver") }()
	got, err := a.askTunePreset("i1", "Film")(context.Background(), plans)
	if err != nil || got != "saver" {
		t.Fatalf("answered: %q %v", got, err)
	}
	got, err = a.askTunePreset("i1", "Film")(context.Background(), plans)
	if err != nil || got != "balanced" {
		t.Fatalf("no answer: %q %v", got, err)
	}
	_ = events
}

func TestTunePresetQuestionEndsWithTheContext(t *testing.T) {
	a, _ := recordingApp()
	a.tunePresetCh = make(chan string, 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.askTunePreset("i1", "Film")(ctx, nil); err == nil {
		t.Fatal("a cancelled run must not take the balanced default")
	}
}
