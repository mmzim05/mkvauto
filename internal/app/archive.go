package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/library"
	"github.com/mmzim/mkvauto/internal/model"
	"github.com/mmzim/mkvauto/internal/network"
	"github.com/mmzim/mkvauto/internal/proc"
	"github.com/mmzim/mkvauto/internal/profile"
	"github.com/mmzim/mkvauto/internal/tmdb"
)

// After a movie is encoded: its raw rip is deleted once the encode checks
// out (archive.delete_raw, or the Clean raw button), and the movie is
// moved to the network storage (archive.auto_send, or the Send button).
// These jobs run one at a time, in the order they were asked for, so only
// one upload ever runs.

// Kinds of movie task.
const (
	taskReport = "report" // after an encode: compare it with the raw (ReportFile)
	taskFinish = "finish" // after an encode: delete_raw, then auto_send
	taskClean  = "clean"  // check the encode, then delete the raw rip
	taskSend   = "send"   // move the movie to the network storage
)

// sendSpareSpace is kept free on the network storage beyond what a movie
// needs, so a send never fills it up.
const sendSpareSpace = 1 << 30 // 1 GiB

// MovieTask is a job on one library movie, shown on its card.
type MovieTask struct {
	ID       string  `json:"id"` // library movie id (folder name)
	Kind     string  `json:"kind"`
	Step     string  `json:"step"`
	Progress float64 `json:"progress"`
	Running  bool    `json:"running"`
	// Uploading is set once the task copies the movie to the target drive
	// (a send, or a finish with auto_send).
	Uploading bool `json:"uploading"`
	// detached: the copying runs in the upload process (upload.go), which
	// a restart leaves running.
	detached bool
	// cancel ends the running task's context; canceled records that the
	// user asked for it, so the end is not reported as a failure.
	cancel   context.CancelFunc
	canceled bool
}

// archiveRunner holds the movie tasks; the first one runs.
type archiveRunner struct {
	mu    sync.Mutex
	tasks []*MovieTask
	wake  chan struct{}
	// path is where the tasks are saved, so a restart keeps them.
	path string
	// emitted is when progress was last sent to the page.
	emitted time.Time
}

// ArchiveStatus is what the network storage card shows.
type ArchiveStatus struct {
	config.ArchiveConfig
	Online bool        `json:"online"`
	Error  string      `json:"error,omitempty"`
	Total  uint64      `json:"total"`
	Free   uint64      `json:"free"`
	Tasks  []MovieTask `json:"tasks"`
}

// archiveRoot is the local path of the target drive folder; a network
// address is mounted first (GVFS, network.Resolve).
func (a *App) archiveRoot() (string, error) {
	dir := a.cfg().Archive.Dir
	if dir == "" {
		return "", errors.New("no target drive is set")
	}
	if network.IsRemote(dir) {
		return network.Resolve(dir)
	}
	return dir, nil
}

func (a *App) archive() (*library.Archive, error) {
	root, err := a.archiveRoot()
	if err != nil {
		return nil, err
	}
	var times library.ModTimes
	if dir := a.cfg().Archive.Dir; network.IsRemote(dir) {
		times = func() (map[string]time.Time, error) { return network.ModTimes(dir) }
	}
	return library.NewArchive(root, a.archiveIndex, times), nil
}

// GetArchiveStatus reports the network storage settings, its space and the
// movie tasks.
func (a *App) GetArchiveStatus() ArchiveStatus {
	status := ArchiveStatus{ArchiveConfig: a.cfg().Archive, Tasks: a.movieTasks()}
	if status.Dir == "" {
		return status
	}
	root, err := a.archiveRoot()
	if err != nil {
		status.Error = err.Error()
		return status
	}
	stat := a.targetSpace(root)
	if !stat.ok {
		status.Error = "cannot reach " + status.Dir
		return status
	}
	status.Online, status.Total, status.Free = true, stat.total, stat.free
	return status
}

// targetSpaceAge is how long a target drive's space answer is reused: a
// network folder answers slowly, and the page asks often.
const targetSpaceAge = 30 * time.Second

// targetSpace is the space of the target drive folder root, asked at most
// every targetSpaceAge.
func (a *App) targetSpace(root string) diskStat {
	cache := &a.targetSpaceCache
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.root == root && cache.stat.ok && time.Since(cache.at) < targetSpaceAge {
		return cache.stat
	}
	cache.root, cache.at = root, time.Now()
	cache.stat = statDisk(root, networkStatTimeout)
	return cache.stat
}

// UpdateArchive saves the network storage settings.
func (a *App) UpdateArchive(settings config.ArchiveConfig) error {
	settings.Dir = strings.TrimSpace(settings.Dir)
	// A new folder on a local drive is made, one level only: a missing
	// parent may be a drive that is not plugged in.
	if settings.Dir != "" && !network.IsRemote(settings.Dir) {
		err := os.Mkdir(settings.Dir, 0755)
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("create %s: %w", settings.Dir, err)
		}
	}
	if err := config.WriteArchive(a.configPath, settings); err != nil {
		return err
	}
	a.UpdateConfig(func(c *config.Config) { c.Archive = settings })
	a.emitArchive()
	return nil
}

// SetTargetFolder sets the target drive folder, keeping the other
// settings.
func (a *App) SetTargetFolder(dir string) error {
	settings := a.cfg().Archive
	settings.Dir = dir
	return a.UpdateArchive(settings)
}

// SetAutoSend turns sending each movie to the target drive once it is
// encoded on or off.
func (a *App) SetAutoSend(on bool) error {
	settings := a.cfg().Archive
	settings.AutoSend = on
	return a.UpdateArchive(settings)
}

// SetOverwriteTarget turns sending over the same film already on the
// target drive without asking on or off.
func (a *App) SetOverwriteTarget(on bool) error {
	settings := a.cfg().Archive
	settings.Overwrite = on
	return a.UpdateArchive(settings)
}

// SetDeleteRaw turns deleting each raw rip once its encode checks out on
// or off. It works with or without a target drive.
func (a *App) SetDeleteRaw(on bool) error {
	settings := a.cfg().Archive
	settings.DeleteRaw = on
	return a.UpdateArchive(settings)
}

// GetArchive lists the movies on the network storage.
func (a *App) GetArchive() ([]library.ArchiveMovie, error) {
	archive, err := a.archive()
	if err != nil {
		return nil, err
	}
	movies, err := archive.Movies()
	if err == nil {
		a.fillArchiveArtwork(movies)
	}
	return movies, err
}

// GetArchive also starts fetching artwork for movies that have none.
// archiveArt keeps that to one run at a time and each folder to one try
// per session, so a title TMDB does not know is not looked up again.
type archiveArt struct {
	mu      sync.Mutex
	running bool
	tried   map[string]bool
}

// folderTitle reads "Title (Year)" from a movie folder name; a folder
// with " [tmdbid-N]" or other text after the year still reads. Folder
// names stand in ":" with "_", as in "Avengers_ Infinity War (2018)".
var folderTitle = regexp.MustCompile(`^(.+?)\s*\((\d{4})\)`)

// fillArchiveArtwork saves TMDB artwork (cover, backdrop, logo) into each
// target drive movie folder that has none, found by the folder's title and
// year. Folders are never renamed: that stays the user's choice (Edit).
func (a *App) fillArchiveArtwork(movies []library.ArchiveMovie) {
	client := a.tmdbClient
	if client == nil {
		return
	}
	art := &a.archiveArt
	art.mu.Lock()
	if art.running {
		art.mu.Unlock()
		return
	}
	if art.tried == nil {
		art.tried = map[string]bool{}
	}
	var todo []string
	for _, movie := range movies {
		if movie.Artwork == "" && !art.tried[movie.ID] {
			art.tried[movie.ID] = true
			todo = append(todo, movie.ID)
		}
	}
	if len(todo) == 0 {
		art.mu.Unlock()
		return
	}
	art.running = true
	art.mu.Unlock()

	go func() {
		defer func() {
			art.mu.Lock()
			art.running = false
			art.mu.Unlock()
		}()
		archive, err := a.archive()
		if err != nil {
			return
		}
		saved := 0
		for _, id := range todo {
			if err := a.archiveArtwork(client, archive, id); err != nil {
				a.recordLog(fmt.Sprintf("No artwork for %s: %v", id, err))
				continue
			}
			saved++
		}
		a.recordLog(fmt.Sprintf("Artwork saved for %d of %d target drive movies that had none",
			saved, len(todo)))
		if saved > 0 {
			a.emit("archive:changed", map[string]interface{}{})
		}
	}()
}

// archiveArtwork finds the movie folder id on TMDB by its title and year
// and saves its top voted artwork there.
func (a *App) archiveArtwork(client *tmdb.Client, archive *library.Archive, id string) error {
	match := folderTitle.FindStringSubmatch(id)
	title, year := id, ""
	if match != nil {
		title, year = match[1], match[2]
	}
	title = strings.TrimSpace(strings.ReplaceAll(title, "_", ":"))
	results, err := client.SearchTitle(title, year)
	if err != nil {
		return err
	}
	if len(results) == 0 {
		return fmt.Errorf("TMDB knows no %q (%s)", title, year)
	}
	info, cover, backdrop, err := a.resolveArtwork(client, results[0].ID, model.ArtworkChoice{})
	if err != nil {
		return err
	}
	_, err = client.DownloadArtwork(info, archive.Dir(id), cover, backdrop)
	return err
}

// SetArchiveMovie names a movie on the network storage after a TMDB movie
// and saves its artwork, as SetRipMovie does for the library.
func (a *App) SetArchiveMovie(id string, movieID int,
	choice model.ArtworkChoice) error {
	client := a.tmdbClient
	if client == nil {
		return fmt.Errorf("TMDB is not enabled")
	}
	archive, err := a.archive()
	if err != nil {
		return err
	}
	a.renameMu.Lock()
	defer a.renameMu.Unlock()
	current, err := archive.Get(id)
	if err != nil {
		return err
	}
	info, cover, backdrop, err := a.resolveArtwork(client, movieID, choice)
	if err != nil {
		return err
	}
	meta := current.Info
	meta.MovieTitle = movieTitle(info.Title, info.Year)
	meta.TMDBID = info.ID
	renamed, err := archive.Rename(current.ID,
		library.FolderName(info.Title, info.Year, info.ID), meta)
	if err != nil {
		return err
	}
	if _, err := client.DownloadArtwork(info, archive.Dir(renamed.ID), cover,
		backdrop); err != nil {
		a.recordLog(fmt.Sprintf("Some artwork for %s failed: %v", renamed.ID, err))
	}
	a.emit("archive:changed", map[string]interface{}{})
	return nil
}

// SendMovie queues a Done movie to be moved to the network storage.
func (a *App) SendMovie(id string) error {
	if a.cfg().Archive.Dir == "" {
		return errors.New("set the target drive first")
	}
	movie, err := a.lib().Get(id)
	if err != nil {
		return err
	}
	if movie.EncodedPath == "" {
		return fmt.Errorf("%s has no encode to send", id)
	}
	a.addMovieTask(id, taskSend)
	return nil
}

// CancelMovieTask cancels a movie's waiting or running task (a send, a raw
// clean, a report). A running upload is killed; its partly copied files
// stay on the target drive as `.part` files, which the next send continues.
func (a *App) CancelMovieTask(id string) error {
	r := &a.archiveTasks
	r.mu.Lock()
	found := false
	kept := r.tasks[:0]
	for _, task := range r.tasks {
		switch {
		case task.ID != id:
			kept = append(kept, task)
		case task.Running:
			task.canceled = true
			if task.cancel != nil {
				task.cancel()
			}
			kept = append(kept, task) // runMovieTasks removes it once it ends
			found = true
		default:
			found = true // a waiting task is simply dropped
		}
	}
	r.tasks = kept
	r.save()
	r.mu.Unlock()
	if !found {
		return fmt.Errorf("%s has no task to cancel", id)
	}
	a.emitArchive()
	return nil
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
	a.addMovieTask(id, taskClean)
	return nil
}

// encodeFinished runs after an encode was put in place, here or by a
// worker: it queues the after-encode job when one is set.
func (a *App) encodeFinished(itemID string) {
	a.emit("rips:update", map[string]interface{}{})
	finish := a.cfg().Archive.DeleteRaw ||
		a.cfg().Archive.AutoSend && a.cfg().Archive.Dir != ""
	for _, item := range a.queue.GetAll() {
		if item.ID != itemID {
			continue
		}
		if movie, ok := a.movieOfSource(item.SourcePath); ok {
			// The report runs first: it needs the raw and the encode here.
			a.addMovieTask(movie.ID, taskReport)
			if finish {
				a.addMovieTask(movie.ID, taskFinish)
			}
		}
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

func (a *App) addMovieTask(id, kind string) {
	r := &a.archiveTasks
	r.mu.Lock()
	for _, task := range r.tasks {
		if task.ID == id && task.Kind == kind {
			r.mu.Unlock()
			return
		}
	}
	r.tasks = append(r.tasks, &MovieTask{ID: id, Kind: kind, Step: "Waiting"})
	r.save()
	r.mu.Unlock()
	select {
	case r.wake <- struct{}{}:
	default:
	}
	a.emitArchive()
}

func (a *App) movieTasks() []MovieTask {
	r := &a.archiveTasks
	r.mu.Lock()
	defer r.mu.Unlock()
	tasks := make([]MovieTask, len(r.tasks))
	for i, task := range r.tasks {
		tasks[i] = *task
	}
	return tasks
}

// tasksPending reports whether a movie task waits or runs.
func (a *App) tasksPending() bool {
	r := &a.archiveTasks
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.tasks) > 0
}

// taskWorking reports whether a movie task works inside this process. The
// waiting tasks are saved and an upload runs in a process of its own, so
// neither holds back a restart.
func (a *App) taskWorking() bool {
	r := &a.archiveTasks
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.tasks) > 0 && r.tasks[0].Running && !r.tasks[0].detached
}

func (a *App) emitArchive() {
	a.emit("archive:update", a.GetArchiveStatus())
}

// setTaskStep records how far the running task is; progress reaches the
// page at most twice a second.
func (a *App) setTaskStep(task *MovieTask, step string, progress float64) {
	r := &a.archiveTasks
	r.mu.Lock()
	changed := task.Step != step
	task.Step, task.Progress = step, progress
	due := changed || time.Since(r.emitted) > 500*time.Millisecond
	if due {
		r.emitted = time.Now()
	}
	r.mu.Unlock()
	if due {
		a.emitArchive()
	}
}

// runMovieTasks runs the movie tasks one at a time until ctx ends.
func (a *App) runMovieTasks(ctx context.Context) {
	r := &a.archiveTasks
	for {
		r.mu.Lock()
		var task *MovieTask
		// No task starts while a restart for an update waits.
		if len(r.tasks) > 0 && !a.update.restarting.Load() {
			task = r.tasks[0]
			task.Running = true
		}
		r.mu.Unlock()
		if task == nil {
			select {
			case <-ctx.Done():
				return
			case <-r.wake:
			case <-time.After(taskIdlePoll):
			}
			continue
		}
		a.emitArchive()
		taskCtx, cancel := context.WithCancel(ctx)
		r.mu.Lock()
		task.cancel = cancel
		r.mu.Unlock()
		err := a.runMovieTask(taskCtx, task)
		cancel()
		if ctx.Err() != nil {
			// The session ends: the task stays saved, and the next session
			// runs it again (an upload it follows).
			return
		}
		r.mu.Lock()
		canceled := task.canceled
		r.mu.Unlock()
		if canceled {
			a.recordLog(fmt.Sprintf("%s: %s canceled", task.ID, task.Kind))
		} else if err != nil {
			a.recordLog(fmt.Sprintf("%s: %v", task.ID, err))
			a.notifier.SendError("After encode", fmt.Sprintf("%s: %v", task.ID, err))
		}
		r.mu.Lock()
		r.tasks = r.tasks[1:]
		r.save()
		r.mu.Unlock()
		a.emitArchive()
		a.emit("rips:update", map[string]interface{}{})
		a.emit("queue:update", map[string]interface{}{})
		if ctx.Err() != nil {
			return
		}
	}
}

func (a *App) runMovieTask(ctx context.Context, task *MovieTask) error {
	switch task.Kind {
	case taskReport:
		return a.writeReport(ctx, task)
	case taskFinish:
		if a.cfg().Archive.DeleteRaw {
			if err := a.cleanRaw(ctx, task); err != nil {
				return fmt.Errorf("raw rip kept, movie not sent: %w", err)
			}
		}
		if a.cfg().Archive.AutoSend && a.cfg().Archive.Dir != "" {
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
func (a *App) cleanRaw(ctx context.Context, task *MovieTask) error {
	movie, err := a.lib().Get(task.ID)
	if err != nil {
		return err
	}
	if movie.Path == "" {
		return nil // already gone
	}
	if movie.Recovery != nil {
		a.recordLog(fmt.Sprintf("Kept the raw rip of %s: it was recovered from "+
			"a damaged disc and cannot be ripped again", movie.ID))
		return nil
	}
	encoded := movie.EncodedPath
	if encoded == "" && movie.ArchivedTo != "" {
		archive, err := a.archive()
		if err != nil {
			return err
		}
		sent, err := archive.Get(filepath.Base(movie.ArchivedTo))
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
		func(step string, progress float64) { a.setTaskStep(task, step, progress) })
	if err != nil {
		return fmt.Errorf("the encode did not check out: %w", err)
	}
	// Keep test clips of the raw for tuning the profile selector; a failure
	// to cut them never keeps the raw rip.
	a.setTaskStep(task, "Saving test clips", 0)
	if saved, err := profile.SaveClips(ctx, movie.Path, profile.ClipsPath(movie.ID),
		func(done float64) { a.setTaskStep(task, "Saving test clips", 100*done) }); err != nil {
		a.recordLog(fmt.Sprintf("Test clips of %s not saved: %v", movie.ID, err))
	} else if saved {
		a.recordLog(fmt.Sprintf("Saved test clips of %s in %s", movie.ID, profile.ClipsDir()))
	}
	removed, err := a.lib().RemoveRaw(movie.ID)
	if err != nil {
		return err
	}
	a.queue.RemoveFinished(movie.Path)
	a.recordLog(fmt.Sprintf("Deleted the raw rip of %s (encode checked)", movie.ID))
	if removed {
		a.recordLog(fmt.Sprintf("%s is now only on the target drive", movie.ID))
	}
	return nil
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
	if a.cfg().Archive.Overwrite {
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
func (a *App) send(ctx context.Context, task *MovieTask) error {
	archive, err := a.archive()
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
	// An upload an earlier session started is followed, not asked again.
	if plan, ok := a.savedUpload(movie.ID); ok {
		a.archiveTasks.mu.Lock()
		task.Uploading = true
		a.archiveTasks.mu.Unlock()
		removed, err := a.upload(ctx, task, plan)
		if err != nil {
			return fmt.Errorf("send to the target drive: %w", err)
		}
		return a.sent(movie, removed, plan.Dest)
	}
	dest, err := a.sendDestination(ctx, movie.ID)
	if err != nil {
		return err
	}
	a.archiveTasks.mu.Lock()
	task.Uploading = true
	a.archiveTasks.mu.Unlock()
	a.setTaskStep(task, "Checking space", 0)
	size, err := a.lib().SendSize(movie.ID)
	if err != nil {
		return err
	}
	root, err := a.archiveRoot()
	if err != nil {
		return err
	}
	stat := statDisk(root, networkStatTimeout)
	if !stat.ok {
		return fmt.Errorf("cannot reach %s", a.cfg().Archive.Dir)
	}
	if need := uint64(size) + sendSpareSpace; stat.free < need {
		return fmt.Errorf("not enough space on %s: %s needs %.1f GB, %.1f GB free",
			a.cfg().Archive.Dir, movie.ID, float64(need)/1e9, float64(stat.free)/1e9)
	}
	plan, err := a.lib().SendPlan(movie.ID, archive, dest)
	if err != nil {
		return err
	}
	removed, err := a.upload(ctx, task, plan)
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
	a.recordLog(fmt.Sprintf("Sent %s to %s as %s", movie.ID, a.cfg().Archive.Dir,
		filepath.Base(dest)))
	a.emit("archive:changed", map[string]interface{}{})
	return nil
}

// writeReport compares the movie's encode with its raw rip and saves the
// report in the movie's folder (profile.ReportFile), where the card's log
// shows it.
func (a *App) writeReport(ctx context.Context, task *MovieTask) error {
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
	report, err := profile.Report(proc.WithLimits(ctx, a.cfg().HandBrake.Limits()),
		movie.Path, movie.EncodedPath, settings, func(done float64) {
			a.setTaskStep(task, "Comparing the encode with the raw", done*100)
		})
	if err != nil {
		return fmt.Errorf("encode report: %w", err)
	}
	path := filepath.Join(a.lib().Dir(task.ID), profile.ReportFile)
	if err := os.WriteFile(path, []byte(report), 0o644); err != nil {
		return fmt.Errorf("encode report: %w", err)
	}
	a.recordLog("Encode report saved: " + path)
	return nil
}
