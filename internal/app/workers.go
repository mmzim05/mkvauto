package app

import (
	"github.com/mmzim/mkvauto/internal/hub"
	"github.com/mmzim/mkvauto/internal/notify"
)

// defaultWorkerListen is where encode workers connect when worker_listen
// is not set.
const defaultWorkerListen = ":8081"

// localWorkerID is this machine's own encoder in the worker list.
const localWorkerID = hub.LocalID

// WorkerListen is the address workers connect to ("" when off).
func (a *App) WorkerListen() string {
	addr := a.cfg().WorkerListen
	if addr == "" {
		addr = defaultWorkerListen
	}
	if addr == "off" {
		return ""
	}
	return addr
}

// Hub is the encode workers' side of the app.
func (a *App) Hub() *hub.Hub {
	return a.hub
}

// newHub is the hub of the encode workers, keeping their list in the file
// at path. It reads the queue and config the app has now, so they are set
// first.
func (a *App) newHub(path string) *hub.Hub {
	return hub.New(path, hub.Deps{
		Queue:          a.queue,
		Config:         a.cfg,
		UpdateConfig:   a.UpdateConfig,
		ConfigPath:     a.configPath,
		Log:            a.recordLog,
		Emit:           func(event string, payload interface{}) { a.emit(event, payload) },
		Notifier:       func() notify.Notifier { return a.notifier },
		Restarting:     func() bool { return a.update.restarting.Load() },
		FinishDetect:   a.finishDetect,
		DetectHints:    a.detectHints,
		EncodeFinished: a.encodeFinished,
		LocalPaused:    encodePaused.Load,
		SetLocalPaused: func(paused bool) {
			if paused {
				a.PauseEncode()
			} else {
				a.ResumeEncode()
			}
		},
	})
}
