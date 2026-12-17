package worker

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mmzim/mkvauto/internal/proc"
	"github.com/mmzim/mkvauto/internal/wire"
)

func TestSavedTokenWinsOverSpentJoinCode(t *testing.T) {
	joins := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		joins++
		if joins > 1 {
			http.Error(w, "join code is wrong or expired", http.StatusForbidden)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"id": "w1", "token": "secret"})
	}))
	defer srv.Close()
	dir := t.TempDir()
	opts := Options{Server: srv.URL, JoinCode: "CODE", Name: "shire", WorkDir: dir,
		StatePath: filepath.Join(dir, "worker.json")}
	if _, err := New(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	w, err := New(context.Background(), opts)
	if err != nil {
		t.Fatalf("restart with the same code: %v", err)
	}
	if w.state.Token != "secret" || joins != 1 {
		t.Fatalf("token %q after %d joins; want the saved token, one join", w.state.Token, joins)
	}
}

func TestNewServerNeedsJoin(t *testing.T) {
	dir := t.TempDir()
	_, err := New(context.Background(), Options{Server: "http://127.0.0.1:1", Name: "x",
		WorkDir: dir, StatePath: filepath.Join(dir, "worker.json")})
	if err == nil {
		t.Fatal("worker without a token or code started")
	}
}

func TestApplyPauseWithoutEncode(t *testing.T) {
	w := &Worker{}
	if w.applyPause(true) {
		t.Error("reported paused with no encode running")
	}
	if !w.paused {
		t.Error("the pause request was not remembered")
	}
	if w.applyPause(false) || w.paused {
		t.Error("resume not remembered")
	}
}

// A job is adaptive unless the server says foreground, and the server's
// core limit wins over the worker's own.
func TestJobLimits(t *testing.T) {
	w := &Worker{opts: Options{Threads: 4}}
	if got := w.limits(&wire.Job{}); got != (proc.Limits{Cores: 4, Adaptive: true}) {
		t.Errorf("default job = %+v", got)
	}
	if got := w.limits(&wire.Job{Threads: 8, Foreground: true}); got != (proc.Limits{Cores: 8}) {
		t.Errorf("foreground job = %+v", got)
	}
}

// jobServer answers a worker's requests for one job: the source file, and
// records which calls came in.
func jobServer(t *testing.T, sourceStatus int) (*httptest.Server, *[]string) {
	t.Helper()
	calls := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.URL.Path)
		if strings.HasSuffix(r.URL.Path, "/source") {
			if sourceStatus != http.StatusOK {
				http.Error(w, "gone", sourceStatus)
				return
			}
			w.Write([]byte("not a film"))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func jobWorker(t *testing.T, server string) *Worker {
	t.Helper()
	dir := t.TempDir()
	return &Worker{client: http.DefaultClient, state: state{Token: "t"},
		opts: Options{Server: server, Name: "shire", WorkDir: dir,
			StatePath: filepath.Join(dir, "worker.json"),
			HandBrake: "/nonexistent/HandBrakeCLI"}}
}

func TestAnEncodeThatFailsIsReportedNotGivenBack(t *testing.T) {
	srv, calls := jobServer(t, http.StatusOK)
	w := jobWorker(t, srv.URL)
	job := &wire.Job{ID: "j1", Title: "Heat", SourceName: "heat.mkv", SourceSize: 10}
	if err := w.runJob(context.Background(), job); err == nil {
		t.Fatal("an encode with no HandBrake succeeded")
	}
	got := strings.Join(*calls, " ")
	if !strings.Contains(got, "/worker/jobs/j1/fail") ||
		strings.Contains(got, "/release") {
		t.Fatalf("calls %q; want the failure reported and no release", got)
	}
	if _, err := os.Stat(filepath.Join(w.opts.WorkDir, "j1")); !os.IsNotExist(err) {
		t.Errorf("the job's files were left behind: %v", err)
	}
	if w.state.Job != "" {
		t.Errorf("the worker still holds job %q", w.state.Job)
	}
}

func TestAJobTheServerTookBackIsNotReleased(t *testing.T) {
	srv, calls := jobServer(t, http.StatusGone)
	w := jobWorker(t, srv.URL)
	job := &wire.Job{ID: "j2", Title: "Heat", SourceName: "heat.mkv", SourceSize: 10}
	if err := w.runJob(context.Background(), job); !errors.Is(err, errGone) {
		t.Fatalf("err %v; want the server took it back", err)
	}
	for _, call := range *calls {
		if strings.HasSuffix(call, "/release") || strings.HasSuffix(call, "/fail") {
			t.Errorf("call %s after the server took the job back", call)
		}
	}
}
