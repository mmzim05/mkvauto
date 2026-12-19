package hub

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/logs"
	"github.com/mmzim/mkvauto/internal/notify"
	"github.com/mmzim/mkvauto/internal/profile"
	"github.com/mmzim/mkvauto/internal/sysstats"
	"github.com/mmzim/mkvauto/internal/update"
)

// Deps is what the hub needs from the app around it.
type Deps struct {
	// Queue holds the encode items the workers claim.
	Queue *encode.Queue
	// Config is the current config snapshot; UpdateConfig publishes a
	// changed copy; ConfigPath is the config file whose settings.json
	// keeps this machine's core limit ("" saves nothing).
	Config       func() *config.Config
	UpdateConfig func(change func(*config.Config))
	ConfigPath   string
	// Log records an entry; Emit tells the page about a change.
	Log  func(logs.Entry)
	Emit func(event string, payload interface{})
	// Notifier is the current notifier, for finished and failed encodes.
	Notifier func() notify.Notifier
	// Restarting reports that the app waits to restart for an update, so
	// it takes no new jobs.
	Restarting func() bool
	// FinishDetect stores the settings a worker detected for a movie.
	FinishDetect func(id, worker string, settings profile.Settings) error
	// DetectHints are the facts about a movie a settings detection needs.
	DetectHints func(item encode.QueueItem) profile.Hints
	// EncodeFinished runs once a worker's encode is in the movie folder.
	EncodeFinished func(id string)
	// LocalPaused reports whether this machine's own encoder is paused;
	// SetLocalPaused pauses or resumes it.
	LocalPaused    func() bool
	SetLocalPaused func(paused bool)
}

// Hub serves the encode workers and keeps their list.
type Hub struct {
	Deps
	reg *registry
}

// New is a hub that keeps the worker list in the file at path; Load reads
// it.
func New(path string, deps Deps) *Hub {
	return &Hub{Deps: deps, reg: newRegistry(path)}
}

// Load reads the saved worker list; this machine's own encoder is in it
// whether or not the file could be read.
func (h *Hub) Load() error { return h.reg.load() }

// partPath is where a worker's upload collects until it is verified.
func partPath(item encode.QueueItem) string {
	return filepath.Join(filepath.Dir(item.DestPath),
		"."+filepath.Base(item.DestPath)+"."+item.ID+".part")
}

// JoinCode returns a one-time code for adding a worker.
func (h *Hub) JoinCode() string {
	return h.reg.newJoinCode()
}

// Workers lists the joined workers and what they are encoding.
func (h *Hub) Workers() []Info {
	jobs := h.workerJobs()
	infos := []Info{}
	for _, w := range h.reg.list() {
		switch {
		case w.ID != LocalID:
			infos = append(infos, h.remoteInfo(w, jobs[w.ID]))
		case !h.Config().HandBrake.NoLocalEncode:
			infos = append(infos, h.localInfo(w, jobs[""]))
		}
	}
	return infos
}

// workerJobs says what each worker is doing, by worker id. This machine
// encodes as "" and detects as LocalID, and may do both at once.
func (h *Hub) workerJobs() map[string]string {
	work := map[string][]string{}
	for _, item := range h.Queue.GetAll() {
		title := item.MovieTitle
		if title == "" {
			title = item.TitleName
		}
		switch {
		case item.Status == encode.StatusEncoding:
			work[item.Worker] = append(work[item.Worker], title)
		case item.Analyzing && item.Worker != "":
			work[item.Worker] = append(work[item.Worker], "Detecting Settings: "+title)
		}
	}
	jobs := map[string]string{}
	for id, titles := range work {
		jobs[id] = strings.Join(titles, " · ")
	}
	if local := work[LocalID]; len(local) > 0 {
		jobs[""] = strings.Join(append(work[""], local...), " · ")
	}
	return jobs
}

// localInfo is this machine's own encoder. Its core limit is
// handbrake.threads in the config and its pause is the encode pause, so
// they never disagree.
func (h *Hub) localInfo(w Worker, job string) Info {
	return Info{
		ID: w.ID, Name: w.Name, LastSeen: time.Now(), Online: true,
		Job:   job,
		Color: w.Color, Threads: h.Config().HandBrake.Threads,
		Enabled: !h.LocalPaused(), AutoEncode: !w.Manual,
		EncodeFirst: w.EncodeFirst,
		Adaptive:    h.Config().HandBrake.Adaptive,
		Cores:       runtime.NumCPU(), Local: true,
	}
}

// remoteInfo is a joined worker, with its machine's stats while online.
func (h *Hub) remoteInfo(w Worker, job string) Info {
	online := time.Since(w.LastSeen) < Lease
	var stats *sysstats.Stats
	if online {
		stats = h.reg.statsOf(w.ID)
	}
	var progress *update.Progress
	if w.UpdateTo != "" {
		if p, ok := h.reg.updateOf(w.ID); ok {
			progress = &p
		}
	}
	return Info{
		ID: w.ID, Name: w.Name, LastSeen: w.LastSeen,
		Online: online, Stats: stats,
		Job:   job,
		Color: w.Color, Threads: w.Threads,
		Enabled: !w.Paused, AutoEncode: !w.Manual, Cores: w.Cores,
		EncodeFirst: w.EncodeFirst, Adaptive: !w.Foreground,
		Version: w.Version, Outdated: w.Version != update.Version,
		Updating: w.UpdateTo != "", UpdateError: w.UpdateError,
		UpdateProgress: progress,
	}
}

// UpdateVersion asks a worker to update to this app's version: its next
// claim, between jobs, is answered with the version instead of a job,
// and it installs the worker build of that release and restarts itself.
func (h *Hub) UpdateVersion(id string) error {
	if id == LocalID {
		return fmt.Errorf("this machine's encoder updates with the app")
	}
	err := h.reg.update(id, func(w *Worker) {
		w.UpdateTo, w.UpdateError = update.Version, ""
	})
	if err != nil {
		return err
	}
	h.Emit("workers:update", map[string]interface{}{})
	return nil
}

// clip cuts text a worker sent to at most n bytes.
func clip(text string, n int) string {
	return text[:min(len(text), n)]
}

// noteVersion records the version a worker reports on claim, and how the
// update it was asked for went. It returns the version the worker should
// update to now ("" for none).
func (h *Hub) noteVersion(r *http.Request, worker *Worker) string {
	h.reg.clearUpdate(worker.ID)
	version := clip(r.Header.Get("X-Mkvauto-Version"), 32)
	failed := clip(r.Header.Get("X-Mkvauto-Update-Error"), 300)
	if version == worker.Version && failed == "" &&
		(worker.UpdateTo == "" || worker.UpdateTo != version) {
		return worker.UpdateTo
	}
	var next string
	h.reg.update(worker.ID, func(w *Worker) {
		w.Version = version
		switch {
		case failed != "":
			w.UpdateTo, w.UpdateError = "", failed
		case w.UpdateTo == version:
			w.UpdateTo, w.UpdateError = "", ""
		}
		next = w.UpdateTo
	})
	if failed != "" {
		h.Log(logs.Errorf("", "worker %s could not update: %s", worker.Name, failed))
	}
	h.Emit("workers:update", map[string]interface{}{})
	return next
}

// Update saves a worker's name, colour, cores and whether it takes
// jobs. The new core settings apply from its next job.
func (h *Hub) Update(id string, s Settings) error {
	if !colorPattern.MatchString(s.Color) {
		return fmt.Errorf("colour %q must look like #4fc3f7", s.Color)
	}
	if s.Threads < 0 || s.Threads > 1024 {
		return fmt.Errorf("core count %d is out of range", s.Threads)
	}
	name := cleanWorkerName(s.Name)
	if id == LocalID {
		return h.updateLocalWorker(name, s)
	}
	err := h.reg.update(id, func(w *Worker) {
		w.Name, w.Color = name, strings.ToLower(s.Color)
		w.Threads, w.Paused, w.Manual = s.Threads, !s.Enabled, !s.AutoEncode
		w.EncodeFirst, w.Foreground = s.EncodeFirst, !s.Adaptive
	})
	if err != nil {
		return err
	}
	h.Emit("workers:update", map[string]interface{}{})
	return nil
}

// updateLocalWorker saves this machine's encoder settings: name and
// colour in workers.json, its core limit in the config (handbrake.threads).
func (h *Hub) updateLocalWorker(name string, s Settings) error {
	err := h.reg.update(LocalID, func(w *Worker) {
		w.Name, w.Color, w.Manual = name, strings.ToLower(s.Color), !s.AutoEncode
		w.EncodeFirst = s.EncodeFirst
	})
	if err != nil {
		return err
	}
	h.UpdateConfig(func(c *config.Config) {
		c.HandBrake.Threads, c.HandBrake.Adaptive = s.Threads, s.Adaptive
	})
	if h.ConfigPath != "" {
		if err := config.WriteLocalLimits(h.ConfigPath, s.Threads, s.Adaptive); err != nil {
			return fmt.Errorf("cores and priority apply now but were not saved: %w", err)
		}
	}
	if s.Enabled == h.LocalPaused() {
		h.SetLocalPaused(!s.Enabled)
	}
	h.Emit("workers:update", map[string]interface{}{})
	return nil
}

// SetAutoEncodeAll turns auto encode on or off for every worker, this
// machine's included.
func (h *Hub) SetAutoEncodeAll(on bool) error {
	for _, w := range h.reg.list() {
		err := h.reg.update(w.ID, func(rec *Worker) { rec.Manual = !on })
		if err != nil {
			return err
		}
	}
	h.Emit("workers:update", map[string]interface{}{})
	return nil
}

// LocalAutoEncode reports whether this machine's encoder takes queued
// encodes by itself.
func (h *Hub) LocalAutoEncode() bool {
	local, ok := h.localWorker()
	return !ok || !local.Manual
}

// LocalEncodeFirst reports whether this machine encodes queued movies
// before it detects settings.
func (h *Hub) LocalEncodeFirst() bool {
	local, ok := h.localWorker()
	return ok && local.EncodeFirst
}

// LocalName is the name shown for this machine's own worker.
func (h *Hub) LocalName() string {
	if local, ok := h.localWorker(); ok {
		return local.Name
	}
	return "this machine"
}

// localWorker returns this machine's own worker record.
func (h *Hub) localWorker() (Worker, bool) {
	for _, w := range h.reg.list() {
		if w.ID == LocalID {
			return w, true
		}
	}
	return Worker{}, false
}

// Revoke removes a worker; its job goes back to the queue.
func (h *Hub) Revoke(id string) error {
	if id == LocalID {
		return errors.New("this machine's encoder cannot be removed; set handbrake.no_local_encode to stop it taking jobs")
	}
	if err := h.reg.revoke(id); err != nil {
		return err
	}
	for _, item := range h.Queue.GetAll() {
		if item.Worker == id && (item.Status == encode.StatusEncoding || item.Analyzing) {
			h.Queue.Release(item.ID, id)
			os.Remove(partPath(*item))
		}
	}
	h.Emit("queue:update", map[string]interface{}{})
	h.Emit("workers:update", map[string]interface{}{})
	return nil
}
