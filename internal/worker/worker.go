// Package worker runs mkvauto as an encode worker: it takes jobs from a
// main mkvauto server, one at a time, and sends the results back. A job
// encodes a movie, or detects a movie's encoder settings.
//
// Each job is copied here first (resumable download). An encode is
// uploaded in resumable chunks, and the local copy is deleted only after
// the server has checked the upload's size and SHA-256. A detection sends
// the settings back and keeps the source, so encoding that movie next
// needs no second download.
package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/logs"
	"github.com/mmzim/mkvauto/internal/proc"
	"github.com/mmzim/mkvauto/internal/profile"
	"github.com/mmzim/mkvauto/internal/sysstats"
	"github.com/mmzim/mkvauto/internal/update"
	"github.com/mmzim/mkvauto/internal/wire"
)

const (
	idlePoll       = 15 * time.Second
	heartbeatEvery = 10 * time.Second
	uploadChunk    = 32 << 20
	maxRetryWait   = time.Minute
	// giveUpAfter bounds how long one request keeps retrying while the
	// server is unreachable; the server reaps the job after its lease.
	giveUpAfter = 10 * time.Minute
)

// Options configure a worker.
type Options struct {
	Server    string // e.g. http://host:8081
	JoinCode  string // one-time code; only needed the first time
	Name      string
	WorkDir   string // where jobs are copied and encoded
	StatePath string // saved token and current job
	Threads   int    // CPU cores HandBrake may use (0 = all)
	HandBrake string // HandBrakeCLI binary
}

type state struct {
	Server string `json:"server"`
	ID     string `json:"id"`
	Token  string `json:"token"`
	Job    string `json:"job,omitempty"`
	// Have is the job whose source is kept after detecting its settings.
	Have string `json:"have,omitempty"`
}

// errGone means the server took the job back (revoked, reaped, removed).
var errGone = errors.New("the server took this job back")

// errAuth means the token is unknown or revoked.
var errAuth = errors.New("the server does not know this worker; join again with a new code")

// Worker takes jobs from one server.
type Worker struct {
	opts   Options
	state  state
	client *http.Client

	// hb is the running HandBrake, so a pause from the server can freeze it;
	// paused is what the server last asked for.
	hbMu   sync.Mutex
	hb     *encode.HandBrake
	paused bool

	// updateErr is why the last update the server asked for failed; the
	// next claim reports it.
	updateErr string
}

// setHandBrake records the running encode (nil when it ends).
func (w *Worker) setHandBrake(hb *encode.HandBrake) {
	w.hbMu.Lock()
	w.hb = hb
	w.hbMu.Unlock()
}

// applyPause makes the running encode match the server's pause request.
// It reports whether the encode is paused now.
func (w *Worker) applyPause(paused bool) bool {
	w.hbMu.Lock()
	defer w.hbMu.Unlock()
	w.paused = paused
	if w.hb == nil {
		return false
	}
	if paused {
		w.hb.Pause()
	} else {
		w.hb.Resume()
	}
	return paused
}

// New loads the saved token, or joins with opts.JoinCode.
func New(ctx context.Context, opts Options) (*Worker, error) {
	opts.Server = strings.TrimRight(opts.Server, "/")
	if opts.HandBrake == "" {
		opts.HandBrake = "HandBrakeCLI"
	}
	w := &Worker{opts: opts, client: &http.Client{}}
	if err := os.MkdirAll(opts.WorkDir, 0755); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(opts.StatePath)
	if err == nil {
		if err := json.Unmarshal(data, &w.state); err != nil {
			return nil, fmt.Errorf("read %s: %w", opts.StatePath, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if opts.Server == "" {
		opts.Server = w.state.Server
		w.opts.Server = w.state.Server
	}
	if opts.Server == "" {
		return nil, errors.New("no server given (--server http://host:8081)")
	}
	// A saved token wins over --join, so a container that restarts with
	// the same (now spent) code keeps working.
	if w.state.Token == "" || w.state.Server != opts.Server {
		if opts.JoinCode == "" {
			return nil, errors.New("this worker has not joined " + opts.Server +
				" yet; get a join code from the Workers dialog and pass --join CODE")
		}
		if err := w.join(ctx); err != nil {
			return nil, err
		}
	}
	return w, nil
}

// keepState saves the state; a failure is logged, since the job at hand
// goes on without it.
func (w *Worker) keepState() {
	if err := w.saveState(); err != nil {
		log.Printf("could not save the worker state: %v", err)
	}
}

func (w *Worker) saveState() error {
	data, err := json.MarshalIndent(w.state, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(w.opts.StatePath), 0700); err != nil {
		return err
	}
	tmp := w.opts.StatePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, w.opts.StatePath)
}

func (w *Worker) join(ctx context.Context) error {
	body, _ := json.Marshal(map[string]string{"code": w.opts.JoinCode, "name": w.opts.Name})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		w.opts.Server+"/worker/join", bytes.NewReader(body))
	if err != nil {
		return err
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return fmt.Errorf("join %s: %w", w.opts.Server, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("join refused: %s", strings.TrimSpace(string(msg)))
	}
	var got struct{ ID, Token string }
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		return err
	}
	w.state = state{Server: w.opts.Server, ID: got.ID, Token: got.Token}
	log.Printf("joined %s as %q", w.opts.Server, w.opts.Name)
	return w.saveState()
}

// do sends a request, retrying network errors and 5xx answers with
// backoff. body is re-created for each try. 401 and 410 become errAuth
// and errGone.
func (w *Worker) do(ctx context.Context, method, path string,
	body func() io.Reader, header http.Header) (*http.Response, error) {
	wait := time.Second
	deadline := time.Now().Add(giveUpAfter)
	for {
		var reader io.Reader
		if body != nil {
			reader = body()
		}
		req, err := http.NewRequestWithContext(ctx, method, w.opts.Server+path, reader)
		if err != nil {
			return nil, err
		}
		for k, v := range header {
			req.Header[k] = v
		}
		req.Header.Set("Authorization", "Bearer "+w.state.Token)
		resp, err := w.client.Do(req)
		if err == nil {
			switch {
			case resp.StatusCode == http.StatusUnauthorized:
				resp.Body.Close()
				return nil, errAuth
			case resp.StatusCode == http.StatusGone:
				resp.Body.Close()
				return nil, errGone
			case resp.StatusCode < 500:
				return resp, nil
			}
			msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			resp.Body.Close()
			err = fmt.Errorf("%s %s: %s %s", method, path, resp.Status, strings.TrimSpace(string(msg)))
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if time.Now().After(deadline) {
			return nil, err
		}
		log.Printf("%v; retrying in %s", err, wait)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
		wait = min(wait*2, maxRetryWait)
	}
}

func jsonBody(v interface{}) func() io.Reader {
	data, _ := json.Marshal(v)
	return func() io.Reader { return bytes.NewReader(data) }
}

func expect(resp *http.Response, codes ...int) error {
	for _, c := range codes {
		if resp.StatusCode == c {
			return nil
		}
	}
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(msg)))
}

// Run takes jobs until ctx ends. A job in progress when ctx ends is given
// back to the server.
func (w *Worker) Run(ctx context.Context) error {
	w.releaseLeftover()
	log.Printf("worker %q waiting for jobs from %s", w.opts.Name, w.opts.Server)
	for {
		job, version, err := w.claim(ctx)
		if err != nil {
			if errors.Is(err, errAuth) || ctx.Err() != nil {
				return err
			}
			log.Printf("claim: %v", err)
		}
		if version != "" {
			if err := w.update(ctx, version); err != nil {
				log.Printf("update to %s: %v", version, err)
				// One header line, short enough for any server.
				text := strings.Join(strings.Fields(err.Error()), " ")
				w.updateErr = text[:min(len(text), 300)]
			}
		}
		if job == nil {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(idlePoll):
			}
			continue
		}
		if err := w.runJob(ctx, job); err != nil {
			if errors.Is(err, errAuth) {
				return err
			}
			log.Printf("job %s: %v", job.Title, err)
		}
		if ctx.Err() != nil {
			return nil
		}
	}
}

// releaseLeftover gives back a job a previous run did not finish, so the
// server does not wait for its lease to run out.
func (w *Worker) releaseLeftover() {
	if w.state.Job == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if resp, err := w.do(ctx, http.MethodPost, "/worker/jobs/"+w.state.Job+"/release",
		nil, nil); err == nil {
		resp.Body.Close()
	}
	os.RemoveAll(filepath.Join(w.opts.WorkDir, w.state.Job))
	if w.state.Have == w.state.Job {
		w.state.Have = ""
	}
	w.state.Job = ""
	w.keepState()
}

// update installs the worker build of version, which the server asked
// for, and starts it in place of this process (same PID, arguments and
// environment; the saved token and kept source carry over). It returns
// only when that fails. It runs between jobs, so no work is cut short.
func (w *Worker) update(ctx context.Context, version string) error {
	log.Printf("updating to mkvauto %s", version)
	if err := update.InstallWorker(ctx, version, w.tellUpdate); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	w.tellUpdate(update.Progress{Stage: update.Restarting})
	return syscall.Exec(exe, os.Args, os.Environ())
}

// tellUpdate tells the server the step the update is at, for the worker's
// card. It never holds the update up: a report that does not get through
// within a few seconds is dropped.
func (w *Worker) tellUpdate(p update.Progress) {
	data, err := json.Marshal(p)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		w.opts.Server+"/worker/update", bytes.NewReader(data))
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+w.state.Token)
	if resp, err := w.client.Do(req); err == nil {
		resp.Body.Close()
	}
}

// setStats adds how busy this machine is (X-Mkvauto-Stats), which the
// server shows on this worker's card.
func setStats(header http.Header) {
	if stats, err := json.Marshal(sysstats.Read()); err == nil {
		header.Set("X-Mkvauto-Stats", string(stats))
	}
}

// claim asks for a job. With none, the server may name a version to
// update to instead.
func (w *Worker) claim(ctx context.Context) (*wire.Job, string, error) {
	header := http.Header{
		"X-Mkvauto-Cores":   {strconv.Itoa(runtime.NumCPU())},
		"X-Mkvauto-Detect":  {"1"},
		"X-Mkvauto-Have":    {w.state.Have},
		"X-Mkvauto-Version": {update.Version},
	}
	setStats(header)
	if w.updateErr != "" {
		header.Set("X-Mkvauto-Update-Error", w.updateErr)
	}
	resp, err := w.do(ctx, http.MethodPost, "/worker/claim", nil, header)
	if err != nil {
		return nil, "", err
	}
	w.updateErr = ""
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return nil, resp.Header.Get("X-Mkvauto-Update"), nil
	}
	if err := expect(resp, http.StatusOK); err != nil {
		return nil, "", err
	}
	var job wire.Job
	if err := json.NewDecoder(resp.Body).Decode(&job); err != nil {
		return nil, "", err
	}
	if job.ID == "" || strings.ContainsAny(job.ID, `/\.`) {
		return nil, "", fmt.Errorf("bad job id %q", job.ID)
	}
	return &job, "", nil
}

// progress is what heartbeats report; step says what a settings
// detection is doing.
type progress struct {
	mu       sync.Mutex
	stage    string
	progress float64
	step     string
}

func (p *progress) setStep(step string) {
	p.mu.Lock()
	p.step = step
	p.mu.Unlock()
}

func (p *progress) getStep() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.step
}

func (p *progress) set(stage string, value float64) {
	p.mu.Lock()
	p.stage, p.progress = stage, value
	p.mu.Unlock()
}

func (p *progress) get() (string, float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stage, p.progress
}

// jobRun is one job in progress on this worker.
type jobRun struct {
	w      *Worker
	job    *wire.Job
	dir    string
	status *progress
	// done is set once the server has the job back or accepted the result,
	// so there is nothing left to give back. keep holds on to the source of
	// a detected movie for its encode.
	done, keep bool
}

// runJob downloads one job, then encodes and uploads it, or detects its
// settings.
func (w *Worker) runJob(parent context.Context, job *wire.Job) error {
	log.Printf("took %s (%d MB)", job.Title, job.SourceSize>>20)
	// Only one kept source at a time: drop it unless this job uses it.
	if w.state.Have != "" && w.state.Have != job.ID {
		os.RemoveAll(filepath.Join(w.opts.WorkDir, w.state.Have))
	}
	w.state.Have = ""
	w.state.Job = job.ID
	w.keepState()
	run := &jobRun{w: w, job: job, dir: filepath.Join(w.opts.WorkDir, job.ID),
		status: &progress{stage: "downloading"}}
	defer run.finish()
	if err := os.MkdirAll(run.dir, 0755); err != nil {
		return run.fail(err)
	}

	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	go w.heartbeat(ctx, cancel, job.ID, run.status)
	return run.work(ctx)
}

// finish gives back a job that was not finished, and clears its files
// unless its source is kept.
func (r *jobRun) finish() {
	if !r.done {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		if resp, err := r.w.do(ctx, http.MethodPost,
			"/worker/jobs/"+r.job.ID+"/release", nil, nil); err == nil {
			resp.Body.Close()
		}
		cancel()
	}
	if r.keep {
		r.w.state.Have = r.job.ID
	} else {
		os.RemoveAll(r.dir)
	}
	r.w.state.Job = ""
	r.w.keepState()
}

// work downloads the job's files, then detects its settings or encodes it
// and uploads the result.
func (r *jobRun) work(ctx context.Context) error {
	job := r.job
	source := filepath.Join(r.dir, "source"+filepath.Ext(job.SourceName))
	if err := r.w.download(ctx, "/worker/jobs/"+job.ID+"/source", source,
		job.SourceSize, r.status); err != nil {
		return r.stopped(ctx, err)
	}
	if job.Kind == wire.JobDetect {
		return r.detect(ctx, source)
	}
	presetPath := ""
	if job.PresetFile != "" {
		presetPath = filepath.Join(r.dir, "preset.json")
		if err := r.w.download(ctx, "/worker/jobs/"+job.ID+"/preset",
			presetPath, -1, nil); err != nil {
			return r.stopped(ctx, err)
		}
	}

	output := filepath.Join(r.dir, "encoded"+job.OutputExt)
	r.status.set("encoding", 0)
	if err := r.w.encode(ctx, job, source, presetPath, output, r.status); err != nil {
		if ctx.Err() == nil {
			return r.fail(err)
		}
		return r.stopped(ctx, err)
	}
	os.Remove(source) // free the space before uploading
	return r.upload(ctx, output)
}

// upload sends the encode to the server, again after a failure, up to
// three times.
func (r *jobRun) upload(ctx context.Context, output string) error {
	r.status.set("uploading", 0)
	for attempt := 1; ; attempt++ {
		err := r.w.upload(ctx, r.job.ID, output, r.status)
		if err == nil {
			err = r.w.complete(ctx, r.job.ID, output)
		}
		if err == nil {
			r.done = true
			log.Printf("finished %s", r.job.Title)
			return nil
		}
		if ctx.Err() != nil || errors.Is(err, errGone) ||
			errors.Is(err, errAuth) || attempt == 3 {
			return r.stopped(ctx, err)
		}
		log.Printf("upload of %s: %v; sending it again", r.job.Title, err)
	}
}

// limits are how the programs of job run: the server's core limit for
// this worker, else its own --threads, and adaptive unless the server says
// foreground.
func (w *Worker) limits(job *wire.Job) proc.Limits {
	cores := w.opts.Threads
	if job.Threads > 0 {
		cores = job.Threads
	}
	return proc.Limits{Cores: cores, Adaptive: !job.Foreground}
}

// detect picks the encoder settings of a downloaded movie and sends them
// to the server, keeping the source when the server took them.
func (r *jobRun) detect(ctx context.Context, source string) error {
	job, status := r.job, r.status
	status.set("detecting", 0)
	detectCtx, cancel := context.WithTimeout(
		proc.WithLimits(ctx, r.w.limits(job)), profile.DetectTimeout)
	defer cancel()
	hints := profile.Hints{}
	if job.Hints != nil {
		hints = *job.Hints
	}
	step := func(text string, done float64) {
		if status.getStep() != text {
			log.Printf("%s: %s", job.Title, text)
		}
		status.setStep(text)
		status.set("detecting", done*100)
	}
	settings := profile.Detect(detectCtx, r.w.opts.HandBrake, source, hints,
		job.DiscType, step)
	if ctx.Err() != nil {
		// Stopped or taken back: a cancelled detection is not a result.
		return r.stopped(ctx, ctx.Err())
	}
	resp, err := r.w.do(ctx, http.MethodPost, "/worker/jobs/"+job.ID+"/profile",
		jsonBody(settings), nil)
	if err != nil {
		return r.stopped(ctx, err)
	}
	defer resp.Body.Close()
	if err := expect(resp, http.StatusNoContent); err != nil {
		return err
	}
	r.done, r.keep = true, true
	log.Printf("detected the settings of %s: %s", job.Title, settings.Class)
	return nil
}

// stopped explains why a job ended early. A job the server took back
// needs no release.
func (r *jobRun) stopped(ctx context.Context, err error) error {
	if cause := context.Cause(ctx); errors.Is(cause, errGone) || errors.Is(err, errGone) {
		r.done = true
		return errGone
	}
	return err
}

// fail reports an encode error, so the job is not handed out again.
func (r *jobRun) fail(err error) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	resp, ferr := r.w.do(ctx, http.MethodPost, "/worker/jobs/"+r.job.ID+"/fail",
		jsonBody(map[string]string{"error": r.w.opts.Name + ": " + err.Error()}), nil)
	if ferr == nil {
		resp.Body.Close()
		r.done = true
	}
	return err
}

// heartbeat keeps the lease and cancels the job if the server took it back.
func (w *Worker) heartbeat(ctx context.Context, cancel context.CancelCauseFunc,
	id string, status *progress) {
	ticker := time.NewTicker(heartbeatEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		stage, value := status.get()
		w.hbMu.Lock()
		frozen := w.paused && w.hb != nil
		w.hbMu.Unlock()
		if frozen && stage == "encoding" {
			stage = "paused"
		}
		header := http.Header{}
		setStats(header)
		resp, err := w.do(ctx, http.MethodPost, "/worker/jobs/"+id+"/heartbeat",
			jsonBody(map[string]interface{}{"stage": stage, "progress": value,
				"step": status.getStep()}), header)
		if errors.Is(err, errGone) || errors.Is(err, errAuth) {
			log.Printf("server stopped this job: %v", err)
			cancel(errGone)
			return
		}
		if err == nil {
			var answer struct{ Paused bool }
			if json.NewDecoder(resp.Body).Decode(&answer) == nil {
				w.applyPause(answer.Paused)
			}
			resp.Body.Close()
		}
	}
}

// download fetches path into dest, resuming a partial file with a Range
// request. size < 0 means unknown.
func (w *Worker) download(ctx context.Context, path, dest string, size int64,
	status *progress) error {
	for attempt := 0; ; attempt++ {
		var have int64
		if info, err := os.Stat(dest); err == nil {
			have = info.Size()
		}
		if size >= 0 && have == size {
			return nil
		}
		if size >= 0 && have > size {
			os.Remove(dest)
			have = 0
		}
		err := w.fetch(ctx, path, dest, have, size, status)
		if err == nil && size < 0 {
			return nil
		}
		var refused *refusedError
		if errors.As(err, &refused) {
			return refused.err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if attempt >= 20 {
				return err
			}
			log.Printf("download: %v; resuming", err)
			time.Sleep(time.Duration(min(attempt+1, 30)) * time.Second)
		}
		// Loop to check the size and resume if the copy stopped short.
	}
}

// refusedError wraps a reply that retrying cannot change: the server
// answered, but not with the file.
type refusedError struct{ err error }

func (e *refusedError) Error() string { return e.err.Error() }

// fetch makes one request for path from byte have on and copies the answer
// into dest. A server that ignores the range sends the whole file again.
func (w *Worker) fetch(ctx context.Context, path, dest string, have, size int64,
	status *progress) error {
	header := http.Header{}
	if have > 0 {
		header.Set("Range", fmt.Sprintf("bytes=%d-", have))
	}
	resp, err := w.do(ctx, http.MethodGet, path, nil, header)
	if err != nil {
		return &refusedError{err}
	}
	defer resp.Body.Close()
	if err := expect(resp, http.StatusOK, http.StatusPartialContent); err != nil {
		return &refusedError{err}
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_APPEND
	if resp.StatusCode == http.StatusOK {
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
		have = 0
	}
	file, err := os.OpenFile(dest, flags, 0644)
	if err != nil {
		return &refusedError{err}
	}
	var src io.Reader = resp.Body
	if status != nil && size > 0 {
		src = &countingReader{r: resp.Body, n: have, total: size, status: status}
	}
	_, err = io.Copy(file, src)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	return err
}

type countingReader struct {
	r      io.Reader
	n      int64
	total  int64
	status *progress
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	stage, _ := c.status.get()
	c.status.set(stage, float64(c.n)*100/float64(c.total))
	return n, err
}

func (w *Worker) encode(ctx context.Context, job *wire.Job, source, preset, output string,
	status *progress) error {
	cfg := &config.Config{}
	cfg.HandBrake.BinaryPath = w.opts.HandBrake
	limits := w.limits(job)
	cfg.HandBrake.Threads, cfg.HandBrake.Adaptive = limits.Cores, limits.Adaptive
	profile := config.HandBrakeProfile{
		PresetName:        job.PresetName,
		AudioLanguages:    job.AudioLangs,
		SubtitleLanguages: job.SubLangs,
	}
	if preset != "" {
		profile.PresetFile = preset // absolute; PresetsDir stays empty
	}
	cfg.HandBrake.BluRay = profile
	cfg.HandBrake.DVD = profile
	cfg.HandBrake.UHD4K = profile

	item := &encode.QueueItem{
		ID: job.ID, SourcePath: source, DestPath: output, DiscType: job.DiscType,
		Settings: job.Settings,
	}
	progressCh := make(chan float64, 16)
	logCh := make(chan logs.Entry, 256)
	finished := make(chan struct{})
	go func() {
		for {
			select {
			case p := <-progressCh:
				status.set("encoding", p)
			case entry := <-logCh:
				log.Printf("[HandBrake] %s", entry.Message)
			case <-finished:
				return
			}
		}
	}()
	hb := encode.NewHandBrake(cfg)
	hb.Step = func(_, text string, done float64) {
		status.setStep(text)
		status.set("encoding", done*100)
	}
	w.setHandBrake(hb)
	defer w.setHandBrake(nil)
	err := hb.Encode(ctx, item, progressCh, logCh)
	close(finished)
	if err != nil {
		return err
	}
	info, err := os.Stat(output)
	if err != nil || info.Size() == 0 {
		return fmt.Errorf("HandBrake wrote no output")
	}
	return nil
}

// upload sends the encode in chunks, starting where the server's copy ends.
func (w *Worker) upload(ctx context.Context, id, path string, status *progress) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	size := info.Size()

	resp, err := w.do(ctx, http.MethodGet, "/worker/jobs/"+id+"/upload", nil, nil)
	if err != nil {
		return err
	}
	var at struct{ Offset int64 }
	err = json.NewDecoder(resp.Body).Decode(&at)
	resp.Body.Close()
	if err != nil {
		return err
	}
	offset := at.Offset
	if offset > size {
		offset = 0 // cannot match; the size check at complete restarts it
	}
	buf := make([]byte, uploadChunk)
	for offset < size {
		n, err := f.ReadAt(buf, offset)
		if err != nil && err != io.EOF {
			return err
		}
		chunk := buf[:n]
		resp, err := w.do(ctx, http.MethodPut,
			fmt.Sprintf("/worker/jobs/%s/upload?offset=%d", id, offset),
			func() io.Reader { return bytes.NewReader(chunk) },
			http.Header{"Content-Type": {"application/octet-stream"}})
		if err != nil {
			return err
		}
		var next struct{ Offset int64 }
		decodeErr := json.NewDecoder(resp.Body).Decode(&next)
		code := resp.StatusCode
		resp.Body.Close()
		if code != http.StatusOK && code != http.StatusConflict {
			return fmt.Errorf("upload chunk: %d", code)
		}
		if decodeErr != nil {
			return decodeErr
		}
		if next.Offset > size || next.Offset < 0 {
			return fmt.Errorf("server reports offset %d past the file end", next.Offset)
		}
		offset = next.Offset
		status.set("uploading", float64(offset)*100/float64(size))
	}
	return nil
}

func (w *Worker) complete(ctx context.Context, id, path string) error {
	sum, size, err := wire.FileSHA256(path)
	if err != nil {
		return err
	}
	resp, err := w.do(ctx, http.MethodPost, "/worker/jobs/"+id+"/complete",
		jsonBody(map[string]interface{}{"size": size, "sha256": sum}), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return expect(resp, http.StatusNoContent, http.StatusOK)
}
