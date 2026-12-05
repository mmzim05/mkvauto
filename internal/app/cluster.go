package app

// Encode workers: other machines that take encode jobs from this one.
//
// A worker joins with a one-time code from the UI and gets its own token.
// It then claims one job at a time, downloads the raw rip (resumable HTTP
// ranges), encodes it locally, uploads the result in chunks (resumable),
// and asks this server to check size + SHA-256 before the encode is moved
// into the movie folder. While it works it sends heartbeats; if it goes
// quiet its job returns to the queue (see ReapExpired).

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/profile"
	"github.com/mmzim/mkvauto/internal/sysstats"
	"github.com/mmzim/mkvauto/internal/update"
)

const (
	defaultWorkerListen = ":8081"
	workerLease         = 2 * time.Minute
	joinCodeTTL         = 15 * time.Minute
	maxUploadChunk      = 64 << 20
	reapInterval        = 20 * time.Second

	// localWorkerID is this machine's own encoder in the worker list. Its
	// record has no token, so no worker can sign in as it.
	localWorkerID = encode.LocalWorker
)

// workerRecord is a joined worker. Only a hash of its token is stored.
type workerRecord struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	TokenHash string    `json:"token_hash"`
	CreatedAt time.Time `json:"created_at"`
	LastSeen  time.Time `json:"last_seen"`
	// Chosen in the window. Threads (the core limit) is sent with each
	// job, so cores are managed from the main server; 0 means "the worker's
	// own default". A paused worker freezes its running encode and takes no
	// new job until resumed.
	Color   string `json:"color,omitempty"`
	Threads int    `json:"threads,omitempty"`
	Paused  bool   `json:"paused,omitempty"`
	// Manual turns auto encode off: the worker finishes its job but takes
	// no new one by itself. Stored inverted so existing workers stay on.
	Manual bool `json:"manual,omitempty"`
	// Foreground turns adaptive priority off: its encodes and detections
	// run at normal priority. Stored inverted so workers are adaptive.
	Foreground bool `json:"foreground,omitempty"`
	// Cores is how many CPU cores the worker's machine has, as it reported.
	Cores int `json:"cores,omitempty"`
	// EncodeFirst makes the worker encode queued movies before it detects
	// the settings of others; by default detection comes first.
	EncodeFirst bool `json:"encode_first,omitempty"`
	// Version is the mkvauto version the worker runs, as it reported.
	// UpdateTo is the version it was asked to update to (UpdateWorker),
	// UpdateError why its last update failed.
	Version     string `json:"version,omitempty"`
	UpdateTo    string `json:"update_to,omitempty"`
	UpdateError string `json:"update_error,omitempty"`
}

// maxStatsHeader bounds the stats a worker sends with a request.
const maxStatsHeader = 8 << 10

// noteStats keeps the stats a worker sent with a claim or heartbeat
// (X-Mkvauto-Stats, JSON). A missing or unreadable header changes nothing.
func (c *cluster) noteStats(r *http.Request, worker *workerRecord) {
	raw := r.Header.Get("X-Mkvauto-Stats")
	if raw == "" || len(raw) > maxStatsHeader {
		return
	}
	var stats sysstats.Stats
	if json.Unmarshal([]byte(raw), &stats) != nil {
		return
	}
	c.mu.Lock()
	c.stats[worker.ID] = &stats
	c.mu.Unlock()
}

// statsOf is what worker id last reported, nil if nothing.
func (c *cluster) statsOf(id string) *sysstats.Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats[id]
}

// workerColors are the default outline colours, one per worker in turn.
var workerColors = []string{"#4fc3f7", "#81c784", "#ffb74d", "#ba68c8",
	"#f06292", "#ffd54f", "#4db6ac", "#a1887f"}

var (
	colorPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
)

// WorkerSettings are what the window can change about a worker.
type WorkerSettings struct {
	Name    string `json:"name"`
	Color   string `json:"color"`   // "#rrggbb"
	Threads int    `json:"threads"` // cores per encode; 0 = the worker's default
	Enabled bool   `json:"enabled"` // false: paused (running encode frozen, no new jobs)
	// AutoEncode: the worker takes queued encodes by itself.
	AutoEncode bool `json:"auto_encode"`
	// EncodeFirst: it encodes queued movies before detecting settings.
	EncodeFirst bool `json:"encode_first"`
	// Adaptive: its encodes and detections run at idle priority, so they
	// step aside for other programs (internal/proc).
	Adaptive bool `json:"adaptive"`
}

// WorkerInfo is a worker as the UI shows it.
type WorkerInfo struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	LastSeen time.Time `json:"last_seen"`
	Online   bool      `json:"online"`
	Job      string    `json:"job,omitempty"`
	Color    string    `json:"color"`
	Threads  int       `json:"threads"`
	Enabled  bool      `json:"enabled"`
	Cores    int       `json:"cores"`
	Local    bool      `json:"local,omitempty"` // this machine's own encoder
	// AutoEncode: it takes queued encodes by itself.
	AutoEncode bool `json:"auto_encode"`
	// Adaptive: its encodes and detections run at idle priority.
	Adaptive bool `json:"adaptive"`
	// EncodeFirst: it encodes queued movies before detecting settings.
	EncodeFirst bool `json:"encode_first"`
	// Version is what it runs ("" for a worker too old to say); Outdated
	// when that is not this app's version. Updating: it was asked to
	// update and has not yet; UpdateError: why its last update failed.
	Version     string `json:"version,omitempty"`
	Outdated    bool   `json:"outdated,omitempty"`
	Updating    bool   `json:"updating,omitempty"`
	UpdateError string `json:"update_error,omitempty"`
	// Stats is how busy a remote worker's machine is, while it is online.
	// The page reads this machine's own from GetSystemStats.
	Stats *sysstats.Stats `json:"stats,omitempty"`
}

// Job kinds: a worker encodes a movie, or detects its encoder settings.
const (
	jobEncode = ""
	jobDetect = "detect"
)

// Job is what a worker needs to encode one queue item, or to detect its
// settings (Kind jobDetect, with Hints).
type Job struct {
	ID         string        `json:"id"`
	Kind       string        `json:"kind,omitempty"`
	Title      string        `json:"title"`
	SourceName string        `json:"source_name"`
	SourceSize int64         `json:"source_size"`
	PresetFile string        `json:"preset_file"`
	PresetName string        `json:"preset_name,omitempty"`
	DiscType   disk.DiscType `json:"disc_type"`
	AudioLangs []string      `json:"audio_langs,omitempty"`
	SubLangs   []string      `json:"subtitle_langs,omitempty"`
	OutputExt  string        `json:"output_ext"`
	// Settings are the encoder settings chosen by the profile selector.
	Settings *profile.Settings `json:"profile,omitempty"`
	// Threads is the core limit chosen for this worker in the window; 0
	// leaves the worker's own default.
	Threads int `json:"threads,omitempty"`
	// Foreground: the worker runs the job at normal priority, not adaptive.
	Foreground bool `json:"foreground,omitempty"`
	// Hints are the facts a settings detection needs from the server.
	Hints *profile.Hints `json:"hints,omitempty"`
}

// cluster keeps the joined workers and open join codes.
type cluster struct {
	mu      sync.Mutex
	path    string
	workers []*workerRecord
	codes   map[string]time.Time
	// uploadMu serializes writes to one job's upload file.
	uploadMu sync.Map
	// stats is how busy each remote worker's machine is, as it last
	// reported (X-Mkvauto-Stats). Kept in memory only: it changes every
	// few seconds and means nothing after a restart.
	stats map[string]*sysstats.Stats
}

func newCluster(path string) *cluster {
	return &cluster{path: path, codes: map[string]time.Time{},
		stats: map[string]*sysstats.Stats{}}
}

func (c *cluster) load() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.addLocal() // also when the file is missing or unreadable
	data, err := os.ReadFile(c.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, &c.workers); err != nil {
		return err
	}
	// Workers joined before colours existed get one now.
	for i, w := range c.workers {
		if w.Color == "" {
			w.Color = workerColors[i%len(workerColors)]
		}
	}
	return nil
}

// addLocal puts this machine's own encoder first in the list, so it can be
// named and coloured like any worker. The caller holds c.mu.
func (c *cluster) addLocal() {
	for _, w := range c.workers {
		if w.ID == localWorkerID {
			return
		}
	}
	name, err := os.Hostname()
	if err != nil {
		name = "this machine"
	}
	local := &workerRecord{ID: localWorkerID, Name: cleanWorkerName(name),
		CreatedAt: time.Now(), Color: workerColors[0]}
	c.workers = append([]*workerRecord{local}, c.workers...)
}

// save writes the worker list. The caller holds c.mu.
func (c *cluster) save() error {
	data, err := json.MarshalIndent(c.workers, "", "  ")
	if err != nil {
		return err
	}
	tmp := c.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, c.path)
}

func randomString(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return strings.TrimRight(base32.StdEncoding.EncodeToString(b), "=")
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// newJoinCode returns a one-time code that is valid for joinCodeTTL.
func (c *cluster) newJoinCode() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	for code, expires := range c.codes {
		if now.After(expires) {
			delete(c.codes, code)
		}
	}
	code := randomString(7)[:10]
	c.codes[code] = now.Add(joinCodeTTL)
	return code
}

// join trades a join code for a new worker and its token.
func (c *cluster) join(code, name string) (*workerRecord, string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	code = strings.ToUpper(strings.TrimSpace(code))
	expires, ok := c.codes[code]
	if !ok || time.Now().After(expires) {
		return nil, "", errors.New("join code is wrong or expired")
	}
	delete(c.codes, code)
	token := randomString(32)
	record := &workerRecord{
		ID:        uuid.New().String(),
		Name:      cleanWorkerName(name),
		TokenHash: hashToken(token),
		CreatedAt: time.Now(),
		LastSeen:  time.Now(),
		Color:     workerColors[len(c.workers)%len(workerColors)],
	}
	c.workers = append(c.workers, record)
	if err := c.save(); err != nil {
		return nil, "", err
	}
	return record, token, nil
}

func cleanWorkerName(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, strings.TrimSpace(name))
	if len(name) > 64 {
		name = name[:64]
	}
	if name == "" {
		name = "worker"
	}
	return name
}

// authenticate returns the worker a bearer token belongs to.
func (c *cluster) authenticate(r *http.Request) *workerRecord {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		return nil
	}
	hash := hashToken(token)
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, w := range c.workers {
		if w.TokenHash == "" {
			continue // the local encoder never signs in
		}
		if subtle.ConstantTimeCompare([]byte(w.TokenHash), []byte(hash)) == 1 {
			if time.Since(w.LastSeen) > 10*time.Second {
				w.LastSeen = time.Now()
				c.save()
			}
			copied := *w
			return &copied
		}
	}
	return nil
}

// update changes one worker's record and saves the list.
func (c *cluster) update(id string, change func(*workerRecord)) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, w := range c.workers {
		if w.ID == id {
			change(w)
			return c.save()
		}
	}
	return fmt.Errorf("no worker %s", id)
}

func (c *cluster) revoke(id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.stats, id)
	kept := c.workers[:0]
	found := false
	for _, w := range c.workers {
		if w.ID == id {
			found = true
			continue
		}
		kept = append(kept, w)
	}
	if !found {
		return fmt.Errorf("no worker %s", id)
	}
	c.workers = kept
	return c.save()
}

func (c *cluster) list() []workerRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]workerRecord, len(c.workers))
	for i, w := range c.workers {
		out[i] = *w
	}
	return out
}

func (c *cluster) lockUpload(id string) func() {
	mu, _ := c.uploadMu.LoadOrStore(id, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	return mu.(*sync.Mutex).Unlock
}

// --- App side ---

// partPath is where a worker's upload collects until it is verified.
func partPath(item encode.QueueItem) string {
	return filepath.Join(filepath.Dir(item.DestPath),
		"."+filepath.Base(item.DestPath)+"."+item.ID+".part")
}

// CreateWorkerJoinCode returns a one-time code for adding a worker.
func (a *App) CreateWorkerJoinCode() string {
	return a.cluster.newJoinCode()
}

// WorkerListen is the address workers connect to ("" when off).
func (a *App) WorkerListen() string {
	addr := a.config.WorkerListen
	if addr == "" {
		addr = defaultWorkerListen
	}
	if addr == "off" {
		return ""
	}
	return addr
}

// GetWorkers lists the joined workers and what they are encoding.
func (a *App) GetWorkers() []WorkerInfo {
	// What each worker is doing; this machine encodes as "" and detects
	// as localWorkerID, and may do both at once.
	work := map[string][]string{}
	for _, item := range a.queue.GetAll() {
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
	if local := work[localWorkerID]; len(local) > 0 {
		jobs[""] = strings.Join(append(work[""], local...), " · ")
	}
	infos := []WorkerInfo{}
	for _, w := range a.cluster.list() {
		if w.ID == localWorkerID {
			if a.config.HandBrake.NoLocalEncode {
				continue
			}
			// Its core limit is handbrake.threads in the config and its
			// pause is the encode pause, so they never disagree.
			infos = append(infos, WorkerInfo{
				ID: w.ID, Name: w.Name, LastSeen: time.Now(), Online: true,
				Job:   jobs[""],
				Color: w.Color, Threads: a.config.HandBrake.Threads,
				Enabled: !encodePaused.Load(), AutoEncode: !w.Manual,
				EncodeFirst: w.EncodeFirst,
				Adaptive:    a.config.HandBrake.Adaptive,
				Cores:       runtime.NumCPU(), Local: true,
			})
			continue
		}
		online := time.Since(w.LastSeen) < workerLease
		var stats *sysstats.Stats
		if online {
			stats = a.cluster.statsOf(w.ID)
		}
		infos = append(infos, WorkerInfo{
			ID: w.ID, Name: w.Name, LastSeen: w.LastSeen,
			Online: online, Stats: stats,
			Job:   jobs[w.ID],
			Color: w.Color, Threads: w.Threads,
			Enabled: !w.Paused, AutoEncode: !w.Manual, Cores: w.Cores,
			EncodeFirst: w.EncodeFirst, Adaptive: !w.Foreground,
			Version: w.Version, Outdated: w.Version != update.Version,
			Updating: w.UpdateTo != "", UpdateError: w.UpdateError,
		})
	}
	return infos
}

// UpdateWorkerVersion asks a worker to update to this app's version: its next
// claim, between jobs, is answered with the version instead of a job,
// and it installs the worker build of that release and restarts itself.
func (a *App) UpdateWorkerVersion(id string) error {
	if id == localWorkerID {
		return fmt.Errorf("this machine's encoder updates with the app")
	}
	err := a.cluster.update(id, func(w *workerRecord) {
		w.UpdateTo, w.UpdateError = update.Version, ""
	})
	if err != nil {
		return err
	}
	a.emit("workers:update", map[string]interface{}{})
	return nil
}

// clip cuts text a worker sent to at most n bytes.
func clip(text string, n int) string {
	return text[:min(len(text), n)]
}

// noteVersion records the version a worker reports on claim, and how the
// update it was asked for went. It returns the version the worker should
// update to now ("" for none).
func (a *App) noteVersion(r *http.Request, worker *workerRecord) string {
	version := clip(r.Header.Get("X-Mkvauto-Version"), 32)
	failed := clip(r.Header.Get("X-Mkvauto-Update-Error"), 300)
	if version == worker.Version && failed == "" &&
		(worker.UpdateTo == "" || worker.UpdateTo != version) {
		return worker.UpdateTo
	}
	var next string
	a.cluster.update(worker.ID, func(w *workerRecord) {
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
		a.recordLog(fmt.Sprintf("worker %s could not update: %s", worker.Name, failed))
	}
	a.emit("workers:update", map[string]interface{}{})
	return next
}

// UpdateWorker saves a worker's name, colour, cores and whether it takes
// jobs. The new core settings apply from its next job.
func (a *App) UpdateWorker(id string, s WorkerSettings) error {
	if !colorPattern.MatchString(s.Color) {
		return fmt.Errorf("colour %q must look like #4fc3f7", s.Color)
	}
	if s.Threads < 0 || s.Threads > 1024 {
		return fmt.Errorf("core count %d is out of range", s.Threads)
	}
	name := cleanWorkerName(s.Name)
	if id == localWorkerID {
		return a.updateLocalWorker(name, s)
	}
	err := a.cluster.update(id, func(w *workerRecord) {
		w.Name, w.Color = name, strings.ToLower(s.Color)
		w.Threads, w.Paused, w.Manual = s.Threads, !s.Enabled, !s.AutoEncode
		w.EncodeFirst, w.Foreground = s.EncodeFirst, !s.Adaptive
	})
	if err != nil {
		return err
	}
	a.emit("workers:update", map[string]interface{}{})
	return nil
}

// updateLocalWorker saves this machine's encoder settings: name and
// colour in workers.json, its core limit in the config (handbrake.threads).
func (a *App) updateLocalWorker(name string, s WorkerSettings) error {
	err := a.cluster.update(localWorkerID, func(w *workerRecord) {
		w.Name, w.Color, w.Manual = name, strings.ToLower(s.Color), !s.AutoEncode
		w.EncodeFirst = s.EncodeFirst
	})
	if err != nil {
		return err
	}
	a.config.HandBrake.Threads = s.Threads
	a.config.HandBrake.Adaptive = s.Adaptive
	if a.configPath != "" {
		if err := config.WriteLocalLimits(a.configPath, s.Threads, s.Adaptive); err != nil {
			return fmt.Errorf("cores and priority apply now but were not saved: %w", err)
		}
	}
	if s.Enabled == encodePaused.Load() {
		if s.Enabled {
			a.ResumeEncode()
		} else {
			a.PauseEncode()
		}
	}
	a.emit("workers:update", map[string]interface{}{})
	return nil
}

// SetAutoEncodeAll turns auto encode on or off for every worker, this
// machine's included.
func (a *App) SetAutoEncodeAll(on bool) error {
	for _, w := range a.cluster.list() {
		err := a.cluster.update(w.ID, func(rec *workerRecord) { rec.Manual = !on })
		if err != nil {
			return err
		}
	}
	a.emit("workers:update", map[string]interface{}{})
	return nil
}

// localAutoEncode reports whether this machine's encoder takes queued
// encodes by itself.
func (a *App) localAutoEncode() bool {
	local, ok := a.localWorker()
	return !ok || !local.Manual
}

// localEncodeFirst reports whether this machine encodes queued movies
// before it detects settings.
func (a *App) localEncodeFirst() bool {
	local, ok := a.localWorker()
	return ok && local.EncodeFirst
}

// localWorkerName is the name shown for this machine's own worker.
func (a *App) localWorkerName() string {
	if local, ok := a.localWorker(); ok {
		return local.Name
	}
	return "this machine"
}

// localWorker returns this machine's own worker record.
func (a *App) localWorker() (workerRecord, bool) {
	for _, w := range a.cluster.list() {
		if w.ID == localWorkerID {
			return w, true
		}
	}
	return workerRecord{}, false
}

// RevokeWorker removes a worker; its job goes back to the queue.
func (a *App) RevokeWorker(id string) error {
	if id == localWorkerID {
		return errors.New("this machine's encoder cannot be removed; set handbrake.no_local_encode to stop it taking jobs")
	}
	if err := a.cluster.revoke(id); err != nil {
		return err
	}
	for _, item := range a.queue.GetAll() {
		if item.Worker == id && (item.Status == encode.StatusEncoding || item.Analyzing) {
			a.queue.Release(item.ID, id)
			os.Remove(partPath(*item))
		}
	}
	a.emit("queue:update", map[string]interface{}{})
	a.emit("workers:update", map[string]interface{}{})
	return nil
}

// serveWorkers runs the worker API until ctx ends.
func (a *App) serveWorkers(ctx context.Context, addr string) {
	mux := http.NewServeMux()
	a.routeWorkers(mux)
	srv := &http.Server{Addr: addr, Handler: mux,
		ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		srv.Close()
	}()
	go a.reapLeases(ctx)
	a.recordLog(fmt.Sprintf("Encode workers can connect on %s", addr))
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		a.recordLog(fmt.Sprintf("Worker API stopped: %v", err))
	}
}

func (a *App) routeWorkers(mux *http.ServeMux) {
	mux.HandleFunc("POST /worker/join", a.handleJoin)
	mux.HandleFunc("POST /worker/claim", a.withWorker(a.handleClaim))
	mux.HandleFunc("GET /worker/jobs/{id}/source", a.withWorker(a.handleSource))
	mux.HandleFunc("GET /worker/jobs/{id}/preset", a.withWorker(a.handlePreset))
	mux.HandleFunc("POST /worker/jobs/{id}/heartbeat", a.withWorker(a.handleHeartbeat))
	mux.HandleFunc("POST /worker/jobs/{id}/profile", a.withWorker(a.handleProfile))
	mux.HandleFunc("GET /worker/jobs/{id}/upload", a.withWorker(a.handleUploadOffset))
	mux.HandleFunc("PUT /worker/jobs/{id}/upload", a.withWorker(a.handleUpload))
	mux.HandleFunc("POST /worker/jobs/{id}/complete", a.withWorker(a.handleComplete))
	mux.HandleFunc("POST /worker/jobs/{id}/fail", a.withWorker(a.handleFail))
	mux.HandleFunc("POST /worker/jobs/{id}/release", a.withWorker(a.handleRelease))
}

// reapLeases returns jobs of workers that stopped checking in.
func (a *App) reapLeases(ctx context.Context) {
	ticker := time.NewTicker(reapInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			for _, item := range a.queue.ReapExpired(time.Now()) {
				os.Remove(partPath(item))
				a.recordLog(fmt.Sprintf("[encode:%s] %s stopped checking in; %s is back in the queue",
					item.ID, item.WorkerName, item.TitleName))
				a.emit("queue:update", map[string]interface{}{})
			}
		}
	}
}

type workerHandler func(http.ResponseWriter, *http.Request, *workerRecord)

func (a *App) withWorker(h workerHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		worker := a.cluster.authenticate(r)
		if worker == nil {
			http.Error(w, "unknown or revoked worker token", http.StatusUnauthorized)
			return
		}
		h(w, r, worker)
	}
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func readJSON(r *http.Request, v interface{}) error {
	return json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(v)
}

func (a *App) handleJoin(w http.ResponseWriter, r *http.Request) {
	var req struct{ Code, Name string }
	if err := readJSON(r, &req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	record, token, err := a.cluster.join(req.Code, req.Name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	a.recordLog(fmt.Sprintf("Encode worker %q joined", record.Name))
	a.emit("workers:update", map[string]interface{}{})
	writeJSON(w, http.StatusOK, map[string]string{"id": record.ID, "token": token})
}

// heldItem returns the job a request is about if the worker holds it;
// otherwise it answers 410 Gone and returns false.
func (a *App) heldItem(w http.ResponseWriter, r *http.Request,
	worker *workerRecord) (encode.QueueItem, bool) {
	id := r.PathValue("id")
	item, ok := a.queue.Get(id)
	if !ok || !a.queue.Holds(id, worker.ID) {
		http.Error(w, encode.ErrNotYours.Error(), http.StatusGone)
		return encode.QueueItem{}, false
	}
	return item, true
}

// heldEncode is heldItem for requests that only make sense for an encode
// (preset, upload, complete): a movie whose settings are being detected
// answers 409.
func (a *App) heldEncode(w http.ResponseWriter, r *http.Request,
	worker *workerRecord) (encode.QueueItem, bool) {
	item, ok := a.heldItem(w, r, worker)
	if ok && item.Analyzing {
		http.Error(w, "this job detects settings; it has nothing to encode", http.StatusConflict)
		return encode.QueueItem{}, false
	}
	return item, ok
}

// handleProfile stores the settings a worker detected for a movie it holds.
func (a *App) handleProfile(w http.ResponseWriter, r *http.Request, worker *workerRecord) {
	item, ok := a.heldItem(w, r, worker)
	if !ok {
		return
	}
	if !item.Analyzing {
		http.Error(w, "this job is an encode", http.StatusConflict)
		return
	}
	var settings profile.Settings
	if err := readJSON(r, &settings); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if settings.Encoder == "" || settings.Quality <= 0 || settings.Quality > 63 {
		http.Error(w, "settings need an encoder and a quality from 1 to 63", http.StatusBadRequest)
		return
	}
	if err := a.finishDetect(item.ID, worker.ID, settings); err != nil {
		http.Error(w, err.Error(), http.StatusGone)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) handleClaim(w http.ResponseWriter, r *http.Request, worker *workerRecord) {
	a.cluster.noteStats(r, worker)
	// The worker says how many cores its machine has, for the core setting.
	if n, err := strconv.Atoi(r.Header.Get("X-Mkvauto-Cores")); err == nil &&
		n > 0 && n <= 4096 && n != worker.Cores {
		a.cluster.update(worker.ID, func(rec *workerRecord) { rec.Cores = n })
		a.emit("workers:update", map[string]interface{}{})
	}
	if version := a.noteVersion(r, worker); version != "" {
		// Between jobs: update instead of taking one.
		w.Header().Set("X-Mkvauto-Update", version)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if worker.Paused || worker.Manual || a.update.restarting.Load() {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	for {
		item := a.claimFor(r, worker)
		if item == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		job, err := a.jobFor(*item)
		if err != nil {
			// A job that cannot be encoded anywhere fails here instead of
			// bouncing between workers.
			a.queue.FinishRemote(item.ID, worker.ID, err)
			a.recordLog(fmt.Sprintf("[encode:%s] %v", item.ID, err))
			a.emit("queue:update", map[string]interface{}{})
			continue
		}
		job.Threads, job.Foreground = worker.Threads, worker.Foreground
		took := "took"
		if job.Kind == jobDetect {
			took = "detects the settings of"
		}
		a.recordLog(fmt.Sprintf("[encode:%s] %s %s %s", item.ID, worker.Name, took, job.Title))
		a.emit("queue:update", map[string]interface{}{})
		writeJSON(w, http.StatusOK, job)
		return
	}
}

// claimFor picks a worker's next job: the encode of the movie whose
// source it kept from detecting its settings (X-Mkvauto-Have), else a
// movie waiting for its settings when the worker can detect them
// (X-Mkvauto-Detect; older workers only encode), else the next encode.
// A worker set to encode first takes the next encode before a detection.
func (a *App) claimFor(r *http.Request, worker *workerRecord) *encode.QueueItem {
	if item := a.queue.ClaimItem(r.Header.Get("X-Mkvauto-Have"), worker.ID,
		worker.Name, workerLease); item != nil {
		return item
	}
	claimDetect := func() *encode.QueueItem {
		if r.Header.Get("X-Mkvauto-Detect") != "1" {
			return nil
		}
		return a.queue.ClaimAnalysis(worker.ID, worker.Name, workerLease)
	}
	claimEncode := func() *encode.QueueItem {
		return a.queue.Claim(worker.ID, worker.Name, workerLease)
	}
	first, second := claimDetect, claimEncode
	if worker.EncodeFirst {
		first, second = claimEncode, claimDetect
	}
	if item := first(); item != nil {
		return item
	}
	return second()
}

// jobFor describes a queue item for a worker.
func (a *App) jobFor(item encode.QueueItem) (Job, error) {
	info, err := os.Stat(item.SourcePath)
	if err != nil {
		return Job{}, fmt.Errorf("source is gone: %w", err)
	}
	if item.Analyzing {
		hints := a.detectHints(item)
		title := item.MovieTitle
		if title == "" {
			title = item.TitleName
		}
		return Job{ID: item.ID, Kind: jobDetect, Title: title,
			SourceName: filepath.Base(item.SourcePath), SourceSize: info.Size(),
			DiscType: item.DiscType, Hints: &hints}, nil
	}
	prof := a.config.HandBrake.BluRay
	switch item.DiscType {
	case disk.DiscTypeDVD:
		prof = a.config.HandBrake.DVD
	case disk.DiscTypeUHD4K:
		prof = a.config.HandBrake.UHD4K
	}
	job := Job{
		ID:         item.ID,
		Title:      item.MovieTitle,
		SourceName: filepath.Base(item.SourcePath),
		SourceSize: info.Size(),
		PresetFile: item.PresetFile,
		DiscType:   item.DiscType,
		OutputExt:  filepath.Ext(item.DestPath),
	}
	if job.Title == "" {
		job.Title = item.TitleName
	}
	if job.Title == "" {
		job.Title = job.SourceName
	}
	job.AudioLangs = prof.AudioLanguages
	job.SubLangs = prof.SubtitleLanguages
	if item.Settings != nil {
		job.Settings = item.Settings
		job.PresetFile = ""
	} else if job.PresetFile == "" {
		job.PresetFile = prof.PresetFile
		job.PresetName = prof.PresetName
	}
	// No preset file means a built-in HandBrake preset (or its default),
	// which every worker has too.
	if job.PresetFile != "" {
		if _, err := os.Stat(a.presetPath(job.PresetFile)); err != nil {
			return Job{}, fmt.Errorf("preset %s is missing: %w", job.PresetFile, err)
		}
	}
	return job, nil
}

// presetPath resolves a preset file the way the local encoder does.
func (a *App) presetPath(file string) string {
	if a.config.HandBrake.PresetsDir == "" {
		return file
	}
	return filepath.Join(a.config.HandBrake.PresetsDir, file)
}

func (a *App) handleSource(w http.ResponseWriter, r *http.Request, worker *workerRecord) {
	item, ok := a.heldItem(w, r, worker)
	if !ok {
		return
	}
	f, err := os.Open(item.SourcePath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// ServeContent answers Range requests, so downloads can resume.
	http.ServeContent(w, r, filepath.Base(item.SourcePath), info.ModTime(), f)
}

func (a *App) handlePreset(w http.ResponseWriter, r *http.Request, worker *workerRecord) {
	item, ok := a.heldEncode(w, r, worker)
	if !ok {
		return
	}
	job, err := a.jobFor(item)
	if err != nil || job.PresetFile == "" {
		http.Error(w, "this job has no preset file", http.StatusNotFound)
		return
	}
	// ServeContent, not ServeFile: ServeFile redirects paths ending in
	// index.html and lists directories.
	f, err := os.Open(a.presetPath(job.PresetFile))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	defer f.Close()
	http.ServeContent(w, r, "preset.json", time.Time{}, f)
}

func (a *App) handleHeartbeat(w http.ResponseWriter, r *http.Request, worker *workerRecord) {
	a.cluster.noteStats(r, worker)
	var req struct {
		Stage    string  `json:"stage"`
		Progress float64 `json:"progress"`
		Step     string  `json:"step"` // what a detection or the end of an encode is doing
	}
	if err := readJSON(r, &req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	id := r.PathValue("id")
	if req.Progress < 0 || req.Progress > 100 {
		http.Error(w, "progress must be 0 to 100", http.StatusBadRequest)
		return
	}
	if err := a.queue.Heartbeat(id, worker.ID, req.Stage, req.Progress, workerLease); err != nil {
		http.Error(w, err.Error(), http.StatusGone)
		return
	}
	if req.Step != "" {
		if a.queue.SetAnalysisStep(id, req.Step, req.Progress) {
			a.recordLog(fmt.Sprintf("[encode:%s] %s: %s", id, worker.Name, req.Step))
			a.emit("queue:update", map[string]interface{}{})
		}
	}
	a.emit("encode:progress", map[string]interface{}{
		"itemID": id, "progress": req.Progress, "stage": req.Stage,
		"worker": worker.Name,
	})
	// The answer tells the worker whether it should be paused: it freezes
	// the running encode until a later heartbeat says otherwise.
	writeJSON(w, http.StatusOK, map[string]bool{"paused": worker.Paused})
}

func (a *App) handleUploadOffset(w http.ResponseWriter, r *http.Request, worker *workerRecord) {
	item, ok := a.heldEncode(w, r, worker)
	if !ok {
		return
	}
	var offset int64
	if info, err := os.Stat(partPath(item)); err == nil {
		offset = info.Size()
	}
	writeJSON(w, http.StatusOK, map[string]int64{"offset": offset})
}

// handleUpload appends one chunk at ?offset=N. A chunk for the wrong
// offset is refused with the right one, so a resumed upload never leaves
// a gap or a duplicate.
func (a *App) handleUpload(w http.ResponseWriter, r *http.Request, worker *workerRecord) {
	item, ok := a.heldEncode(w, r, worker)
	if !ok {
		return
	}
	offset, err := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	if err != nil || offset < 0 {
		http.Error(w, "bad offset", http.StatusBadRequest)
		return
	}
	defer a.cluster.lockUpload(item.ID)()

	path := partPath(item)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE, 0644)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if info.Size() != offset {
		writeJSON(w, http.StatusConflict, map[string]int64{"offset": info.Size()})
		return
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	n, err := io.Copy(f, io.LimitReader(r.Body, maxUploadChunk+1))
	if err == nil && n > maxUploadChunk {
		err = fmt.Errorf("chunk larger than %d bytes", maxUploadChunk)
	}
	if err != nil {
		// Drop the partial chunk so the next try starts at a clean offset.
		f.Truncate(offset)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	a.queue.Heartbeat(item.ID, worker.ID, "uploading", -1, workerLease)
	writeJSON(w, http.StatusOK, map[string]int64{"offset": offset + n})
}

// handleComplete checks the uploaded encode against the worker's size and
// SHA-256, then moves it into the movie folder. Only after this answers
// 200 may the worker delete its copy.
func (a *App) handleComplete(w http.ResponseWriter, r *http.Request, worker *workerRecord) {
	item, ok := a.heldEncode(w, r, worker)
	if !ok {
		return
	}
	var req struct {
		Size   int64  `json:"size"`
		SHA256 string `json:"sha256"`
	}
	if err := readJSON(r, &req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	defer a.cluster.lockUpload(item.ID)()

	path := partPath(item)
	sum, size, err := fileSHA256(path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if size != req.Size || !strings.EqualFold(sum, req.SHA256) {
		// Start the upload over rather than keep a damaged file.
		os.Truncate(path, 0)
		http.Error(w, fmt.Sprintf("upload does not match (got %d bytes, sha256 %s); upload again",
			size, sum), http.StatusConflict)
		return
	}
	if err := os.Rename(path, item.DestPath); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := a.queue.FinishRemote(item.ID, worker.ID, nil); err != nil {
		http.Error(w, err.Error(), http.StatusGone)
		return
	}
	a.recordLog(fmt.Sprintf("[encode:%s] %s finished %s (%d MB, checksum ok)",
		item.ID, worker.Name, filepath.Base(item.DestPath), size>>20))
	a.notifier.SendEncodeComplete(item.TitleName, item.DiscType.String())
	a.emit("queue:update", map[string]interface{}{})
	a.encodeFinished(item.ID)
	w.WriteHeader(http.StatusNoContent)
}

func fileSHA256(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func (a *App) handleFail(w http.ResponseWriter, r *http.Request, worker *workerRecord) {
	item, ok := a.heldItem(w, r, worker)
	if !ok {
		return
	}
	var req struct{ Error string }
	readJSON(r, &req)
	if req.Error == "" {
		req.Error = "encode failed on " + worker.Name
	}
	os.Remove(partPath(item))
	a.queue.FinishRemote(item.ID, worker.ID, errors.New(req.Error))
	a.recordLog(fmt.Sprintf("[encode:%s] %s failed: %s", item.ID, worker.Name, req.Error))
	a.notifier.SendError("Encode", req.Error)
	a.emit("queue:update", map[string]interface{}{})
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) handleRelease(w http.ResponseWriter, r *http.Request, worker *workerRecord) {
	item, ok := a.heldItem(w, r, worker)
	if !ok {
		return
	}
	os.Remove(partPath(item))
	a.queue.Release(item.ID, worker.ID)
	a.recordLog(fmt.Sprintf("[encode:%s] %s gave back %s", item.ID, worker.Name, item.TitleName))
	a.emit("queue:update", map[string]interface{}{})
	w.WriteHeader(http.StatusNoContent)
}
