package app

import (
	"github.com/mmzim/mkvauto/internal/logs"
)

// encodeStep shows the step the tuned encode is at on the movie's card,
// with its own progress.
func (a *App) encodeStep(id, text string, done float64) {
	if a.queue.SetAnalysisStep(id, text, done*100) {
		a.recordLog(logs.Infof("encode:"+id, "%s", text))
	}
	a.emit("queue:update", map[string]interface{}{})
}
