package app

import (
	"github.com/mmzim/mkvauto/internal/config"
	"testing"
)

func TestCancelMovieTask(t *testing.T) {
	a := &App{settings: config.NewStore(&config.Config{}), emit: func(string, interface{}) {}}
	canceled := false
	running := &MovieTask{ID: "a", Kind: taskSend, Running: true,
		cancel: func() { canceled = true }}
	a.archiveTasks.tasks = []*MovieTask{running, {ID: "b", Kind: taskSend}}

	if err := a.CancelMovieTask("b"); err != nil {
		t.Fatal(err)
	}
	if len(a.archiveTasks.tasks) != 1 {
		t.Fatalf("waiting task kept: %+v", a.archiveTasks.tasks)
	}
	if err := a.CancelMovieTask("a"); err != nil {
		t.Fatal(err)
	}
	if !canceled || !running.canceled || len(a.archiveTasks.tasks) != 1 {
		t.Fatalf("running task not canceled: %+v", running)
	}
	if err := a.CancelMovieTask("zzz"); err == nil {
		t.Fatal("unknown movie: want an error")
	}
}
