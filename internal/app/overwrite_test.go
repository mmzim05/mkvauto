package app

import (
	"context"
	"github.com/mmzim/mkvauto/internal/logs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/library"
)

func TestAskIfRippedBefore(t *testing.T) {
	old := promptTimeout
	promptTimeout = 20 * time.Millisecond
	defer func() { promptTimeout = old }()

	encoded := t.TempDir()
	src := filepath.Join(t.TempDir(), "title_t00.mkv")
	if err := os.WriteFile(src, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := library.New(encoded).AddRaw("HEAT", src,
		library.Info{DiscName: "HEAT"}, false); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name          string
		disc          string
		answer        *bool
		wantOverwrite bool
		wantSkip      bool
	}{
		{"new disc is not asked about", "ALIEN", nil, false, false},
		{"no answer keeps the earlier rip", "HEAT", nil, false, true},
		{"keep", "HEAT", boolPtr(false), false, true},
		{"overwrite", "HEAT", boolPtr(true), true, false},
	}
	for _, tt := range tests {
		a, _ := recordingApp()
		a.settings = config.NewStore(&config.Config{EncodedDir: encoded})
		a.overwriteCh = make(chan bool, 1)
		if tt.answer != nil {
			go func(answer bool) {
				time.Sleep(5 * time.Millisecond)
				a.SendOverwriteChoice(answer)
			}(*tt.answer)
		}
		overwrite, skip := a.askIfRippedBefore(context.Background(),
			"/dev/sr0", tt.disc, movieMatch{}, make(chan logs.Entry, 10))
		if overwrite != tt.wantOverwrite || skip != tt.wantSkip {
			t.Errorf("%s: overwrite=%v skip=%v, want %v %v", tt.name,
				overwrite, skip, tt.wantOverwrite, tt.wantSkip)
		}
	}
}

func boolPtr(b bool) *bool { return &b }
