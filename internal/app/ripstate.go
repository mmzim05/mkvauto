package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/mmzim/mkvauto/internal/detach"
	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/logs"
	"github.com/mmzim/mkvauto/internal/makemkv"
)

// A rip runs makemkvcon in a session of its own (makemkv.Client.RipTitle,
// internal/detach), like an encode, so an update restart does not wait for
// it: the job registry keeps one record per drive with the job and what the
// next session needs to carry on (ripState), and adoptRips follows each
// record at start. Quitting the app still kills the rip.

// ripKind is the job registry kind of a rip; its ref is the drive's name.
const ripKind = "rip"

// ripState is what the next session needs to carry on a rip: the disc, the
// titles and which one is ripping, where they go, and the movie they are
// named after.
type ripState struct {
	Device     string
	DiscName   string
	DiscType   disk.DiscType
	Titles     []makemkv.Title
	Index      int
	RawFolder  string
	Staging    string
	Overwrite  bool
	PresetFile string
	Ripped     int
	// Placed is the library folder the disc's first title was filed in
	// ("" before that); the encodes are queued from it once the disc is done.
	Placed string
	// The movie the disc was identified as (movieMatch).
	Folder, MovieTitle string
	TMDBID             int
}

// ripRef is a drive's name in the job registry: sr0 for /dev/sr0.
func ripRef(device string) string { return filepath.Base(device) }

// ripFiles are where makemkvcon's output and exit code of the drive's rip
// are kept.
func ripFiles(device string) (log, exit string, err error) {
	dir, err := stateDir()
	if err != nil {
		return "", "", err
	}
	base := filepath.Join(dir, "rip-"+ripRef(device))
	return base + ".log", base + ".exit", nil
}

// runningTitle is the title being ripped, with its job and the state that
// was recorded for it; saveRips adds the movie's latest identity.
type runningTitle struct {
	mu    sync.Mutex
	job   *detach.Job
	state ripState
}

func (t *runningTitle) set(job *detach.Job, state ripState) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.job, t.state = job, state
}

func (t *runningTitle) get() (*detach.Job, ripState, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.job, t.state, t.job != nil
}

func (t *runningTitle) clear() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.job = nil
}

// state is the rip as the next session needs it while title index rips.
func (r *discRip) state(index int) ripState {
	match := r.movie.current()
	return ripState{
		Device: r.disc.Device, DiscName: r.scan.DiscName,
		DiscType: r.disc.DiscType, Titles: r.titles, Index: index,
		RawFolder: r.rawFolder, Staging: r.staging, Overwrite: r.overwrite,
		PresetFile: r.presetFile, Ripped: r.ripped, Placed: r.movie.placedFolder(),
		Folder:     match.folder,
		MovieTitle: match.title, TMDBID: match.tmdbID,
	}
}

// rip rips title index (or follows adopt, its job from an earlier session)
// and returns how makemkvcon ended. While it runs this session only
// follows it, so an update restart may take it over.
func (r *discRip) rip(index int, title makemkv.Title, adopt *detach.Job,
	progressCh chan<- float64, logCh chan<- string) error {
	log, exit, err := ripFiles(r.disc.Device)
	if err != nil {
		return err
	}
	if adopt != nil {
		r.current.set(adopt, r.state(index))
	}
	var hold *os.File
	if adopt == nil {
		// A new makemkvcon keeps the drive's lock for as long as it runs,
		// restart or not.
		if err := r.holdDrive(); err != nil {
			return err
		}
		hold = r.drive.File()
	}
	r.following.Store(true)
	err = r.app.ripper.RipTitle(r.ctx, makemkv.RipRequest{
		Device: r.disc.Device, Title: title.ID, OutputDir: r.staging,
		Log: log, Exit: exit, Job: adopt, Hold: hold,
		Started: func(job *detach.Job) error { return r.record(job, index) },
	}, progressCh, logCh)
	r.following.Store(false)
	if errors.Is(err, makemkv.ErrDetached) {
		return err // the record stays for the next session
	}
	r.current.clear()
	if rmErr := r.app.jobs().Remove(ripKind, ripRef(r.disc.Device)); rmErr != nil {
		r.app.recordLog(logs.Errorf(r.disc.Device, "Could not forget the rip's record: %v", rmErr))
	}
	return err
}

// record saves the job of title index with the rip's state in the job
// registry.
func (r *discRip) record(job *detach.Job, index int) error {
	state := r.state(index)
	r.current.set(job, state)
	return r.save(job, state)
}

func (r *discRip) save(job *detach.Job, state ripState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	job.Kind, job.Ref, job.Data = ripKind, ripRef(state.Device), data
	return r.app.jobs().Save(job)
}

// trackRip lists the rip among the drives' rips until the function it
// returns is called.
func (a *App) trackRip(r *discRip) (untrack func()) {
	a.ripsMu.Lock()
	if a.rips == nil {
		a.rips = map[string]*discRip{}
	}
	a.rips[r.disc.Device] = r
	a.ripsMu.Unlock()
	return func() {
		a.ripsMu.Lock()
		defer a.ripsMu.Unlock()
		if a.rips[r.disc.Device] == r {
			delete(a.rips, r.disc.Device)
		}
	}
}

// ripOnlyFollowed reports that the drive's work is only a makemkvcon
// running in a session of its own, with the movie settled: a restart
// loses nothing of it. A scan, a question to the user or work after the
// rip is not.
func (a *App) ripOnlyFollowed(device string) bool {
	a.ripsMu.Lock()
	rip := a.rips[device]
	a.ripsMu.Unlock()
	// following is set after movie is, so reading movie is safe.
	return rip != nil && rip.following.Load() && rip.movie.isSettled()
}

// saveRips records each running rip again with the movie it is named
// after by now, for the next session. The restart calls it first.
func (a *App) saveRips() {
	a.ripsMu.Lock()
	rips := make([]*discRip, 0, len(a.rips))
	for _, rip := range a.rips {
		rips = append(rips, rip)
	}
	a.ripsMu.Unlock()
	for _, rip := range rips {
		job, state, ok := rip.current.get()
		if !ok {
			continue
		}
		match := rip.movie.current()
		state.Folder, state.MovieTitle, state.TMDBID = match.folder, match.title, match.tmdbID
		if err := rip.save(job, state); err != nil {
			a.recordLog(logs.Errorf(state.Device, "Could not record the rip for the next session: %v", err))
		}
	}
}

// adoptRips follows the rips the last session left running, before the
// drives are watched: each drive is marked busy, so the detector does not
// scan the disc that is ripping.
func (a *App) adoptRips(ctx context.Context, logCh chan<- logs.Entry) {
	records, err := a.jobs().List(ripKind)
	if err != nil {
		a.recordLog(logs.Errorf("", "Could not read the rips the last session left: %v", err))
		return
	}
	for _, record := range records {
		a.adoptRip(ctx, record, logCh)
	}
}

// adoptRip carries on the rip a record describes, if its makemkvcon still
// runs or left an exit code.
func (a *App) adoptRip(ctx context.Context, record *detach.Job, logCh chan<- logs.Entry) {
	var state ripState
	err := json.Unmarshal(record.Data, &state)
	if err == nil && (state.Index < 0 || state.Index >= len(state.Titles)) {
		err = errors.New("no such title")
	}
	if err != nil {
		a.dropRip(record, fmt.Sprintf("its record cannot be read: %v", err))
		return
	}
	if !record.Alive() && !fileExists(record.Exit) {
		a.dropRip(record, fmt.Sprintf("makemkvcon ended with the session; what it "+
			"read is in %s", state.Staging))
		return
	}
	a.activeDrivesMu.Lock()
	a.activeDrives[state.Device] = true
	a.activeDrivesMu.Unlock()
	rip := a.resumedRip(ctx, state, logCh)
	go func() {
		defer func() {
			a.activeDrivesMu.Lock()
			delete(a.activeDrives, state.Device)
			a.activeDrivesMu.Unlock()
		}()
		rip.resume(state.Index, record)
	}()
}

// dropRip forgets a record that cannot be followed and says why.
func (a *App) dropRip(record *detach.Job, why string) {
	device := "/dev/" + record.Ref
	a.recordLog(logs.Warnf(device, "The rip the last session left cannot be followed: %s", why))
	if err := a.jobs().Remove(ripKind, record.Ref); err != nil {
		a.recordLog(logs.Errorf(device, "Could not forget the rip's record: %v", err))
	}
	for _, path := range []string{record.Log, record.Exit} {
		os.Remove(path)
	}
}

// resumedRip is the disc's rip as the record left it, with its movie
// settled on what the last session knew.
func (a *App) resumedRip(ctx context.Context, state ripState, logCh chan<- logs.Entry) *discRip {
	rip := &discRip{
		app: a, cfg: a.cfg(), logCh: logCh, parent: ctx,
		disc: disk.DetectedDisc{Device: state.Device, DiscType: state.DiscType,
			Name: disk.SanitizeFilename(state.DiscName)},
		scan:   &makemkv.ScanResult{DiscName: state.DiscName},
		titles: state.Titles, rawFolder: state.RawFolder,
		staging: state.Staging, overwrite: state.Overwrite,
		presetFile: state.PresetFile, ripped: state.Ripped,
	}
	rip.ctx, rip.cancelRip = context.WithCancel(ctx)
	rip.movie = a.startDriveRip(state.Device, func() {})
	rip.movie.lookupDone(movieMatch{title: state.MovieTitle,
		folder: state.Folder, tmdbID: state.TMDBID})
	if state.Placed != "" {
		rip.movie.setPlaced(state.Placed)
	}
	return rip
}

// resume carries on a rip an earlier session started: it follows the job
// of title index, then rips the titles after it.
func (r *discRip) resume(index int, job *detach.Job) {
	defer r.stop()
	defer r.app.trackRip(r)()
	go r.watchCancel()
	r.app.emit("disc:detected", map[string]interface{}{"driveID": r.disc.Device})
	r.emit("scan:complete", map[string]interface{}{
		"discName": r.scan.DiscName, "discType": r.disc.DiscType.String()})
	r.log("Following the rip of %s that the last session left running", r.scan.DiscName)
	defer r.endMovie()
	defer r.releaseDrive()
	r.ripAndFinish(index, job)
}
