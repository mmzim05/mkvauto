// Package web serves the frontend over plain HTTP for headless use. It stands in
// for the Wails runtime: bound methods are called with POST /api/call/{Method}
// and events are streamed to the browser with Server-Sent Events.
package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"reflect"
	"sync"
)

// promptEvents maps a method that answers a prompt to the event that asked it.
// Once answered, the prompt is dropped from the replay history so a browser
// that connects later does not show it again.
var promptEvents = map[string]string{
	"SubmitTitleSelection": "title:select",
	"SubmitLicense":        "license:needed",
	"SubmitKeyDB":          "keydb:needed",
	"SubmitMovieChoice":    "tmdb:select",
	"SubmitArtworkChoice":  "artwork:select",
	"SubmitOverwrite":      "rip:exists",
	"SubmitTunePreset":     "tune:preset",
}

// Server exposes a bound Go value and an event stream over HTTP.
type Server struct {
	target  reflect.Value
	methods map[string]reflect.Method
	assets  fs.FS
	hub     *hub
	// extra holds handlers added with Handle, keyed by mux pattern.
	extra map[string]http.Handler
}

// NewServer binds the exported methods of target, except those listed in skip.
func NewServer(target interface{}, assets fs.FS, skip ...string) *Server {
	v := reflect.ValueOf(target)
	t := v.Type()
	skipped := map[string]bool{}
	for _, name := range skip {
		skipped[name] = true
	}
	methods := map[string]reflect.Method{}
	for i := 0; i < t.NumMethod(); i++ {
		if m := t.Method(i); !skipped[m.Name] {
			methods[m.Name] = m
		}
	}
	return &Server{target: v, methods: methods, assets: assets, hub: newHub(),
		extra: map[string]http.Handler{}}
}

// Handle adds a handler for a mux pattern. Call it before ListenAndServe.
func (s *Server) Handle(pattern string, h http.Handler) {
	s.extra[pattern] = h
}

// Emit sends an event to every connected browser and records it for replay.
func (s *Server) Emit(name string, data interface{}) {
	s.hub.publish(name, data)
	// A question the backend stopped waiting for is not shown again.
	if name == "prompt:expired" {
		if m, ok := data.(map[string]interface{}); ok {
			if event, ok := m["event"].(string); ok {
				s.hub.resolve(event)
			}
		}
	}
}

// ListenAndServe serves until ctx is cancelled.
func (s *Server) ListenAndServe(ctx context.Context, addr string) error {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/call/{method}", s.handleCall)
	mux.HandleFunc("GET /api/events", s.handleEvents)
	mux.HandleFunc("GET /bridge.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		w.Write([]byte(bridgeJS))
	})
	mux.HandleFunc("GET /{$}", s.handleIndex)
	mux.Handle("GET /", noCache(http.FileServerFS(s.assets)))
	for pattern, h := range s.extra {
		mux.Handle(pattern, h)
	}

	srv := &http.Server{Addr: addr, Handler: mux}
	go func() {
		<-ctx.Done()
		srv.Close()
	}()
	if err := srv.ListenAndServe(); err != http.ErrServerClosed {
		return err
	}
	return nil
}

// handleIndex serves index.html with the bridge script loaded before app.js.
func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	page, err := fs.ReadFile(s.assets, "index.html")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// The page opens folders directly when the browser runs on this
	// machine; elsewhere it shows the path instead (see isLocal).
	local := fmt.Sprintf(`<script>window.mkvautoLocal = %t</script>`, isLocal(r))
	page = bytes.Replace(page, []byte("<head>"), []byte(`<head>`+local+`<script src="/bridge.js"></script>`), 1)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(page)
}

// isLocal reports whether the request comes from this machine: loopback,
// or one of its own addresses (a browser here using the LAN address).
func isLocal(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, addr := range addrs {
		if n, ok := addr.(*net.IPNet); ok && n.IP.Equal(ip) {
			return true
		}
	}
	return false
}

// maxCallBytes caps a method call's JSON arguments.
const maxCallBytes = 64 << 20

// handleCall decodes a JSON array of arguments, calls the method and returns its
// first result as JSON. A non-nil trailing error becomes HTTP 500, which the
// bridge turns into a rejected promise, as Wails does.
func (s *Server) handleCall(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("method")
	m, ok := s.methods[name]
	if !ok {
		http.Error(w, "unknown method "+name, http.StatusNotFound)
		return
	}

	// Large enough for two uploaded 20 MB images after base64 encoding.
	r.Body = http.MaxBytesReader(w, r.Body, maxCallBytes)
	var raw []json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		http.Error(w, "bad arguments: "+err.Error(), http.StatusBadRequest)
		return
	}
	nIn := m.Type.NumIn() - 1 // first input is the receiver
	if len(raw) != nIn {
		http.Error(w, fmt.Sprintf("%s takes %d arguments, got %d", name, nIn, len(raw)), http.StatusBadRequest)
		return
	}
	args := []reflect.Value{s.target}
	for i, msg := range raw {
		arg := reflect.New(m.Type.In(i + 1))
		if err := json.Unmarshal(msg, arg.Interface()); err != nil {
			http.Error(w, fmt.Sprintf("argument %d: %v", i+1, err), http.StatusBadRequest)
			return
		}
		args = append(args, arg.Elem())
	}

	out := m.Func.Call(args)

	if n := len(out); n > 0 && m.Type.Out(n-1) == reflect.TypeFor[error]() {
		if err, _ := out[n-1].Interface().(error); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		out = out[:n-1]
	}
	// A failed answer (bad license key, bad key file) leaves the prompt up.
	if event, ok := promptEvents[name]; ok {
		s.hub.resolve(event)
	}
	var result interface{}
	if len(out) > 0 {
		result = out[0].Interface()
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}

// handleEvents streams events as SSE, starting with a replay of history.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")

	ch, history := s.hub.subscribe()
	defer s.hub.unsubscribe(ch)

	for _, msg := range history {
		fmt.Fprintf(w, "data: %s\n\n", msg)
	}
	flusher.Flush()

	for {
		select {
		case <-r.Context().Done():
			return
		case msg := <-ch:
			fmt.Fprintf(w, "data: %s\n\n", msg)
			flusher.Flush()
		}
	}
}

// Replay history limits.
const (
	maxLogs    = 300
	maxHistory = 2000
)

type event struct {
	name string
	key  string // for progress events: the item it reports on
	msg  []byte
}

// hub fans events out to subscribers and keeps an ordered history so a browser
// connecting later rebuilds the same state. Progress events replace their
// previous entry for the same item instead of piling up.
type hub struct {
	mu      sync.Mutex
	subs    map[chan []byte]bool
	history []event
}

func newHub() *hub {
	return &hub{subs: map[chan []byte]bool{}}
}

func (h *hub) publish(name string, data interface{}) {
	msg, err := json.Marshal(map[string]interface{}{"name": name, "data": data})
	if err != nil {
		return
	}
	e := event{name: name, key: progressKey(name, data), msg: msg}

	h.mu.Lock()
	defer h.mu.Unlock()
	if e.key != "" {
		h.drop(func(old event) bool { return old.name == e.name && old.key == e.key })
	}
	h.history = append(h.history, e)
	h.trim()
	for ch := range h.subs {
		select {
		case ch <- msg:
		default: // slow client: drop rather than block the backend
		}
	}
}

func (h *hub) resolve(name string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.drop(func(e event) bool { return e.name == name })
}

func (h *hub) subscribe() (chan []byte, [][]byte) {
	ch := make(chan []byte, 256)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.subs[ch] = true
	history := make([][]byte, len(h.history))
	for i, e := range h.history {
		history[i] = e.msg
	}
	return ch, history
}

func (h *hub) unsubscribe(ch chan []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.subs, ch)
}

// drop removes history entries matching match. Caller holds h.mu.
func (h *hub) drop(match func(event) bool) {
	kept := h.history[:0]
	for _, e := range h.history {
		if !match(e) {
			kept = append(kept, e)
		}
	}
	h.history = kept
}

// trim caps log lines and total history, oldest first. Caller holds h.mu.
func (h *hub) trim() {
	logs := 0
	for _, e := range h.history {
		if e.name == "log" {
			logs++
		}
	}
	excess := len(h.history) - maxHistory
	h.drop(func(e event) bool {
		if e.name == "log" && logs > maxLogs {
			logs--
			excess--
			return true
		}
		if excess > 0 && e.name != "disc:detected" {
			excess--
			return true
		}
		return false
	})
}

func progressKey(name string, data interface{}) string {
	var field string
	switch name {
	case "rip:progress":
		field = "driveID"
	case "encode:progress":
		field = "itemID"
	default:
		return ""
	}
	if m, ok := data.(map[string]interface{}); ok {
		return fmt.Sprint(m[field])
	}
	return ""
}

// bridgeJS provides window.go.ui.API and window.runtime.EventsOn, the two
// Wails globals the frontend uses.
const bridgeJS = `(() => {
  const call = async (method, args) => {
    const res = await fetch('/api/call/' + method, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(args),
    })
    const text = await res.text()
    if (!res.ok) throw text.trim()
    return text ? JSON.parse(text) : null
  }
  const API = new Proxy({}, { get: (_, method) => (...args) => call(method, args) })
  window.go = { ui: { API } }

  // The stream opens after the first EventsOn call returns, so every listener
  // registered in the same tick sees the replayed history. A reconnect would
  // replay history on top of existing state, so reload instead.
  const listeners = {}
  let source = null
  const connect = () => {
    let lost = false
    source = new EventSource('/api/events')
    source.onmessage = (e) => {
      const { name, data } = JSON.parse(e.data)
      for (const fn of listeners[name] || []) fn(data)
    }
    source.onerror = () => { lost = true }
    source.onopen = () => { if (lost) location.reload() }
  }
  window.runtime = {
    EventsOn: (name, fn) => {
      (listeners[name] ||= []).push(fn)
      if (!source) { source = true; setTimeout(connect) }
      return () => { listeners[name] = listeners[name].filter(f => f !== fn) }
    },
  }
})()
`

// noCache makes browsers revalidate the page's files on every load: they
// are read from disk, and an edit must show on the next reload. Unchanged
// files still answer 304 Not Modified.
func noCache(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		h.ServeHTTP(w, r)
	})
}
