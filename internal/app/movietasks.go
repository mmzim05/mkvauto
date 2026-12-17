package app

import (
	"fmt"

	"github.com/mmzim/mkvauto/internal/tasks"
)

// newTasks is the runner of the movie tasks, saved in the file at path.
func (a *App) newTasks(path string) *tasks.Runner {
	return tasks.New(path, tasks.Deps{
		Do:      a.runMovieTask,
		Changed: a.emitTarget,
		Finished: func() {
			a.emit("rips:update", map[string]interface{}{})
			a.emit("queue:update", map[string]interface{}{})
		},
		Log: a.recordLog,
		Fail: func(task *tasks.Task, err error) {
			a.notifier.SendError("After encode", fmt.Sprintf("%s: %v", task.ID, err))
		},
		Restarting: func() bool { return a.update.restarting.Load() },
	})
}
