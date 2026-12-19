package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/detach"
	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/library"
	"github.com/mmzim/mkvauto/internal/logs"
	"github.com/mmzim/mkvauto/internal/makemkv"
	"github.com/mmzim/mkvauto/internal/model"
)

// ripOutcome says how ripping one title ended.
type ripOutcome int

const (
	ripDone ripOutcome = iota
	ripFailed
	ripCancelled
	// ripDetached: this session ends and leaves makemkvcon ripping.
	ripDetached
)

// discRip is one disc's trip through a drive: scan, choose the titles,
// identify the movie, rip each title and file it in the library. Each step
// is a method; the fields are what the steps share.
type discRip struct {
	app *App
	// cfg is the config snapshot this disc is processed with.
	cfg    *config.Config
	disc   disk.DetectedDisc
	logCh  chan<- logs.Entry
	parent context.Context
	// ctx ends when the disc is cancelled or the app stops.
	ctx       context.Context
	cancelRip context.CancelFunc
	// cancelled is set by the cancel watcher and read by the steps.
	cancelled atomic.Bool

	scan       *makemkv.ScanResult
	presetFile string
	titles     []makemkv.Title
	rawFolder  string
	movie      *driveRip
	overwrite  bool
	staging    string
	ripped     int
	// keepDisc leaves the disc in the drive after a rip that failed with
	// read errors, so it can be recovered.
	keepDisc bool
	// following is set while makemkvcon rips a title and this session only
	// watches it: an update restart may then take it over (busyNow).
	following atomic.Bool
	// drive is the lock on this disc's drive (disk.LockDrive), held from the
	// scan to the end of the disc's work; nil for a rip an earlier session
	// left running, which holds it itself until it ends.
	drive *disk.DriveLock
	// detached is set once this session leaves makemkvcon ripping: the
	// staging folder is the next session's.
	detached bool
	// current is the title being ripped and the job ripping it, recorded
	// for the next session (ripstate.go).
	current runningTitle
}

// processDisc runs one disc from detection to the end of its rips.
func (a *App) processDisc(ctx context.Context, disc disk.DetectedDisc, logCh chan<- logs.Entry) {
	a.logs.reset(disc.Device) // a drive's log covers its current disc
	rip := &discRip{app: a, cfg: a.cfg(), disc: disc, logCh: logCh, parent: ctx}
	rip.ctx, rip.cancelRip = context.WithCancel(ctx)
	defer rip.stop()
	defer a.trackRip(rip)()
	go rip.watchCancel()
	rip.run()
}

// stop ends the rip's context. A cancelled drive goes back to waiting on
// the page once everything for this disc has stopped.
func (r *discRip) stop() {
	if r.cancelled.Load() {
		r.app.emit("drive:reset", map[string]interface{}{
			"driveID": r.disc.Device, "status": "Cancelled"})
	}
	r.cancelRip()
}

// watchCancel cancels the rip when the user cancels this drive.
func (r *discRip) watchCancel() {
	for {
		select {
		case driveID := <-r.app.cancelRipCh:
			if driveID == r.disc.Device {
				r.cancelled.Store(true)
				r.cancelRip()
				r.app.ejectDisc(r.disc.Device)
				return
			}
			select {
			case r.app.cancelRipCh <- driveID:
			default:
			}
		case <-r.ctx.Done():
			return
		}
	}
}

func (r *discRip) emit(event string, fields map[string]interface{}) {
	fields["driveID"] = r.disc.Device
	r.app.emit(event, fields)
}

func (r *discRip) status(text string) {
	r.emit("status", map[string]interface{}{"status": text})
}

func (r *discRip) fail(text string) {
	r.emit("error", map[string]interface{}{"error": text})
}

func (r *discRip) log(format string, args ...interface{}) {
	r.logCh <- logs.Infof(r.disc.Device, format, args...)
}

// run goes through the steps; any step that ends the disc's work returns
// false.
func (r *discRip) run() {
	r.app.emit("disc:detected", map[string]interface{}{"driveID": r.disc.Device})
	if !r.claimDrive() {
		return
	}
	defer r.releaseDrive()
	if !r.scanDisc() {
		return
	}
	r.choosePreset()
	if !r.chooseTitles() {
		return
	}
	r.rawFolder = r.cfg.RawDir
	if r.rawFolder == "" {
		// The rip stages in a hidden folder inside the library, so
		// finished titles move into their movie folder with a rename.
		r.rawFolder = r.cfg.EncodedDir
	}
	endLookup := r.startLookup()
	defer endLookup()
	if !r.identify() {
		return
	}
	if !r.makeStaging() {
		return
	}
	r.ripAndFinish(0, nil)
}

// ripAndFinish rips the titles from index from on (the first one may be
// a rip an earlier session left running: adopt) and says it is done.
func (r *discRip) ripAndFinish(from int, adopt *detach.Job) {
	defer func() {
		if !r.detached {
			os.Remove(r.staging) // only removes it once it is empty
		}
	}()
	ripped := r.ripTitles(from, adopt)
	if !r.detached {
		// The disc's rip is over (done, failed or cancelled): what it
		// filed goes to the queue now, never while it is still ripping, so
		// a title is on one card at a time.
		r.queueFiled()
	}
	if !ripped {
		return
	}
	if !r.cancelled.Load() && r.ctx.Err() == nil && r.ripped > 0 {
		r.emit("rip:complete", map[string]interface{}{})
		r.app.notifier.SendRipComplete(r.scan.DiscName, len(r.titles),
			r.disc.DiscType.String())
	}
	if !r.keepDisc {
		r.app.ejectDisc(r.disc.Device)
	}
}

// foreignReaders are programs that have a drive open without reading the
// disc: an encode an older version started inherited the handle.
var foreignReaders = map[string]bool{"HandBrakeCLI": true, "sh": true}

// claimDrive takes the drive's lock, or tells the user why the disc is
// left alone: another mkvauto (another HOME, a test instance, the recovery
// tool) has the drive, or another program has it open. It never waits.
func (r *discRip) claimDrive() bool {
	lock, err := disk.LockDrive(r.disc.Device)
	if err != nil {
		r.fail("In use by another mkvauto: " + r.disc.Device +
			" is being read by another copy of the program; it is left alone")
		return false
	}
	for _, holder := range disk.HeldBy(r.disc.Device) {
		if !foreignReaders[holder.Name] {
			lock.Unlock()
			r.fail(fmt.Sprintf("In use by %s (pid %d): %s is left alone until it lets go",
				holder.Name, holder.PID, r.disc.Device))
			return false
		}
	}
	r.drive = lock
	return true
}

// holdDrive makes sure this disc holds its drive's lock before a new rip
// starts: a rip adopted after a restart did not take it, the program
// that ran before holds it until it ends, which takes a moment.
func (r *discRip) holdDrive() error {
	if r.drive != nil {
		return nil
	}
	var err error
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); {
		if r.drive, err = disk.LockDrive(r.disc.Device); err == nil {
			return nil
		}
		select {
		case <-r.ctx.Done():
			return r.ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return fmt.Errorf("the drive %s is not free: %w", r.disc.Device, err)
}

// releaseDrive gives the drive's lock up.
func (r *discRip) releaseDrive() {
	r.drive.Unlock()
	r.drive = nil
}

// queueFiled queues the encodes of what this disc filed: the film, then
// its extras. It works from the library, not from memory, so a rip an
// earlier session started and this one finished queues what both filed;
// what is queued already is left alone.
func (r *discRip) queueFiled() {
	name := r.movie.placedFolder()
	if name == "" {
		return
	}
	movie, err := r.app.lib().Get(name)
	if err != nil {
		r.fail(fmt.Sprintf("could not queue the encode of %s: %v", name, err))
		return
	}
	queue := r.app.queue
	if movie.Path != "" && movie.EncodedPath == "" && !queue.HasSourcePath(movie.Path) {
		r.app.queueEncode(movie, r.presetFile)
	}
	if movie.Path != "" {
		// A film that is never encoded still keeps its samples.
		r.app.tasks.Add(movie.ID, taskClips)
	}
	for _, extra := range movie.Extras {
		if extra.Raw != "" && extra.Encoded == "" && !queue.HasSourcePath(extra.Raw) {
			r.app.queueExtra(movie, extra, r.presetFile)
		}
	}
	r.app.emit("rips:update", map[string]interface{}{})
}

// scanDisc reads the disc's titles. Scans run one at a time.
func (r *discRip) scanDisc() bool {
	statusCh := make(chan string, 10)
	progressCh := make(chan float64, 10)
	go func() {
		for status := range statusCh {
			r.status("Scan: " + status)
		}
	}()
	go func() {
		for pct := range progressCh {
			r.emit("rip:progress", map[string]interface{}{
				"progress": pct, "currentTitle": 0, "totalTitles": 0})
		}
	}()
	if !r.app.scanMu.TryLock() {
		r.status("Waiting for other drive to finish scanning...")
		r.app.scanMu.Lock()
	}
	scan, err := r.app.ripper.ScanDisc(r.ctx, r.disc.Device,
		statusCh, progressCh)
	r.app.scanMu.Unlock()
	close(statusCh)
	close(progressCh)
	if err != nil {
		r.scanFailed(err)
		return false
	}
	r.scan = scan
	r.disc.DiscType = mapDiscTypeString(scan.DiscType)
	r.disc.Name = disk.SanitizeFilename(scan.DiscName)
	r.app.emit("scan:complete", map[string]interface{}{
		"driveID":  r.disc.Device,
		"discName": scan.DiscName,
		"discType": r.disc.DiscType.String(),
	})
	return true
}

// scanFailed tells the user why the scan failed; a disc MakeMKV has no key
// for also gets the key database question.
func (r *discRip) scanFailed(err error) {
	if r.ctx.Err() != nil {
		return
	}
	r.fail(fmt.Sprintf("scan failed: %v", err))
	notice := err.Error()
	var noTitles *makemkv.NoTitlesError
	if errors.As(err, &noTitles) && noTitles.KeyUnknown {
		keyDB, _ := makemkv.KeyDBPath()
		r.emit("keydb:needed", map[string]interface{}{
			"path":      keyDB,
			"sourceURL": makemkv.KeyDBSourceURL,
		})
		notice = fmt.Sprintf("MakeMKV has no decryption key for the disc in %s. "+
			"Download the latest keydb_eng.zip from FindVUK (%s), drop it on the "+
			"mkvauto page, then reinsert the disc.", r.disc.Device,
			makemkv.KeyDBSourceURL)
	}
	if !r.cancelled.Load() {
		r.app.notifier.SendError("Disc Scan", notice)
	}
}

// choosePreset notes how the rip will be encoded. Every rip is queued for
// encoding; whether it starts at once is up to the workers. With no preset
// set for the disc type, the profile selector picks the settings.
func (r *discRip) choosePreset() {
	var profile *config.HandBrakeProfile
	switch r.disc.DiscType {
	case disk.DiscTypeDVD:
		profile = &r.cfg.HandBrake.DVD
	case disk.DiscTypeUHD4K:
		profile = &r.cfg.HandBrake.UHD4K
	default:
		profile = &r.cfg.HandBrake.BluRay
	}
	r.presetFile = profile.PresetFile
	if r.presetFile != "" {
		r.log("Will queue the %s rip with preset %s",
			r.disc.DiscType.String(), r.presetFile)
	} else {
		r.log("Will queue the rip; the profile selector picks the encoder settings")
	}
}

// chooseTitles picks the titles to rip by the size and length thresholds,
// and asks the user when none fits.
func (r *discRip) chooseTitles() bool {
	thresholds := r.cfg.Thresholds
	r.titles = makemkv.SelectTitles(r.scan.Titles,
		time.Duration(thresholds.MovieMinMinutes)*time.Minute,
		time.Duration(thresholds.EpisodeMinMinutes)*time.Minute,
		thresholds.MainFeatureSizeToleranceGB)
	if len(r.titles) > 0 {
		return true
	}
	ids := r.askTitles()
	if r.ctx.Err() != nil {
		return false
	}
	if len(ids) == 0 {
		r.fail("no titles selected")
		r.app.ejectDisc(r.disc.Device)
		return false
	}
	for _, id := range ids {
		for _, title := range r.scan.Titles {
			if title.ID == id {
				r.titles = append(r.titles, title)
				break
			}
		}
	}
	return true
}

// askTitles shows every title and waits for the user's pick.
func (r *discRip) askTitles() []int {
	shown := make([]model.Title, len(r.scan.Titles))
	for i, title := range r.scan.Titles {
		shown[i] = model.Title{
			ID:       title.ID,
			Name:     title.Name,
			Duration: formatDuration(title.Duration),
			Size:     formatSize(title.Size),
		}
	}
	r.app.interactionMu.Lock()
	defer r.app.interactionMu.Unlock()
	r.emit("title:select", map[string]interface{}{"titles": shown})
	var ids []int
	select {
	case <-r.ctx.Done():
	case ids = <-r.app.titleSelectCh:
	}
	// Close the question in every window and browser.
	r.emit("prompt:expired", map[string]interface{}{"event": "title:select"})
	return ids
}

// startLookup starts the TMDB lookup and returns what ends it. A single
// match is taken at once, other questions time out after a few seconds,
// and editing the drive card settles the movie too (see driveRip).
func (r *discRip) startLookup() func() {
	lookupCtx, cancelLookup := context.WithCancel(r.ctx)
	r.movie = r.app.startDriveRip(r.disc.Device, cancelLookup)
	if client := r.app.tmdbClient; client != nil {
		go func() {
			found := r.app.fetchArtwork(lookupCtx, client, r.disc.Device,
				r.scan.DiscName, r.logCh, r.movie.identified)
			if discarded := r.movie.lookupDone(found); discarded != "" {
				r.app.removeArtworkOnly(r.disc.Device, discarded)
			}
		}()
	} else {
		r.movie.lookupDone(movieMatch{})
	}
	return func() {
		r.endMovie()
		cancelLookup()
	}
}

// endMovie keeps this disc's log in its movie folder for the Ripped card
// and forgets the drive's movie.
func (r *discRip) endMovie() {
	r.app.writeRipLog(r.disc.Device, r.movie.placedFolder())
	r.app.endDriveRip(r.disc.Device, r.movie)
	r.app.emit("rips:update", map[string]interface{}{}) // not ripping any more
}

// identify waits for the movie and asks about an earlier rip of it.
func (r *discRip) identify() bool {
	r.status("Identifying the movie...")
	identity := r.movie.awaitIdentity(r.ctx)
	if r.ctx.Err() != nil {
		return false
	}
	var skip bool
	r.overwrite, skip = r.app.askIfRippedBefore(r.ctx, r.disc.Device,
		r.scan.DiscName, identity, r.logCh)
	if r.ctx.Err() != nil {
		return false
	}
	if skip {
		r.emit("rip:skipped", map[string]interface{}{
			"status": "Already ripped; kept the existing files"})
		r.app.ejectDisc(r.disc.Device)
		return false
	}
	return true
}

// makeStaging makes the folder MakeMKV writes into, one per rip, so it can
// never overwrite an earlier rip; finished titles are moved into the library.
func (r *discRip) makeStaging() bool {
	r.staging = filepath.Join(r.rawFolder, ".mkvauto-rip-"+uuid.New().String())
	if err := os.MkdirAll(r.staging, 0755); err != nil {
		r.fail(fmt.Sprintf("cannot create rip folder: %v", err))
		return false
	}
	return true
}

// ripTitles rips each chosen title from index from on and files it; false
// means the disc was cancelled, or this session detached from its rip, and
// nothing more is to be done for it now.
func (r *discRip) ripTitles(from int, adopt *detach.Job) bool {
	for i := from; i < len(r.titles); i++ {
		title := r.titles[i]
		file, started, outcome := r.ripTitle(i, title, adopt)
		adopt = nil
		switch outcome {
		case ripCancelled, ripDetached:
			return false
		case ripFailed:
			continue
		}
		file, err := r.findRipped(title, file, started)
		if err != nil {
			r.fail(fmt.Sprintf("could not find ripped file: %v", err))
			continue
		}
		r.file(title, file)
	}
	return true
}

// ripTitle rips one title into the staging folder, or follows adopt, the
// rip of it an earlier session left running. What the disc read of a
// failed rip is kept beside the library.
func (r *discRip) ripTitle(index int, title makemkv.Title, adopt *detach.Job) (string, time.Time, ripOutcome) {
	r.status(fmt.Sprintf("Preparing to rip title %d of %d...",
		index+1, len(r.titles)))
	r.emit("rip:progress", map[string]interface{}{
		"progress":       0,
		"currentTitle":   index + 1,
		"totalTitles":    len(r.titles),
		"sourceFileName": title.SourceFileName,
		"titleName":      title.Name,
		"extras":         r.ripped > 0,
	})
	progressCh, ripLogCh := r.forwardRip(index, title)

	started := time.Now()
	keepCtx, stopKeep := context.WithCancel(r.parent)
	partial := keepPartial(keepCtx, r.staging, filepath.Join(r.rawFolder,
		".partial-"+filepath.Base(r.staging)+".mkv"))
	err := r.rip(index, title, adopt, progressCh, ripLogCh)
	close(progressCh)
	close(ripLogCh)
	if errors.Is(err, makemkv.ErrDetached) {
		partial.leave(stopKeep) // its link goes on growing for the next session
		r.detached = true
		return "", started, ripDetached
	}
	kept, size := partial.finish(stopKeep, err != nil && !r.cancelled.Load(),
		filepath.Join(r.rawFolder, partialName(r.scan.DiscName)))
	if kept != "" {
		r.log("Kept what was read of the failed rip: %s (%.1f GB; play it, or "+
			"remux it with ffmpeg -c copy)", kept, float64(size)/1e9)
	}
	if err == nil {
		return filepath.Join(r.staging, title.OutputFileName), started, ripDone
	}
	if r.cancelled.Load() {
		return "", started, ripCancelled
	}
	r.fail(fmt.Sprintf("rip failed: %v", err))
	r.app.notifier.SendError("Disc Rip", err.Error())
	var unreadable *makemkv.ReadError
	if errors.As(err, &unreadable) {
		r.offerRecovery(title, unreadable)
	}
	return "", started, ripFailed
}

// offerRecovery offers to recover the disc after a rip that failed with
// read errors; the first failed title is the one it recovers.
func (r *discRip) offerRecovery(title makemkv.Title, unreadable *makemkv.ReadError) {
	if r.keepDisc {
		return
	}
	if r.disc.DiscType == disk.DiscTypeDVD {
		// The recovery needs a Blu-ray's key file and folders (#93); on a
		// DVD it would only read the failing disc once more for nothing.
		r.log("Recovery of damaged DVDs is not built yet; the disc stays as MakeMKV read it")
		return
	}
	match := r.movie.await(r.ctx)
	// The recovery reads the drive itself: it must find it free.
	r.releaseDrive()
	r.app.offerRecovery(&RecoveryRecord{
		Device:     r.disc.Device,
		DiscName:   r.scan.DiscName,
		DiscType:   r.disc.DiscType,
		TitleName:  title.Name,
		Title:      title.ID,
		TitleSize:  title.Size,
		Playlist:   playlistOf(title),
		Folder:     match.folder,
		MovieTitle: match.title,
		TMDBID:     match.tmdbID,
		Preset:     r.presetFile,
		ReadErrors: unreadable.Count,
	})
	r.keepDisc = true
}

// forwardRip returns the channels MakeMKV's progress and output go into;
// closing them ends the forwarding.
func (r *discRip) forwardRip(index int, title makemkv.Title) (chan float64, chan string) {
	progressCh := make(chan float64, 10)
	// The film is filed once the first title is ripped; later titles are
	// its extras, and the film is already queued for encoding then.
	extras := r.ripped > 0
	go func() {
		for progress := range progressCh {
			r.emit("rip:progress", map[string]interface{}{
				"progress":     progress,
				"currentTitle": index + 1,
				"totalTitles":  len(r.titles),
				"titleName":    title.Name,
				"extras":       extras,
			})
		}
	}()
	ripLogCh := make(chan string, 100)
	go func() {
		for line := range ripLogCh {
			if status, ok := strings.CutPrefix(line, "STATUS: "); ok {
				r.status("Rip: " + status)
			}
			r.logCh <- logs.Infof(r.disc.Device, "%s", line)
		}
	}()
	return progressCh, ripLogCh
}

// findRipped returns the title's file, or else the newest MKV MakeMKV
// wrote since the rip started.
func (r *discRip) findRipped(title makemkv.Title, file string, started time.Time) (string, error) {
	if title.OutputFileName != "" && fileExists(file) {
		return file, nil
	}
	return findNewestMKVFile(r.staging, started)
}

// fileExtra files one of the disc's other titles as an extra of the movie;
// its encode is queued with the film's once the disc is done (queueFiled).
func (r *discRip) fileExtra(movieName string, title makemkv.Title, ripped string) {
	extra, err := r.app.lib().AddExtra(movieName, ripped, extraTitle(title, r.scan.DiscName))
	r.ripped++
	if err != nil {
		r.fail(fmt.Sprintf("could not store %s: %v", title.OutputFileName, err))
		return
	}
	r.log("Saved extra %s", extra.Raw)
	r.app.emit("rips:update", map[string]interface{}{})
}

// extraTitle is the name MakeMKV gives a title when it says something
// about it: not the disc's own label, which every title carries, and not
// a file name such as title_t01.
func extraTitle(title makemkv.Title, discName string) string {
	name := strings.TrimSpace(title.Name)
	if name == "" || strings.EqualFold(name, discName) ||
		strings.HasPrefix(strings.ToLower(name), "title") {
		return ""
	}
	return name
}

// file stores a ripped title in the library: the first one is the movie,
// further titles are its extras.
func (r *discRip) file(title makemkv.Title, ripped string) {
	match := r.movie.await(r.ctx)
	name := match.folder
	if name == "" {
		name = library.LabelFolderName(r.scan.DiscName)
	}
	if r.ripped > 0 {
		r.fileExtra(name, title, ripped)
		return
	}
	movie, err := r.app.lib().AddRaw(name, ripped, library.Info{
		DiscName:   r.scan.DiscName,
		DiscType:   r.disc.DiscType,
		Drive:      r.disc.Device,
		TitleName:  title.Name,
		MovieTitle: match.title,
		TMDBID:     match.tmdbID,
		RippedAt:   time.Now(),
	}, r.overwrite)
	if err != nil {
		r.fail(fmt.Sprintf("could not store the rip: %v (it is still in %s)",
			err, r.staging))
		return
	}
	r.ripped++
	r.movie.setPlaced(movie.ID)
	r.log("Saved %s", movie.Path)
	r.app.emit("rips:update", map[string]interface{}{})
}

// playlistOf is the Blu-ray playlist file of a title (00800.mpls); a DVD
// title, whose source is a VTS file, has none.
func playlistOf(title makemkv.Title) string {
	if strings.HasSuffix(strings.ToLower(title.SourceFileName), ".mpls") {
		return title.SourceFileName
	}
	return ""
}
