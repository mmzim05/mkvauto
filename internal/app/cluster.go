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
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/profile"
)

const (
	defaultWorkerListen = ":8081"
	workerLease         = 2 * time.Minute
	joinCodeTTL         = 15 * time.Minute
	maxUploadChunk      = 64 << 20
	reapInterval        = 20 * time.Second
)

// workerRecord is a joined worker. Only a hash of its token is stored.
type workerRecord struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	TokenHash string    `json:"token_hash"`
	CreatedAt time.Time `json:"created_at"`
	LastSeen  time.Time `json:"last_seen"`
	// Chosen in the window. Threads/CPUs are sent with each job, so cores
	// are managed from the main server; zero values mean "the worker's own
	// default". A paused worker freezes its running encode and takes no
	// new job until resumed.
	Color   string `json:"color,omitempty"`
	Threads int    `json:"threads,omitempty"`
	CPUs    string `json:"cpus,omitempty"`
	Paused  bool   `json:"paused,omitempty"`
	// Cores is how many CPU cores the worker's machine has, as it reported.
	Cores int `json:"cores,omitempty"`
}

// workerColors are the default outline colours, one per worker in turn.
var workerColors = []string{"#4fc3f7", "#81c784", "#ffb74d", "#ba68c8",
	"#f06292", "#ffd54f", "#4db6ac", "#a1887f"}

var (
	colorPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	cpusPattern  = regexp.MustCompile(`^[0-9]+(-[0-9]+)?(,[0-9]+(-[0-9]+)?)*$`)
)

// WorkerSettings are what the window can change about a worker.
type WorkerSettings struct {
	Name    string `json:"name"`
	Color   string `json:"color"`   // "#rrggbb"
	Threads int    `json:"threads"` // cores per encode; 0 = the worker's default
	CPUs    string `json:"cpus"`    // explicit core list like "0-9"; wins over Threads
	Enabled bool   `json:"enabled"` // false: no new jobs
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
	CPUs     string    `json:"cpus"`
	Enabled  bool      `json:"enabled"`
	Cores    int       `json:"cores"`
}

// Job is what a worker needs to encode one queue item.
type Job struct {
	ID         string        `json:"id"`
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
	// Threads and CPUs are the core settings chosen for this worker in the
	// window; zero and "" leave the worker's own defaults.
	Threads int    `json:"threads,omitempty"`
	CPUs    string `json:"cpus,omitempty"`
}

// cluster keeps the joined workers and open join codes.
type cluster struct {
	mu      sync.Mutex
	path    string
	workers []*workerRecord
	codes   map[string]time.Time
	// uploadMu serializes writes to one job's upload file.
	uploadMu sync.Map
}

func newCluster(path string) *cluster {
	return &cluster{path: path, codes: map[string]time.Time{}}
}

func (c *cluster) load() error {
	c.mu.Lock()
	defer c.mu.Unlock()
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
	jobs := map[string]string{}
	for _, item := range a.queue.GetAll() {
		if item.Status == encode.StatusEncoding && item.Worker != "" {
			title := item.MovieTitle
			if title == "" {
				title = item.TitleName
			}
			jobs[item.Worker] = title
		}
	}
	infos := []WorkerInfo{}
	for _, w := range a.cluster.list() {
		infos = append(infos, WorkerInfo{
			ID: w.ID, Name: w.Name, LastSeen: w.LastSeen,
			Online: time.Since(w.LastSeen) < workerLease,
			Job:    jobs[w.ID],
			Color:  w.Color, Threads: w.Threads, CPUs: w.CPUs,
			Enabled: !w.Paused, Cores: w.Cores,
		})
	}
	return infos
}

// UpdateWorker saves a worker's name, colour, cores and whether it takes
// jobs. The new core settings apply from its next job.
func (a *App) UpdateWorker(id string, s WorkerSettings) error {
	if !colorPattern.MatchString(s.Color) {
		return fmt.Errorf("colour %q must look like #4fc3f7", s.Color)
	}
	s.CPUs = strings.ReplaceAll(s.CPUs, " ", "")
	if s.CPUs != "" && !cpusPattern.MatchString(s.CPUs) {
		return fmt.Errorf("cores %q must look like 0-9 or 0,2,4-7", s.CPUs)
	}
	if s.Threads < 0 || s.Threads > 1024 {
		return fmt.Errorf("core count %d is out of range", s.Threads)
	}
	name := cleanWorkerName(s.Name)
	err := a.cluster.update(id, func(w *workerRecord) {
		w.Name, w.Color = name, strings.ToLower(s.Color)
		w.Threads, w.CPUs, w.Paused = s.Threads, s.CPUs, !s.Enabled
	})
	if err != nil {
		return err
	}
	a.emit("workers:update", map[string]interface{}{})
	return nil
}

// RevokeWorker removes a worker; its job goes back to the queue.
func (a *App) RevokeWorker(id string) error {
	if err := a.cluster.revoke(id); err != nil {
		return err
	}
	for _, item := range a.queue.GetAll() {
		if item.Worker == id && item.Status == encode.StatusEncoding {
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

func (a *App) handleClaim(w http.ResponseWriter, r *http.Request, worker *workerRecord) {
	// The worker says how many cores its machine has, for the core setting.
	if n, err := strconv.Atoi(r.Header.Get("X-Mkvauto-Cores")); err == nil &&
		n > 0 && n <= 4096 && n != worker.Cores {
		a.cluster.update(worker.ID, func(rec *workerRecord) { rec.Cores = n })
		a.emit("workers:update", map[string]interface{}{})
	}
	if worker.Paused {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	for {
		item := a.queue.Claim(worker.ID, worker.Name, workerLease)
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
		job.Threads, job.CPUs = worker.Threads, worker.CPUs
		a.recordLog(fmt.Sprintf("[encode:%s] %s took %s", item.ID, worker.Name, job.Title))
		a.emit("queue:update", map[string]interface{}{})
		writeJSON(w, http.StatusOK, job)
		return
	}
}

// jobFor describes a queue item for a worker.
func (a *App) jobFor(item encode.QueueItem) (Job, error) {
	info, err := os.Stat(item.SourcePath)
	if err != nil {
		return Job{}, fmt.Errorf("source is gone: %w", err)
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
	item, ok := a.heldItem(w, r, worker)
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
	var req struct {
		Stage    string  `json:"stage"`
		Progress float64 `json:"progress"`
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
	a.emit("encode:progress", map[string]interface{}{
		"itemID": id, "progress": req.Progress, "stage": req.Stage,
		"worker": worker.Name,
	})
	// The answer tells the worker whether it should be paused: it freezes
	// the running encode until a later heartbeat says otherwise.
	writeJSON(w, http.StatusOK, map[string]bool{"paused": worker.Paused})
}

func (a *App) handleUploadOffset(w http.ResponseWriter, r *http.Request, worker *workerRecord) {
	item, ok := a.heldItem(w, r, worker)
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
	item, ok := a.heldItem(w, r, worker)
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
	item, ok := a.heldItem(w, r, worker)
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
	a.emit("rips:update", map[string]interface{}{})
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
