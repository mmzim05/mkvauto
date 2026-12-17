package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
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
