package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/library"
	"github.com/mmzim/mkvauto/internal/logs"
	"github.com/mmzim/mkvauto/internal/proc"
	"github.com/mmzim/mkvauto/internal/profile"
	"github.com/mmzim/mkvauto/internal/tasks"
)

// After a movie is encoded: its raw rip is deleted once the encode checks
// out (archive.delete_raw, or the Clean raw button), and the movie is
// moved to the network storage (archive.auto_send, or the Send button).
// These jobs run one at a time, in the order they were asked for, so only
// one upload ever runs.

// Kinds of movie task.
const (
	taskClips  = "clips"  // after a rip: keep test clips of the raw
	taskReport = "report" // after an encode: compare it with the raw (ReportFile)
	taskFinish = "finish" // after an encode: delete_raw, then auto_send
	taskClean  = "clean"  // check the encode, then delete the raw rip
	taskSend   = "send"   // move the movie to the network storage
)

// sendSpareSpace is kept free on the network storage beyond what a movie
// needs, so a send never fills it up.
const sendSpareSpace = 1 << 30 // 1 GiB

// SendMovie queues a Done movie to be moved to the network storage.
func (a *App) SendMovie(id string) error {
	if a.cfg().Target.Dir == "" {
		return errors.New("set the target drive first")
	}
	movie, err := a.lib().Get(id)
	if err != nil {
		return err
	}
	if movie.EncodedPath == "" {
		return fmt.Errorf("%s has no encode to send", id)
	}
	a.tasks.Add(id, taskSend)
	return nil
}

// CancelMovieTask cancels a movie's waiting or running task (a send, a raw
// clean, a report). A running upload is killed; its partly copied files
// stay on the target drive as `.part` files, which the next send continues.
func (a *App) CancelMovieTask(id string) error {
	return a.tasks.Cancel(id)
}

// CleanRaw queues deleting a Done movie's raw rip, after its encode is
// checked.
func (a *App) CleanRaw(id string) error {
	movie, err := a.lib().Get(id)
	if err != nil {
		return err
	}
	if movie.Path == "" {
		return fmt.Errorf("%s has no raw rip", id)
	}
	if movie.EncodedPath == "" && movie.ArchivedTo == "" {
		return fmt.Errorf("%s is not encoded yet", id)
	}
	a.tasks.Add(id, taskClean)
	return nil
}

// encodeFinished runs after an encode was put in place, here or by a
// worker: it queues the after-encode job when one is set.
func (a *App) encodeFinished(itemID string) {
	a.emit("rips:update", map[string]interface{}{})
	finish := a.cfg().Target.DeleteRaw ||
		a.cfg().Target.AutoSend && a.cfg().Target.Dir != ""
	for _, item := range a.queue.GetAll() {
		if item.ID != itemID {
			continue
		}
		if item.Extra {
			a.extraFinished(item, finish)
		} else if movie, ok := a.movieOfSource(item.SourcePath); ok {
			a.recordSizeError(item, movie)
			// The report runs first: it needs the raw and the encode here.
			a.tasks.Add(movie.ID, taskReport)
			// Sending takes the extras along, so it waits for their encodes.
			if finish && !a.queue.ExtrasPending(movie.ID) {
				a.tasks.Add(movie.ID, taskFinish)
			}
		}
	}
}

// recordSizeError keeps how far the size the selector predicted was from the
// size of the encode, per film category, so the next prediction is corrected.
func (a *App) recordSizeError(item *encode.QueueItem, movie library.Movie) {
	if item.Settings == nil || item.Settings.SizeEstimate <= 0 || movie.EncodedPath == "" {
		return
	}
	info, err := os.Stat(movie.EncodedPath)
	if err != nil {
		return
	}
	if err := profile.RecordSize(item.Settings.Class, item.Settings.SizeEstimate, info.Size()); err != nil {
		a.recordLog(logs.Errorf("", "Could not keep the size prediction error: %v", err))
		return
	}
	a.recordLog(logs.Infof("", "%s: predicted %.2f GB, encoded %.2f GB (%+.1f%%)", movie.ID,
		float64(item.Settings.PredictedBytes)/1e9, float64(info.Size())/1e9,
		100*(float64(info.Size())/float64(item.Settings.PredictedBytes)-1)))
}

// extraFinished is encodeFinished for an extra: the last one of a movie
// whose film is encoded already starts the finish the film's own encode
// held back. An extra encoded before its film leaves it to the film.
func (a *App) extraFinished(item *encode.QueueItem, finish bool) {
	if !finish || a.queue.ExtrasPending(item.Movie) {
		return
	}
	if movie, err := a.lib().Get(item.Movie); err == nil && movie.EncodedPath != "" {
		a.tasks.Add(movie.ID, taskFinish)
	}
}

// movieOfSource finds the library movie whose raw rip is source.
func (a *App) movieOfSource(source string) (library.Movie, bool) {
	movies, err := a.lib().Movies()
	if err != nil {
		return library.Movie{}, false
	}
	for _, movie := range movies {
		if movie.Path == source {
			return movie, true
		}
	}
	return library.Movie{}, false
}

// runMovieTask does one task; the runner (internal/tasks) calls it.
func (a *App) runMovieTask(ctx context.Context, task *tasks.Task) error {
	switch task.Kind {
	case taskClips:
		movie, err := a.lib().Get(task.ID)
		if err != nil {
			return err
		}
		a.saveClips(ctx, task, movie)
		return nil
	case taskReport:
		return a.writeReport(ctx, task)
	case taskFinish:
		if a.cfg().Target.DeleteRaw {
			if err := a.cleanRaw(ctx, task); err != nil {
				return fmt.Errorf("raw rip kept, movie not sent: %w", err)
			}
		}
		if a.cfg().Target.AutoSend && a.cfg().Target.Dir != "" {
			return a.send(ctx, task)
		}
		return nil
	case taskClean:
		return a.cleanRaw(ctx, task)
	case taskSend:
		return a.send(ctx, task)
	default:
		return fmt.Errorf("unknown task %q", task.Kind)
	}
}

// cleanRaw checks the movie's encode against its raw rip, then deletes the
// raw rip. A movie already sent is checked on the network storage.
func (a *App) cleanRaw(ctx context.Context, task *tasks.Task) error {
	movie, err := a.lib().Get(task.ID)
	if err != nil {
		return err
	}
	if movie.Path == "" {
		return nil // already gone
	}
	if movie.Recovery != nil {
		a.recordLog(logs.Errorf("", "Kept the raw rip of %s: it was recovered from a damaged disc and cannot be ripped again", movie.ID))
		return nil
	}
	encoded := movie.EncodedPath
	if encoded == "" && movie.ArchivedTo != "" {
		target, err := a.target()
		if err != nil {
			return err
		}
		sent, err := target.Get(filepath.Base(movie.ArchivedTo))
		if err != nil {
			return fmt.Errorf("read the sent copy: %w", err)
		}
		encoded = sent.Path
	}
	if encoded == "" {
		return errors.New("no encode to check the raw rip against")
	}
	if a.queue.IsEncoding(movie.Path) {
		return errors.New("it is encoding again")
	}
	err = encode.VerifyEncode(ctx, movie.Path, encoded,
		func(step string, progress float64) { task.SetStep(step, progress) })
	if err != nil {
		return fmt.Errorf("the encode did not check out: %w", err)
	}
	// Keep test clips of the raw for tuning the profile selector (already
	// done when the film was queued); a failure to cut them never keeps the
	// raw rip.
	a.saveClips(ctx, task, movie)
	removed, err := a.lib().RemoveRaw(movie.ID)
	if err != nil {
		return err
	}
	a.queue.RemoveFinished(movie.Path)
	a.recordLog(logs.Infof("", "Deleted the raw rip of %s (encode checked)", movie.ID))
	if removed {
		a.recordLog(logs.Infof("", "%s is now only on the target drive", movie.ID))
	}
	return nil
}

// saveClips cuts the film's test clips from its raw rip into the clips
// folder (profile.ClipsDir) unless they are there already; failing is only
// logged.
func (a *App) saveClips(ctx context.Context, task *tasks.Task, movie library.Movie) {
	if movie.Path == "" {
		return
	}
	task.SetStep("Saving test clips", 0)
	saved, err := profile.SaveClips(ctx, movie.Path, profile.ClipsPath(movie.ID),
		a.categoryOf(movie.Path), func(done float64) { task.SetStep("Saving test clips", 100*done) })
	switch {
	case err != nil:
		a.recordLog(logs.Infof("", "Test clips of %s not saved: %v", movie.ID, err))
	case saved:
		a.recordLog(logs.Infof("", "Saved test clips of %s in %s", movie.ID, profile.ClipsDir()))
	}
	a.emit("rips:update", map[string]interface{}{})
}

// categoryOf is the class the profile selector gave the movie with this
// raw file ("HD, animation, heavy grain"), "" when it has none yet.
func (a *App) categoryOf(source string) string {
	for _, item := range a.queue.GetAll() {
		if item.SourcePath == source && item.Settings != nil {
			return item.Settings.Class
		}
	}
	return ""
}

// sendDestination is the target drive folder the movie called id goes to:
// the folder of the same film when one is there (library.MatchFolder),
// else id. Sending over a film already there needs the user's yes, unless
// archive.overwrite is set; no answer keeps it and the send fails.
func (a *App) sendDestination(ctx context.Context, id string) (string, error) {
	movies, err := a.GetArchive()
	if err != nil {
		return "", fmt.Errorf("read the target drive: %w", err)
	}
	folders := make([]string, len(movies))
	for i, movie := range movies {
		folders[i] = movie.ID
	}
	existing := library.MatchFolder(id, folders)
	if existing == "" {
		return id, nil
	}
	if a.cfg().Target.Overwrite {
		return existing, nil
	}
	overwrite, answered := askUser(ctx, a, "target", "send:exists",
		map[string]interface{}{
			"driveID":  "target",
			"movie":    id,
			"existing": existing,
		}, a.sendOverwriteCh)
	if !answered || !overwrite {
		return "", fmt.Errorf("%s is already on the target drive (%s): kept, nothing sent",
			id, existing)
	}
	return existing, nil
}

// AnswerSendExists answers a "send:exists" question.
func (a *App) AnswerSendExists(overwrite bool) {
	select {
	case a.sendOverwriteCh <- overwrite:
	default:
	}
}

// send moves the movie to the network storage.
func (a *App) send(ctx context.Context, task *tasks.Task) error {
	target, err := a.target()
	if err != nil {
		return err
	}
	movie, err := a.lib().Get(task.ID)
	if err != nil {
		return err
	}
	if movie.EncodedPath == "" {
		return nil // already sent
	}
	if a.queue.ExtrasPending(movie.ID) {
		return fmt.Errorf("the extras of %s are still to be encoded; send it "+
			"when they are done", movie.ID)
	}
	// An upload an earlier session started is followed, not asked again.
	if plan, ok := a.savedUpload(movie.ID); ok {
		task.SetUploading()
		removed, err := a.uploadRemounting(ctx, task, plan)
		if err != nil {
			return fmt.Errorf("send to the target drive: %w", err)
		}
		return a.sent(movie, removed, plan.Dest)
	}
	dest, err := a.sendDestination(ctx, movie.ID)
	if err != nil {
		return err
	}
	task.SetUploading()
	task.SetStep("Checking space", 0)
	size, err := a.lib().SendSize(movie.ID)
	if err != nil {
		return err
	}
	root, err := a.targetRoot()
	if err != nil {
		return err
	}
	stat := statDisk(root, networkStatTimeout)
	if !stat.ok {
		return fmt.Errorf("cannot reach %s", a.cfg().Target.Dir)
	}
	if need := uint64(size) + sendSpareSpace; stat.free < need {
		return fmt.Errorf("not enough space on %s: %s needs %.1f GB, %.1f GB free",
			a.cfg().Target.Dir, movie.ID, float64(need)/1e9, float64(stat.free)/1e9)
	}
	plan, err := a.lib().SendPlan(movie.ID, target, dest)
	if err != nil {
		return err
	}
	removed, err := a.uploadRemounting(ctx, task, plan)
	if err != nil {
		return fmt.Errorf("send to the target drive: %w", err)
	}
	return a.sent(movie, removed, plan.Dest)
}

// sent records a finished send of movie into the target drive folder dest.
func (a *App) sent(movie library.Movie, removed bool, dest string) error {
	if removed {
		a.queue.RemoveFinished(movie.Path)
	}
	a.recordLog(logs.Infof("", "Sent %s to %s as %s", movie.ID, a.cfg().Target.Dir, filepath.Base(dest)))
	a.emit("archive:changed", map[string]interface{}{})
	return nil
}

// writeReport compares the movie's encode with its raw rip and saves the
// report in the movie's folder (profile.ReportFile), where the card's log
// shows it.
func (a *App) writeReport(ctx context.Context, task *tasks.Task) error {
	movie, err := a.lib().Get(task.ID)
	if err != nil {
		return err
	}
	if movie.Path == "" || movie.EncodedPath == "" {
		return nil // nothing to compare
	}
	var settings *profile.Settings
	for _, item := range a.queue.GetAll() {
		if item.SourcePath == movie.Path && item.Settings != nil {
			settings = item.Settings
		}
	}
	dir := a.lib().Dir(task.ID)
	report, quality, err := profile.Report(proc.WithLimits(ctx, a.cfg().HandBrake.Limits()),
		movie.Path, movie.EncodedPath, dir, settings, func(done float64) {
			task.SetStep("Comparing the encode with the raw", done*100)
		})
	if err != nil {
		return fmt.Errorf("encode report: %w", err)
	}
	if err := profile.SaveQuality(dir, quality); err != nil {
		return fmt.Errorf("encode report: %w", err)
	}
	path := filepath.Join(dir, profile.ReportFile)
	if err := os.WriteFile(path, []byte(report), 0o644); err != nil {
		return fmt.Errorf("encode report: %w", err)
	}
	a.emit("rips:update", map[string]interface{}{})
	a.recordLog(logs.Infof("", "Encode report saved: %s", path))
	return nil
}
