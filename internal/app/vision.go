package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/logs"
	"github.com/mmzim/mkvauto/internal/profile"
	"github.com/mmzim/mkvauto/internal/subtitle"
)

// visionTestTimeout bounds the settings' test of a vision model, which may
// have to load it first.
const visionTestTimeout = 3 * time.Minute

// VisionModelState is the local vision model as the settings show it.
type VisionModelState struct {
	Installed   bool   `json:"installed"`
	Size        int64  `json:"size"`
	Downloading bool   `json:"downloading"`
	Done        int64  `json:"done"`
	Error       string `json:"error,omitempty"`
	Folder      string `json:"folder"`
}

// visionModel is the downloadable local vision model and its download.
type visionModel struct {
	mu     sync.Mutex
	model  *subtitle.LocalModel
	state  VisionModelState
	cancel context.CancelFunc
}

// localVision returns the local vision model, kept in mkvauto's folder in
// the user's data folder.
func (a *App) localVision() (*visionModel, error) {
	a.vision.mu.Lock()
	defer a.vision.mu.Unlock()
	if a.vision.model == nil {
		dir, err := dataDir()
		if err != nil {
			return nil, err
		}
		a.vision.model = &subtitle.LocalModel{Dir: filepath.Join(dir, "vision")}
	}
	return &a.vision, nil
}

// dataDir is mkvauto's folder in the user's data folder
// ($XDG_DATA_HOME, else ~/.local/share).
func dataDir() (string, error) {
	if dir := os.Getenv("XDG_DATA_HOME"); dir != "" {
		return filepath.Join(dir, "mkvauto"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find the home folder: %w", err)
	}
	return filepath.Join(home, ".local", "share", "mkvauto"), nil
}

// GetVisionModel returns the state of the local vision model.
func (a *App) GetVisionModel() (VisionModelState, error) {
	vision, err := a.localVision()
	if err != nil {
		return VisionModelState{}, err
	}
	vision.mu.Lock()
	defer vision.mu.Unlock()
	state := vision.state
	state.Installed = !state.Downloading && vision.model.Installed()
	state.Size = subtitle.LocalModelSize()
	state.Folder = vision.model.Dir
	return state, nil
}

// DownloadVisionModel starts downloading the local vision model; the page
// follows it through "vision:update" events.
func (a *App) DownloadVisionModel() error {
	vision, err := a.localVision()
	if err != nil {
		return err
	}
	vision.mu.Lock()
	defer vision.mu.Unlock()
	if vision.state.Downloading {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	vision.cancel = cancel
	vision.state = VisionModelState{Downloading: true}
	go func() {
		defer cancel()
		lastEmit := time.Time{}
		err := vision.model.Download(ctx, func(done, _ int64) {
			vision.mu.Lock()
			vision.state.Done = done
			vision.mu.Unlock()
			if time.Since(lastEmit) > 500*time.Millisecond {
				lastEmit = time.Now()
				a.emit("vision:update", map[string]interface{}{})
			}
		})
		vision.mu.Lock()
		vision.state.Downloading = false
		switch {
		case errors.Is(err, context.Canceled):
			vision.state.Error = ""
		case err != nil:
			vision.state.Error = err.Error()
			a.recordLog(logs.Errorf("", "Vision model download failed: %v", err))
		default:
			a.recordLog(logs.Infof("", "Vision model downloaded to %s", vision.model.Dir))
		}
		vision.mu.Unlock()
		a.emit("vision:update", map[string]interface{}{})
	}()
	return nil
}

// CancelVisionDownload stops a download of the local vision model; what
// arrived of a file is thrown away.
func (a *App) CancelVisionDownload() error {
	vision, err := a.localVision()
	if err != nil {
		return err
	}
	vision.mu.Lock()
	defer vision.mu.Unlock()
	if vision.cancel != nil {
		vision.cancel()
	}
	return nil
}

// RemoveVisionModel deletes the downloaded local vision model.
func (a *App) RemoveVisionModel() error {
	vision, err := a.localVision()
	if err != nil {
		return err
	}
	vision.mu.Lock()
	downloading := vision.state.Downloading
	vision.mu.Unlock()
	if downloading {
		return errors.New("the vision model is downloading")
	}
	if err := vision.model.Remove(); err != nil {
		return err
	}
	a.emit("vision:update", map[string]interface{}{})
	return nil
}

// VisionTest is what a vision model read from the sample line.
type VisionTest struct {
	Read string `json:"read"`
	Want string `json:"want"`
}

// TestVision reads a sample line with the vision model the settings form
// describes (not yet saved).
func (a *App) TestVision(mode, url, model, key string) (VisionTest, error) {
	ctx, cancel := context.WithTimeout(context.Background(), visionTestTimeout)
	defer cancel()
	test := VisionTest{Want: subtitle.SampleText}
	var err error
	switch mode {
	case config.VisionServer:
		if url == "" {
			return test, errors.New("enter the server's address")
		}
		test.Read, err = subtitle.Vision{URL: url, Model: model,
			APIKey: key}.Test(ctx)
	case config.VisionLocal:
		vision, lookErr := a.localVision()
		if lookErr != nil {
			return test, lookErr
		}
		server, startErr := vision.model.Acquire(ctx)
		if startErr != nil {
			return test, startErr
		}
		test.Read, err = server.Test(ctx)
		err = errors.Join(err, vision.model.Release())
	default:
		err = errors.New("no vision model is chosen")
	}
	return test, err
}

// subtitleHints adds how a detection reads subtitles to its hints: OCR
// when the config has it on, with the vision server every worker can
// reach. The local model only lends itself to this machine (visionContext).
func (a *App) subtitleHints(hints *profile.Hints) {
	settings := a.cfg().Subtitles
	hints.ReadSubtitles = settings.OCR
	if settings.OCR && settings.Vision == config.VisionServer &&
		settings.VisionURL != "" {
		hints.Vision = &subtitle.Vision{URL: settings.VisionURL,
			Model: settings.VisionModel, APIKey: settings.VisionAPIKey}
	}
}

// visionContext lends this machine's detections the local vision model,
// when the config chooses it and it is downloaded.
func (a *App) visionContext(ctx context.Context) context.Context {
	settings := a.cfg().Subtitles
	if !settings.OCR || settings.Vision != config.VisionLocal {
		return ctx
	}
	vision, err := a.localVision()
	if err != nil || !vision.model.Installed() {
		return ctx
	}
	return profile.WithVision(ctx, func(ctx context.Context) (
		subtitle.Vision, func() error, error) {
		server, err := vision.model.Acquire(ctx)
		return server, vision.model.Release, err
	})
}
