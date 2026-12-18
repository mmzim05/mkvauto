package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/mmzim/mkvauto/internal/makemkv"
	"github.com/mmzim/mkvauto/internal/model"
	"github.com/mmzim/mkvauto/internal/tmdb"
)

// recordingApp returns an App whose events are recorded instead of sent.
func recordingApp() (*App, func() []string) {
	var mu sync.Mutex
	events := []string{}
	a := &App{logs: newLogStore(), driveRips: map[string]*driveRip{},
		emit: func(name string, _ interface{}) {
			mu.Lock()
			defer mu.Unlock()
			events = append(events, name)
		}}
	a.tasks = a.newTasks("")
	a.ripper = &fakeRipper{}
	return a, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), events...)
	}
}

func TestAskUserReturnsAnswer(t *testing.T) {
	a, _ := recordingApp()
	answers := make(chan int, 1)
	go func() {
		time.Sleep(10 * time.Millisecond)
		answers <- 42
	}()
	got, ok := askUser(context.Background(), a, "/dev/sr0", "tmdb:select",
		nil, answers)
	if !ok || got != 42 {
		t.Fatalf("askUser = %d, %v; want 42, true", got, ok)
	}
}

func TestAskUserTimesOutAndDropsLateAnswer(t *testing.T) {
	old := promptTimeout
	promptTimeout = 20 * time.Millisecond
	defer func() { promptTimeout = old }()

	a, events := recordingApp()
	answers := make(chan int, 1)
	if _, ok := askUser(context.Background(), a, "/dev/sr0", "tmdb:select",
		nil, answers); ok {
		t.Fatal("askUser answered without an answer")
	}
	got := events()
	if len(got) != 2 || got[1] != "prompt:expired" {
		t.Fatalf("events = %v, want question then prompt:expired", got)
	}

	// An answer to the timed-out question must not answer the next one.
	answers <- 7
	if _, ok := askUser(context.Background(), a, "/dev/sr0", "tmdb:select",
		nil, answers); ok {
		t.Fatal("late answer was taken as the answer to a new question")
	}
}

func TestAskUserStopsWhenRipCancelled(t *testing.T) {
	a, events := recordingApp()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ok := askUser(ctx, a, "/dev/sr0", "artwork:select", nil,
		make(chan int)); ok {
		t.Fatal("askUser answered after cancel")
	}
	if got := events(); got[len(got)-1] != "prompt:expired" {
		t.Fatalf("events = %v, want prompt:expired last", got)
	}
}

func TestChosenArtwork(t *testing.T) {
	options := []model.ArtworkOption{{Path: "/a.jpg"}, {Path: "/b.jpg"}}
	def := tmdb.Artwork{Path: "/a.jpg"}
	jpeg := []byte("\xff\xd8\xff\xe0 jpeg")

	tests := []struct {
		name    string
		path    string
		upload  []byte
		want    tmdb.Artwork
		wantErr bool
	}{
		{"offered path", "/b.jpg", nil, tmdb.Artwork{Path: "/b.jpg"}, false},
		{"path not offered", "/../../etc", nil, def, false},
		{"valid upload", "/b.jpg", jpeg, tmdb.Artwork{Upload: jpeg}, false},
		{"not an image", "", []byte("<html>"), def, true},
	}
	for _, tt := range tests {
		got, err := chosenArtwork(options, tt.path, tt.upload, def)
		if (err != nil) != tt.wantErr || got.Path != tt.want.Path ||
			string(got.Upload) != string(tt.want.Upload) {
			t.Errorf("%s: got %+v, %v; want %+v, error %v",
				tt.name, got, err, tt.want, tt.wantErr)
		}
	}
}

// SaveLicense must store the key even when no startup license prompt is
// waiting (the License dialog used to drop it silently).
func TestSaveLicenseWithoutPrompt(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a, events := recordingApp()
	a.licenseRespCh = make(chan string, 1)
	if err := a.SaveLicense("M-Test_Key-123"); err != nil {
		t.Fatalf("SaveLicense: %v", err)
	}
	if key, _ := makemkv.GetCurrentKey(); key != "M-Test_Key-123" {
		t.Fatalf("stored key = %q, want M-Test_Key-123", key)
	}
	if got := events(); got[len(got)-1] != "license:activated" {
		t.Errorf("events = %v, want license:activated last", got)
	}
}

func TestHoldPromptKeepsTheQuestionOpen(t *testing.T) {
	oldTimeout, oldHold := promptTimeout, promptHold
	promptTimeout, promptHold = 30*time.Millisecond, time.Second
	defer func() { promptTimeout, promptHold = oldTimeout, oldHold }()

	a, events := recordingApp()
	a.promptHoldCh = make(chan struct{}, 1)
	answers := make(chan int, 1)
	go func() {
		time.Sleep(10 * time.Millisecond)
		a.HoldPrompt() // the user starts using the dialog
		time.Sleep(80 * time.Millisecond)
		answers <- 7 // well after promptTimeout
	}()
	got, ok := askUser(context.Background(), a, "/dev/sr0", "tmdb:select", nil, answers)
	if !ok || got != 7 {
		t.Fatalf("askUser = %d, %v; want the answer given after the hold", got, ok)
	}
	if e := events(); len(e) != 3 || e[1] != "prompt:held" {
		t.Errorf("events = %v, want question, prompt:held, prompt:expired", e)
	}
}
