package hub

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/logs"
	"github.com/mmzim/mkvauto/internal/profile"
	"github.com/mmzim/mkvauto/internal/update"
	"github.com/mmzim/mkvauto/internal/wire"
)

func (h *Hub) handleJoin(w http.ResponseWriter, r *http.Request) {
	var req struct{ Code, Name string }
	if err := readJSON(r, &req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	record, token, err := h.reg.join(req.Code, req.Name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	h.Log(logs.Infof("", "Encode worker %q joined", record.Name))
	h.Emit("workers:update", map[string]interface{}{})
	writeJSON(w, http.StatusOK, map[string]string{"id": record.ID, "token": token})
}

// heldItem returns the job a request is about if the worker holds it;
// otherwise it answers 410 Gone and returns false.
func (h *Hub) heldItem(w http.ResponseWriter, r *http.Request,
	worker *Worker) (encode.QueueItem, bool) {
	id := r.PathValue("id")
	item, ok := h.Queue.Get(id)
	if !ok || !h.Queue.Holds(id, worker.ID) {
		http.Error(w, encode.ErrNotYours.Error(), http.StatusGone)
		return encode.QueueItem{}, false
	}
	return item, true
}

// heldEncode is heldItem for requests that only make sense for an encode
// (preset, upload, complete): a movie whose settings are being detected
// answers 409.
func (h *Hub) heldEncode(w http.ResponseWriter, r *http.Request,
	worker *Worker) (encode.QueueItem, bool) {
	item, ok := h.heldItem(w, r, worker)
	if ok && item.Analyzing {
		http.Error(w, "this job detects settings; it has nothing to encode", http.StatusConflict)
		return encode.QueueItem{}, false
	}
	return item, ok
}

// handleProfile stores the settings a worker detected for a movie it holds.
func (h *Hub) handleProfile(w http.ResponseWriter, r *http.Request, worker *Worker) {
	item, ok := h.heldItem(w, r, worker)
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
	if err := h.FinishDetect(item.ID, worker.ID, settings); err != nil {
		http.Error(w, err.Error(), http.StatusGone)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleUpdateProgress takes the step a worker's update is at, which its
// card shows. A step that is not one of an install is refused.
func (h *Hub) handleUpdateProgress(w http.ResponseWriter, r *http.Request, worker *Worker) {
	var p update.Progress
	if err := readJSON(r, &p); err != nil || !validStage(p.Stage) {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	h.reg.noteUpdate(worker.ID, p)
	h.Emit("workers:update", map[string]interface{}{})
	w.WriteHeader(http.StatusNoContent)
}

// validStage reports a step an install goes through.
func validStage(stage update.Stage) bool {
	switch stage {
	case update.Downloading, update.Checking, update.Installing, update.Restarting:
		return true
	}
	return false
}

func (h *Hub) handleClaim(w http.ResponseWriter, r *http.Request, worker *Worker) {
	h.reg.noteStats(r, worker)
	// The worker says how many cores its machine has, for the core setting.
	if n, err := strconv.Atoi(r.Header.Get("X-Mkvauto-Cores")); err == nil &&
		n > 0 && n <= 4096 && n != worker.Cores {
		h.reg.update(worker.ID, func(rec *Worker) { rec.Cores = n })
		h.Emit("workers:update", map[string]interface{}{})
	}
	if version := h.noteVersion(r, worker); version != "" {
		// Between jobs: update instead of taking one.
		w.Header().Set("X-Mkvauto-Update", version)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if worker.Paused || worker.Manual || h.Restarting() {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	for {
		item := h.claimFor(r, worker)
		if item == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		job, err := h.jobFor(*item)
		if err != nil {
			// A job that cannot be encoded anywhere fails here instead of
			// bouncing between workers.
			h.Queue.FinishRemote(item.ID, worker.ID, err)
			h.Log(logs.Infof("encode:"+item.ID, "%v", err))
			h.Emit("queue:update", map[string]interface{}{})
			continue
		}
		job.Threads, job.Foreground = worker.Threads, worker.Foreground
		took := "took"
		if job.Kind == wire.JobDetect {
			took = "detects the settings of"
		}
		h.Log(logs.Infof("encode:"+item.ID, "%s %s %s", worker.Name, took, job.Title))
		h.Emit("queue:update", map[string]interface{}{})
		writeJSON(w, http.StatusOK, job)
		return
	}
}

// claimFor picks a worker's next job: the encode of the movie whose
// source it kept from detecting its settings (X-Mkvauto-Have), else a
// movie waiting for its settings when the worker can detect them
// (X-Mkvauto-Detect; older workers only encode), else the next encode.
// A worker set to encode first takes the next encode before a detection.
func (h *Hub) claimFor(r *http.Request, worker *Worker) *encode.QueueItem {
	if item := h.Queue.ClaimItem(r.Header.Get("X-Mkvauto-Have"), worker.ID,
		worker.Name, Lease); item != nil {
		return item
	}
	claimDetect := func() *encode.QueueItem {
		if r.Header.Get("X-Mkvauto-Detect") != "1" {
			return nil
		}
		return h.Queue.ClaimAnalysis(worker.ID, worker.Name, Lease)
	}
	claimEncode := func() *encode.QueueItem {
		return h.Queue.Claim(worker.ID, worker.Name, Lease)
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

func (h *Hub) handleSource(w http.ResponseWriter, r *http.Request, worker *Worker) {
	item, ok := h.heldItem(w, r, worker)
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

func (h *Hub) handlePreset(w http.ResponseWriter, r *http.Request, worker *Worker) {
	item, ok := h.heldEncode(w, r, worker)
	if !ok {
		return
	}
	job, err := h.jobFor(item)
	if err != nil || job.PresetFile == "" {
		http.Error(w, "this job has no preset file", http.StatusNotFound)
		return
	}
	// ServeContent, not ServeFile: ServeFile redirects paths ending in
	// index.html and lists directories.
	f, err := os.Open(h.presetPath(job.PresetFile))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	defer f.Close()
	http.ServeContent(w, r, "preset.json", time.Time{}, f)
}

func (h *Hub) handleHeartbeat(w http.ResponseWriter, r *http.Request, worker *Worker) {
	h.reg.noteStats(r, worker)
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
	if err := h.Queue.Heartbeat(id, worker.ID, req.Stage, req.Progress, Lease); err != nil {
		http.Error(w, err.Error(), http.StatusGone)
		return
	}
	if req.Step != "" {
		if h.Queue.SetAnalysisStep(id, req.Step, req.Progress) {
			h.Log(logs.Infof("encode:"+id, "%s: %s", worker.Name, req.Step))
			h.Emit("queue:update", map[string]interface{}{})
		}
	}
	h.Emit("encode:progress", map[string]interface{}{
		"itemID": id, "progress": req.Progress, "stage": req.Stage,
		"worker": worker.Name,
	})
	// The answer tells the worker whether it should be paused: it freezes
	// the running encode until a later heartbeat says otherwise.
	writeJSON(w, http.StatusOK, map[string]bool{"paused": worker.Paused})
}

func (h *Hub) handleUploadOffset(w http.ResponseWriter, r *http.Request, worker *Worker) {
	item, ok := h.heldEncode(w, r, worker)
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
func (h *Hub) handleUpload(w http.ResponseWriter, r *http.Request, worker *Worker) {
	item, ok := h.heldEncode(w, r, worker)
	if !ok {
		return
	}
	offset, err := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	if err != nil || offset < 0 {
		http.Error(w, "bad offset", http.StatusBadRequest)
		return
	}
	defer h.reg.lockUpload(item.ID)()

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
	h.Queue.Heartbeat(item.ID, worker.ID, "uploading", -1, Lease)
	writeJSON(w, http.StatusOK, map[string]int64{"offset": offset + n})
}

// handleComplete checks the uploaded encode against the worker's size and
// SHA-256, then moves it into the movie folder. Only after this answers
// 200 may the worker delete its copy.
func (h *Hub) handleComplete(w http.ResponseWriter, r *http.Request, worker *Worker) {
	item, ok := h.heldEncode(w, r, worker)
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
	defer h.reg.lockUpload(item.ID)()

	path := partPath(item)
	sum, size, err := wire.FileSHA256(path)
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
	if err := h.Queue.FinishRemote(item.ID, worker.ID, nil); err != nil {
		http.Error(w, err.Error(), http.StatusGone)
		return
	}
	h.Log(logs.Infof("encode:"+item.ID, "%s finished %s (%d MB, checksum ok)", worker.Name, filepath.Base(item.DestPath), size>>20))
	h.Notifier().SendEncodeComplete(item.TitleName, item.DiscType.String())
	h.Emit("queue:update", map[string]interface{}{})
	h.EncodeFinished(item.ID)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Hub) handleFail(w http.ResponseWriter, r *http.Request, worker *Worker) {
	item, ok := h.heldItem(w, r, worker)
	if !ok {
		return
	}
	var req struct{ Error string }
	// The reason is optional: a body that does not parse gets the default.
	if err := readJSON(r, &req); err != nil || req.Error == "" {
		req.Error = "encode failed on " + worker.Name
	}
	if err := os.Remove(partPath(item)); err != nil && !errors.Is(err, os.ErrNotExist) {
		h.Log(logs.Errorf("encode:"+item.ID, "could not remove the partial upload: %v", err))
	}
	if err := h.Queue.FinishRemote(item.ID, worker.ID, errors.New(req.Error)); err != nil {
		http.Error(w, err.Error(), http.StatusGone)
		return
	}
	h.Log(logs.Errorf("encode:"+item.ID, "%s failed: %s", worker.Name, req.Error))
	h.Notifier().SendError("Encode", req.Error)
	h.Emit("queue:update", map[string]interface{}{})
	w.WriteHeader(http.StatusNoContent)
}

func (h *Hub) handleRelease(w http.ResponseWriter, r *http.Request, worker *Worker) {
	item, ok := h.heldItem(w, r, worker)
	if !ok {
		return
	}
	os.Remove(partPath(item))
	h.Queue.Release(item.ID, worker.ID)
	h.Log(logs.Infof("encode:"+item.ID, "%s gave back %s", worker.Name, item.TitleName))
	h.Emit("queue:update", map[string]interface{}{})
	w.WriteHeader(http.StatusNoContent)
}
