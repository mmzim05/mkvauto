package hub

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/mmzim/mkvauto/internal/logs"
)

// Serve runs the worker API until ctx ends.
func (h *Hub) Serve(ctx context.Context, addr string) {
	srv := &http.Server{Addr: addr, Handler: h.Handler(),
		ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		srv.Close()
	}()
	go h.reapLeases(ctx)
	h.Log(logs.Infof("", "Encode workers can connect on %s", addr))
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		h.Log(logs.Errorf("", "Worker API stopped: %v", err))
	}
}

// Handler is the worker API: join, claim, and the calls of a job.
func (h *Hub) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /worker/join", h.handleJoin)
	mux.HandleFunc("POST /worker/claim", h.withWorker(h.handleClaim))
	mux.HandleFunc("POST /worker/update", h.withWorker(h.handleUpdateProgress))
	mux.HandleFunc("GET /worker/jobs/{id}/source", h.withWorker(h.handleSource))
	mux.HandleFunc("GET /worker/jobs/{id}/preset", h.withWorker(h.handlePreset))
	mux.HandleFunc("POST /worker/jobs/{id}/heartbeat", h.withWorker(h.handleHeartbeat))
	mux.HandleFunc("POST /worker/jobs/{id}/profile", h.withWorker(h.handleProfile))
	mux.HandleFunc("GET /worker/jobs/{id}/upload", h.withWorker(h.handleUploadOffset))
	mux.HandleFunc("PUT /worker/jobs/{id}/upload", h.withWorker(h.handleUpload))
	mux.HandleFunc("POST /worker/jobs/{id}/complete", h.withWorker(h.handleComplete))
	mux.HandleFunc("POST /worker/jobs/{id}/fail", h.withWorker(h.handleFail))
	mux.HandleFunc("POST /worker/jobs/{id}/release", h.withWorker(h.handleRelease))
	return mux
}

// reapLeases returns jobs of workers that stopped checking in.
func (h *Hub) reapLeases(ctx context.Context) {
	ticker := time.NewTicker(reapInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			for _, item := range h.Queue.ReapExpired(time.Now()) {
				os.Remove(partPath(item))
				h.Log(logs.Errorf("encode:"+item.ID, "%s stopped checking in; %s is back in the queue", item.WorkerName, item.TitleName))
				h.Emit("queue:update", map[string]interface{}{})
			}
		}
	}
}

type workerHandler func(http.ResponseWriter, *http.Request, *Worker)

func (h *Hub) withWorker(handle workerHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		worker := h.reg.authenticate(r)
		if worker == nil {
			http.Error(w, "unknown or revoked worker token", http.StatusUnauthorized)
			return
		}
		handle(w, r, worker)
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
