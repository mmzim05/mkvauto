package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/logs"
	"github.com/mmzim/mkvauto/internal/notify"
	"github.com/mmzim/mkvauto/internal/profile"
	"github.com/mmzim/mkvauto/internal/sysstats"
	"github.com/mmzim/mkvauto/internal/update"
	"github.com/mmzim/mkvauto/internal/wire"
	"github.com/mmzim/mkvauto/internal/worker"
)

// fakeHandBrake writes a HandBrakeCLI stand-in that copies -i to -o and
// appends "+encoded". With fail set it exits 1.
func fakeHandBrake(t *testing.T, fail bool) string {
	t.Helper()
	script := `#!/bin/sh
while [ $# -gt 0 ]; do
  case "$1" in
    -i) in="$2"; shift ;;
    -o) out="$2"; shift ;;
    --preset-import-file) [ -f "$2" ] || { echo "no preset $2"; exit 3; } ; shift ;;
  esac
  shift
done
echo "Encoding: task 1 of 1, 50.00 %"
`
	if fail {
		script += "echo 'x264 [error]: boom'\nexit 1\n"
	} else {
		script += "cat \"$in\" > \"$out\" && printf '+encoded' >> \"$out\"\necho \"Encoding: task 1 of 1, 100.00 %\"\n"
	}
	path := filepath.Join(t.TempDir(), "HandBrakeCLI")
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	return path
}

// localPaused stands in for this machine's encode pause.
var localPaused atomic.Bool

// clusterApp is a hub with a queue, a worker API on an httptest server and
// one queued job.
func clusterApp(t *testing.T) (*Hub, *httptest.Server, *encode.QueueItem) {
	t.Helper()
	dir := t.TempDir()
	store := config.NewStore(&config.Config{})
	store.Update(func(c *config.Config) { c.HandBrake.PresetsDir = filepath.Join(dir, "presets") })
	os.MkdirAll(store.Get().HandBrake.PresetsDir, 0755)
	queue := encode.NewQueue(filepath.Join(dir, "queue.json"))
	a := New(filepath.Join(dir, "workers.json"), Deps{
		Queue:        queue,
		Config:       store.Get,
		UpdateConfig: store.Update,
		Log:          func(logs.Entry) {},
		Emit:         func(string, interface{}) {},
		Notifier:     func() notify.Notifier { return notify.NewMulti() },
		Restarting:   func() bool { return false },
		FinishDetect: func(id, worker string, settings profile.Settings) error {
			return queue.SetProfile(id, worker, &settings)
		},
		DetectHints:    func(encode.QueueItem) profile.Hints { return profile.Hints{} },
		EncodeFinished: func(string) {},
		LocalPaused:    localPaused.Load,
		SetLocalPaused: localPaused.Store,
	})

	movie := filepath.Join(dir, "Movies", "Heat (1995)")
	os.MkdirAll(movie, 0755)
	source := filepath.Join(movie, "Heat (1995) - Raw.mkv")
	// Bigger than one upload chunk would be slow; a few MB still crosses
	// buffer boundaries.
	data := bytes.Repeat([]byte("frame-"), 600_000)
	if err := os.WriteFile(source, data, 0644); err != nil {
		t.Fatal(err)
	}
	item := &encode.QueueItem{
		ID: "job1", SourcePath: source, TitleName: "Heat",
		DestPath: filepath.Join(movie, "Heat (1995) - Encoded.mkv"),
		DiscType: disk.DiscTypeBluRay, Status: encode.StatusQueued,
	}
	a.Queue.Add(item)

	srv := httptest.NewServer(a.Handler())
	t.Cleanup(srv.Close)
	return a, srv, item
}

func startWorker(t *testing.T, ctx context.Context, srv *httptest.Server,
	code, handbrake string) (*worker.Worker, error) {
	dir := t.TempDir()
	return worker.New(ctx, worker.Options{
		Server: srv.URL, JoinCode: code, Name: "shire", WorkDir: dir,
		StatePath: filepath.Join(dir, "worker.json"), HandBrake: handbrake,
	})
}

func waitStatus(t *testing.T, a *Hub, id string, want encode.ItemStatus) encode.QueueItem {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if item, ok := a.Queue.Get(id); ok && item.Status == want {
			return item
		}
		time.Sleep(20 * time.Millisecond)
	}
	item, _ := a.Queue.Get(id)
	t.Fatalf("job status %v, want %v (error %q)", item.Status, want, item.Error)
	return item
}

func TestWorkerEncodesJobEndToEnd(t *testing.T) {
	a, srv, item := clusterApp(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w, err := startWorker(t, ctx, srv, a.JoinCode(), fakeHandBrake(t, false))
	if err != nil {
		t.Fatal(err)
	}
	go w.Run(ctx)

	waitStatus(t, a, item.ID, encode.StatusComplete)
	got, err := os.ReadFile(item.DestPath)
	if err != nil {
		t.Fatal(err)
	}
	src, _ := os.ReadFile(item.SourcePath)
	if !bytes.Equal(got, append(src, "+encoded"...)) {
		t.Fatalf("encode has %d bytes, want source + marker", len(got))
	}
	if _, err := os.Stat(partPath(*item)); err == nil {
		t.Error("upload part file left behind")
	}
	if workers := a.Workers(); len(workers) != 1 || workers[0].Name != "shire" {
		t.Errorf("workers = %+v", workers)
	}
}

func TestWorkerReportsEncodeFailure(t *testing.T) {
	a, srv, item := clusterApp(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w, err := startWorker(t, ctx, srv, a.JoinCode(), fakeHandBrake(t, true))
	if err != nil {
		t.Fatal(err)
	}
	go w.Run(ctx)
	failed := waitStatus(t, a, item.ID, encode.StatusFailed)
	if !strings.Contains(failed.Error, "shire") {
		t.Errorf("error %q does not name the worker", failed.Error)
	}
	if _, err := os.Stat(item.DestPath); err == nil {
		t.Error("failed encode left an output file")
	}
}

func TestJoinCodeIsSingleUse(t *testing.T) {
	a, srv, _ := clusterApp(t)
	code := a.JoinCode()
	if _, err := startWorker(t, context.Background(), srv, code, "true"); err != nil {
		t.Fatal(err)
	}
	if _, err := startWorker(t, context.Background(), srv, code, "true"); err == nil {
		t.Fatal("join code worked twice")
	}
	if _, err := startWorker(t, context.Background(), srv, "WRONGCODE1", "true"); err == nil {
		t.Fatal("made-up join code accepted")
	}
}

// joinRaw joins and returns the token, for driving the API by hand.
func joinRaw(t *testing.T, a *Hub, srv *httptest.Server) (string, string) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"code": a.JoinCode(), "name": "raw"})
	resp, err := http.Post(srv.URL+"/worker/join", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var got struct{ ID, Token string }
	json.NewDecoder(resp.Body).Decode(&got)
	return got.ID, got.Token
}

func call(t *testing.T, srv *httptest.Server, token, method, path string, body []byte) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(method, srv.URL+path, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestUploadRejectsGapsAndBadChecksum(t *testing.T) {
	a, srv, item := clusterApp(t)
	_, token := joinRaw(t, a, srv)
	if resp := call(t, srv, token, "POST", "/worker/claim", nil); resp.StatusCode != 200 {
		t.Fatalf("claim: %s", resp.Status)
	}
	up := "/worker/jobs/" + item.ID + "/upload"
	if resp := call(t, srv, token, "PUT", up+"?offset=5", []byte("late")); resp.StatusCode != http.StatusConflict {
		t.Fatalf("gap upload: %s, want 409", resp.Status)
	}
	if resp := call(t, srv, token, "PUT", up+"?offset=0", []byte("hello")); resp.StatusCode != 200 {
		t.Fatalf("upload: %s", resp.Status)
	}
	// A resent chunk (lost answer) is refused with the real offset.
	resp := call(t, srv, token, "PUT", up+"?offset=0", []byte("hello"))
	var at struct{ Offset int64 }
	json.NewDecoder(resp.Body).Decode(&at)
	if resp.StatusCode != http.StatusConflict || at.Offset != 5 {
		t.Fatalf("resent chunk: %s offset %d, want 409 at 5", resp.Status, at.Offset)
	}
	body, _ := json.Marshal(map[string]interface{}{"size": 5, "sha256": strings.Repeat("0", 64)})
	if resp := call(t, srv, token, "POST", "/worker/jobs/"+item.ID+"/complete", body); resp.StatusCode != http.StatusConflict {
		t.Fatalf("bad checksum: %s, want 409", resp.Status)
	}
	if _, err := os.Stat(item.DestPath); err == nil {
		t.Fatal("damaged upload moved into the library")
	}
	if info, _ := os.Stat(partPath(*item)); info == nil || info.Size() != 0 {
		t.Fatal("damaged upload not reset")
	}
}

func TestRevokedWorkerLosesJob(t *testing.T) {
	a, srv, item := clusterApp(t)
	id, token := joinRaw(t, a, srv)
	call(t, srv, token, "POST", "/worker/claim", nil)
	if err := a.Revoke(id); err != nil {
		t.Fatal(err)
	}
	if got, _ := a.Queue.Get(item.ID); got.Status != encode.StatusQueued || got.Worker != "" {
		t.Fatalf("job after revoke: %+v", got)
	}
	if resp := call(t, srv, token, "POST", "/worker/claim", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked token: %s, want 401", resp.Status)
	}
}

func TestOtherWorkerCannotTouchJob(t *testing.T) {
	a, srv, item := clusterApp(t)
	_, first := joinRaw(t, a, srv)
	_, second := joinRaw(t, a, srv)
	call(t, srv, first, "POST", "/worker/claim", nil)
	if resp := call(t, srv, second, "POST", "/worker/claim", nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("second claim: %s, want 204", resp.Status)
	}
	for _, path := range []string{"/source", "/upload"} {
		if resp := call(t, srv, second, "GET", "/worker/jobs/"+item.ID+path, nil); resp.StatusCode != http.StatusGone {
			t.Errorf("GET %s by other worker: %s, want 410", path, resp.Status)
		}
	}
	if resp := call(t, srv, second, "GET", "/worker/jobs/../../etc/passwd/source", nil); resp.StatusCode == 200 {
		t.Error("path traversal served a file")
	}
}

func TestSourceDownloadResumes(t *testing.T) {
	a, srv, item := clusterApp(t)
	_, token := joinRaw(t, a, srv)
	call(t, srv, token, "POST", "/worker/claim", nil)
	req, _ := http.NewRequest("GET", srv.URL+"/worker/jobs/"+item.ID+"/source", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Range", "bytes=6-11")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	buf.ReadFrom(resp.Body)
	if resp.StatusCode != http.StatusPartialContent || buf.String() != "frame-" {
		t.Fatalf("range: %s %q", resp.Status, buf.String())
	}
}

func TestMissingPresetFailsJobOnce(t *testing.T) {
	a, srv, item := clusterApp(t)
	a.Queue.Add(&encode.QueueItem{ID: "job2", SourcePath: item.SourcePath, DiscType: disk.DiscTypeBluRay,
		DestPath: item.DestPath + "2", Status: encode.StatusQueued})
	a.Queue.Remove(item.ID)
	a.UpdateConfig(func(c *config.Config) { c.HandBrake.BluRay.PresetFile = "gone.json" })
	_, token := joinRaw(t, a, srv)
	if resp := call(t, srv, token, "POST", "/worker/claim", nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("claim: %s, want 204", resp.Status)
	}
	if got, _ := a.Queue.Get("job2"); got.Status != encode.StatusFailed {
		t.Fatalf("job with missing preset: %v, want failed", got.Status)
	}
}

func TestSettingsAreValidatedAndSentWithJobs(t *testing.T) {
	a, srv, item := clusterApp(t)
	id, token := joinRaw(t, a, srv)
	workers := a.Workers()
	if len(workers) != 1 || !workers[0].Enabled || workers[0].Color == "" ||
		!workers[0].Adaptive {
		t.Fatalf("new worker = %+v, want enabled and adaptive with a default colour", workers)
	}
	good := Settings{Name: "  shire-1  ", Color: "#FF8800", Threads: 6, Enabled: true, AutoEncode: true}
	if err := a.Update(id, good); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]Settings{
		"colour":  {Name: "x", Color: "red", Enabled: true},
		"threads": {Name: "x", Color: "#ffffff", Threads: -1, Enabled: true},
	} {
		if err := a.Update(id, bad); err == nil {
			t.Errorf("bad %s accepted", name)
		}
	}
	if err := a.Update("missing", good); err == nil {
		t.Error("unknown worker updated")
	}
	got := a.Workers()[0]
	if got.Name != "shire-1" || got.Color != "#ff8800" || got.Threads != 6 {
		t.Fatalf("saved settings = %+v", got)
	}

	// The core settings ride along with the job; the worker reports its cores.
	req, _ := http.NewRequest("POST", srv.URL+"/worker/claim", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Mkvauto-Cores", "24")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var job wire.Job
	json.NewDecoder(resp.Body).Decode(&job)
	// good leaves Adaptive off: the job runs in the foreground.
	if job.ID != item.ID || job.Threads != 6 || !job.Foreground {
		t.Fatalf("job = %+v, want the worker's core and priority settings", job)
	}
	if a.Workers()[0].Cores != 24 {
		t.Errorf("cores = %d, want the reported 24", a.Workers()[0].Cores)
	}
}

func TestPausedWorkerTakesNoJob(t *testing.T) {
	a, srv, item := clusterApp(t)
	id, token := joinRaw(t, a, srv)
	if err := a.Update(id, Settings{Name: "w", Color: "#ffffff", Enabled: false, AutoEncode: true}); err != nil {
		t.Fatal(err)
	}
	if resp := call(t, srv, token, "POST", "/worker/claim", nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("paused worker claim: %s, want 204", resp.Status)
	}
	if got, _ := a.Queue.Get(item.ID); got.Status != encode.StatusQueued {
		t.Fatalf("job taken by a paused worker: %+v", got)
	}
	a.Update(id, Settings{Name: "w", Color: "#ffffff", Enabled: true, AutoEncode: true})
	if resp := call(t, srv, token, "POST", "/worker/claim", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("resumed worker claim: %s, want 200", resp.Status)
	}
}

func TestHeartbeatTellsWorkerToPause(t *testing.T) {
	a, srv, item := clusterApp(t)
	id, token := joinRaw(t, a, srv)
	call(t, srv, token, "POST", "/worker/claim", nil)
	beat := func() bool {
		resp := call(t, srv, token, "POST", "/worker/jobs/"+item.ID+"/heartbeat",
			[]byte(`{"stage":"encoding","progress":10}`))
		var answer struct{ Paused bool }
		json.NewDecoder(resp.Body).Decode(&answer)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("heartbeat: %s", resp.Status)
		}
		return answer.Paused
	}
	if beat() {
		t.Fatal("a running worker was told to pause")
	}
	a.Update(id, Settings{Name: "w", Color: "#ffffff", Enabled: false, AutoEncode: true})
	if !beat() {
		t.Fatal("a paused worker was not told to pause")
	}
	// A paused worker keeps its lease: the job is not taken back.
	if got, _ := a.Queue.Get(item.ID); got.Worker != id || got.Stage != "encoding" {
		t.Fatalf("job after pause = %+v, want still held", got)
	}
	a.Update(id, Settings{Name: "w", Color: "#ffffff", Enabled: true, AutoEncode: true})
	if beat() {
		t.Fatal("a resumed worker was still told to pause")
	}
}

func TestLocalEncoderIsListedAsWorker(t *testing.T) {
	a, _, _ := clusterApp(t)
	if err := a.reg.load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { localPaused.Store(false) })

	workers := a.Workers()
	if len(workers) != 1 || !workers[0].Local || !workers[0].Online {
		t.Fatalf("workers = %+v, want only the online local encoder", workers)
	}
	if err := a.Revoke(LocalID); err == nil {
		t.Error("RevokeWorker removed the local encoder")
	}

	err := a.Update(LocalID, Settings{
		Name: "gandalf", Color: "#81C784", Threads: 8, Enabled: false, AutoEncode: true})
	if err != nil {
		t.Fatal(err)
	}
	if a.Config().HandBrake.Threads != 8 || a.Config().HandBrake.Adaptive {
		t.Errorf("config limits = %+v, want 8 cores, not adaptive",
			a.Config().HandBrake.Limits())
	}
	got := a.Workers()[0]
	if got.Name != "gandalf" || got.Color != "#81c784" || got.Enabled {
		t.Errorf("local worker = %+v, want gandalf, #81c784, paused", got)
	}
	if !localPaused.Load() {
		t.Error("pausing the local worker did not pause encoding")
	}

	// The local record has no token, so an empty-hash match is impossible.
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Authorization", "Bearer x")
	if a.reg.authenticate(req) != nil {
		t.Error("a token signed in as the local encoder")
	}

	a.UpdateConfig(func(c *config.Config) { c.HandBrake.NoLocalEncode = true })
	if workers := a.Workers(); len(workers) != 0 {
		t.Errorf("no_local_encode still lists %+v", workers)
	}
}

func TestAutoEncodeOffTakesNoNewJob(t *testing.T) {
	a, srv, item := clusterApp(t)
	if err := a.reg.load(); err != nil {
		t.Fatal(err)
	}
	_, token := joinRaw(t, a, srv)
	if err := a.SetAutoEncodeAll(false); err != nil {
		t.Fatal(err)
	}
	for _, w := range a.Workers() {
		if w.AutoEncode {
			t.Errorf("worker %s still has auto encode on", w.Name)
		}
	}
	if a.LocalAutoEncode() {
		t.Error("the local encoder still takes jobs")
	}
	if resp := call(t, srv, token, "POST", "/worker/claim", nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("claim with auto encode off: %s, want 204", resp.Status)
	}
	if got, _ := a.Queue.Get(item.ID); got.Status != encode.StatusQueued {
		t.Fatalf("job taken with auto encode off: %+v", got)
	}
	a.SetAutoEncodeAll(true)
	if resp := call(t, srv, token, "POST", "/worker/claim", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("claim with auto encode on: %s, want 200", resp.Status)
	}
}

func TestWorkerDetectsSettingsThenEncodesThatMovie(t *testing.T) {
	a, srv, older := clusterApp(t)
	source := filepath.Join(filepath.Dir(older.SourcePath), "Ronin (1998) - Raw.mkv")
	if err := os.WriteFile(source, bytes.Repeat([]byte("frame-"), 400_000), 0644); err != nil {
		t.Fatal(err)
	}
	detect := &encode.QueueItem{ID: "job2", SourcePath: source, TitleName: "Ronin",
		DestPath: strings.Replace(source, "Raw", "Encoded", 1),
		DiscType: disk.DiscTypeUHD4K, Status: encode.StatusQueued, Analyzing: true}
	a.Queue.Add(detect)
	downloads := map[string]int{}
	counted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/source") && r.Header.Get("Range") == "" {
			downloads[r.PathValue("id")+r.URL.Path]++
		}
		srv.Config.Handler.ServeHTTP(w, r)
	}))
	defer counted.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w, err := startWorker(t, ctx, counted, a.JoinCode(), fakeHandBrake(t, false))
	if err != nil {
		t.Fatal(err)
	}
	go w.Run(ctx)

	detected := waitStatus(t, a, detect.ID, encode.StatusComplete)
	if detected.Settings == nil || detected.Settings.MaxWidth != 3840 ||
		!strings.Contains(strings.Join(detected.Settings.Reasons, " "), "inspection failed") {
		t.Fatalf("settings from the worker: %+v", detected.Settings)
	}
	first := waitStatus(t, a, older.ID, encode.StatusComplete)
	if !detected.CompletedAt.Before(*first.CompletedAt) {
		t.Error("the worker did not encode the movie it detected first")
	}
	if n := downloads["/worker/jobs/job2/source"]; n != 1 {
		t.Errorf("the detected movie was downloaded %d times, want 1", n)
	}
}

func TestEncodeFirstWorkerTakesEncodeBeforeDetection(t *testing.T) {
	dir := t.TempDir()
	a := &Hub{Deps: Deps{Queue: encode.NewQueue(filepath.Join(dir, "queue.json"))}}
	a.Queue.Add(&encode.QueueItem{ID: "detect", Status: encode.StatusQueued,
		Analyzing: true})
	a.Queue.Add(&encode.QueueItem{ID: "encode", Status: encode.StatusQueued})
	r := httptest.NewRequest(http.MethodPost, "/worker/claim", nil)
	r.Header.Set("X-Mkvauto-Detect", "1")

	worker := &Worker{ID: "w1", Name: "shire", EncodeFirst: true}
	if got := a.claimFor(r, worker); got == nil || got.ID != "encode" {
		t.Fatalf("encode-first worker claimed %+v, want the encode", got)
	}
	other := &Worker{ID: "w2", Name: "rohan"}
	if got := a.claimFor(r, other); got == nil || got.ID != "detect" {
		t.Fatalf("default worker claimed %+v, want the detection", got)
	}
}

func TestWorkerIsAskedToUpdateBetweenJobs(t *testing.T) {
	a, srv, item := clusterApp(t)
	id, token := joinRaw(t, a, srv)
	claim := func(version, failed string) *http.Response {
		req, _ := http.NewRequest("POST", srv.URL+"/worker/claim", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Mkvauto-Version", version)
		if failed != "" {
			req.Header.Set("X-Mkvauto-Update-Error", failed)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	worker := func() Info {
		for _, w := range a.Workers() {
			if w.ID == id {
				return w
			}
		}
		t.Fatalf("no worker %s", id)
		return Info{}
	}

	// An older worker is shown as outdated; it takes jobs until asked.
	if resp := claim("0.0.1", ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("claim: %s, want a job", resp.Status)
	}
	if w := worker(); w.Version != "0.0.1" || !w.Outdated || w.Updating {
		t.Fatalf("worker = %+v, want outdated 0.0.1", w)
	}
	a.Queue.Release(item.ID, id)

	if err := a.UpdateVersion(id); err != nil {
		t.Fatal(err)
	}
	resp := claim("0.0.1", "")
	if resp.StatusCode != http.StatusNoContent ||
		resp.Header.Get("X-Mkvauto-Update") != update.Version {
		t.Fatalf("claim: %s update %q, want 204 asking for %s",
			resp.Status, resp.Header.Get("X-Mkvauto-Update"), update.Version)
	}
	if !worker().Updating {
		t.Fatal("worker not shown as updating")
	}

	// A failed update is shown and not asked again.
	resp = claim("0.0.1", "download: 404 Not Found")
	if resp.Header.Get("X-Mkvauto-Update") != "" {
		t.Fatal("asked again after a failed update")
	}
	if w := worker(); w.Updating || w.UpdateError != "download: 404 Not Found" {
		t.Fatalf("worker = %+v, want the update error", w)
	}

	// Asked again, the worker comes back on the new version.
	a.UpdateVersion(id)
	claim("0.0.1", "")
	claim(update.Version, "")
	if w := worker(); w.Outdated || w.Updating || w.UpdateError != "" {
		t.Fatalf("worker = %+v, want up to date", w)
	}
	if err := a.UpdateVersion(LocalID); err == nil {
		t.Error("this machine's encoder accepted a worker update")
	}
}

func TestAnUpdatingWorkerShowsItsStepUntilItClaimsAgain(t *testing.T) {
	a, srv, item := clusterApp(t)
	id, token := joinRaw(t, a, srv)
	a.Queue.Release(item.ID, id)
	post := func(path, body string) int {
		req, _ := http.NewRequest("POST", srv.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	card := func() Info {
		for _, w := range a.Workers() {
			if w.ID == id {
				return w
			}
		}
		t.Fatalf("no worker %s", id)
		return Info{}
	}
	if err := a.UpdateVersion(id); err != nil {
		t.Fatal(err)
	}
	if w := card(); !w.Updating || w.UpdateProgress != nil {
		t.Fatalf("card %+v; want updating with no step yet (waiting for its job)", w)
	}

	if code := post("/worker/update", `{"stage":"downloading","done":512,"total":2048}`); code != 204 {
		t.Fatalf("progress answered %d", code)
	}
	w := card()
	if w.UpdateProgress == nil || w.UpdateProgress.Stage != update.Downloading ||
		w.UpdateProgress.Done != 512 || w.UpdateProgress.Total != 2048 {
		t.Fatalf("card %+v; want the download at 512 of 2048", w.UpdateProgress)
	}
	if code := post("/worker/update", `{"stage":"rm -rf"}`); code != 400 {
		t.Errorf("an unknown step answered %d, want 400", code)
	}
	if card().UpdateProgress.Stage != update.Downloading {
		t.Error("a refused report changed the step")
	}

	// The restarted worker claims again: the step is gone.
	req, _ := http.NewRequest("POST", srv.URL+"/worker/claim", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Mkvauto-Version", update.Version)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if w := card(); w.Updating || w.UpdateProgress != nil {
		t.Fatalf("card %+v; want the update over and no step", w)
	}
}

func TestWorkerStatsShowOnItsCard(t *testing.T) {
	a, srv, _ := clusterApp(t)
	id, token := joinRaw(t, a, srv)
	claim := func(stats string) {
		req, _ := http.NewRequest("POST", srv.URL+"/worker/claim", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Mkvauto-Stats", stats)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	statsOf := func() *sysstats.Stats {
		for _, w := range a.Workers() {
			if w.ID == id {
				return w.Stats
			}
		}
		t.Fatalf("no worker %s", id)
		return nil
	}

	claim(`{"cpu":42,"cores":8,"mem_used":3,"mem_total":16}`)
	if s := statsOf(); s == nil || s.CPU != 42 || s.Cores != 8 || s.MemTotal != 16 {
		t.Fatalf("stats = %+v, want the reported ones", s)
	}
	// Unreadable stats keep the last good ones.
	claim(`not json`)
	if s := statsOf(); s == nil || s.CPU != 42 {
		t.Fatalf("stats after a bad header = %+v, want the last good ones", s)
	}
	// An offline worker shows none.
	a.reg.update(id, func(w *Worker) { w.LastSeen = time.Time{} })
	if s := statsOf(); s != nil {
		t.Fatalf("offline worker stats = %+v, want none", s)
	}
}
