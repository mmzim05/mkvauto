package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/mmzim/mkvauto/internal/detach"
	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/fsutil"
	"github.com/mmzim/mkvauto/internal/library"
	"github.com/mmzim/mkvauto/internal/logs"
	"github.com/mmzim/mkvauto/internal/rescue"
)

// A disc that fails a rip with read errors can be recovered (internal/rescue):
// the drive card offers it, and the recovery runs in a process of its own
// (mkvauto recover PLAN, recovercmd.go), like encodes and uploads, so an
// update restart leaves it running and the next session follows it. Its
// files stay in the work folder until the user deletes them.

const (
	recoveryRunning   = "running"
	recoveryFiled     = "filed"
	recoveryFailed    = "failed"
	recoveryCancelled = "cancelled"
	// recoveryOffered is a failed rip waiting for the user's answer; it is
	// not saved, since the disc is in the drive only for this session.
	recoveryOffered = "offered"

	recoveryPoll = 2 * time.Second
	// recoveryStopWait is how long an interrupted recovery gets to save its
	// state before it is killed.
	recoveryStopWait = 45 * time.Second
	// recoverySpaceFactor is the work folder's size in films: the image,
	// the extracted files, the segments, their rips and the joined film.
	recoverySpaceFactor = 6
)

// recoveryKind is the job registry kind of a recovery process; its ref is
// the recovery id.
const recoveryKind = "recovery"

// RecoveryRecord is one recovery of a damaged disc.
type RecoveryRecord struct {
	ID        string        `json:"id"`
	Device    string        `json:"device"`
	DiscName  string        `json:"disc_name"`
	DiscType  disk.DiscType `json:"disc_type"`
	TitleName string        `json:"title_name"`
	Title     int           `json:"title"`
	TitleSize int64         `json:"title_size"`
	// Playlist is the title's playlist file (00800.mpls); a film of several
	// clips is recovered clip by clip.
	Playlist   string    `json:"playlist,omitempty"`
	Folder     string    `json:"folder"`
	MovieTitle string    `json:"movie_title"`
	TMDBID     int       `json:"tmdb_id"`
	Preset     string    `json:"preset"`
	Dir        string    `json:"dir"`
	Status     string    `json:"status"`
	Error      string    `json:"error,omitempty"`
	Started    time.Time `json:"started"`
	// ReadErrors is what the failed rip reported; Movie is the library
	// folder once the film is filed.
	ReadErrors int    `json:"read_errors,omitempty"`
	Movie      string `json:"movie,omitempty"`
}

// RecoveryInfo is a recovery as the page shows it: the record and how far
// the recovery is, or what it found.
type RecoveryInfo struct {
	RecoveryRecord
	Phase    rescue.Phase `json:"phase,omitempty"`
	Fraction float64      `json:"fraction"`
	// Rescued is the share of the disc read, in percent.
	Rescued float64 `json:"rescued"`
	// Length, Lost and Gaps describe the film once the recovery is over.
	Length float64      `json:"length,omitempty"`
	Lost   float64      `json:"lost,omitempty"`
	Gaps   []rescue.Gap `json:"gaps,omitempty"`
}

// recoveryStore keeps the recoveries in ~/.mkvauto/recovery.json.
type recoveryStore struct {
	mu      sync.Mutex
	path    string
	records []*RecoveryRecord
}

func (s *recoveryStore) load() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(data, &s.records)
}

// save writes the records; the caller holds mu or is the only user.
func (s *recoveryStore) save() error {
	data, err := json.MarshalIndent(s.records, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(s.path, data, 0o644)
}

// put adds a record, or replaces the one with its ID.
func (s *recoveryStore) put(record *RecoveryRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, existing := range s.records {
		if existing.ID == record.ID {
			s.records[i] = record
			return
		}
	}
	s.records = append(s.records, record)
}

func (s *recoveryStore) get(id string) *RecoveryRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, record := range s.records {
		if record.ID == id {
			copied := *record
			return &copied
		}
	}
	return nil
}

func (s *recoveryStore) all() []RecoveryRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	records := make([]RecoveryRecord, len(s.records))
	for i, record := range s.records {
		records[i] = *record
	}
	return records
}

// setStatus changes a record's status and error, and saves.
func (s *recoveryStore) setStatus(id, status, message string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, record := range s.records {
		if record.ID == id {
			record.Status, record.Error = status, message
		}
	}
	return s.save()
}

func (s *recoveryStore) remove(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.records[:0]
	for _, record := range s.records {
		if record.ID != id {
			kept = append(kept, record)
		}
	}
	s.records = kept
	return s.save()
}

// recoveryFiles are where a recovery keeps its plan, log, exit code,
// progress and joined film: all in its work folder. Its process is recorded
// in the job registry under recoveryKind.
type recoveryFiles struct{ plan, log, exit, progress, output string }

func recoveryPaths(dir string) recoveryFiles {
	name := func(file string) string { return filepath.Join(dir, file) }
	return recoveryFiles{plan: name("plan.json"),
		log: name("recover.log"), exit: name("recover.exit"),
		progress: name("progress.json"), output: name("film.mkv")}
}

// offerRecovery remembers a rip that failed with read errors and tells the
// page it can be recovered. The disc stays in the drive.
func (a *App) offerRecovery(record *RecoveryRecord) {
	record.ID = uuid.New().String()
	record.Status = recoveryOffered
	a.offersMu.Lock()
	if a.offers == nil {
		a.offers = map[string]*RecoveryRecord{}
	}
	a.offers[record.Device] = record
	a.offersMu.Unlock()
	a.emit("recovery:update", a.recoveryInfo(*record))
	if a.cfg().Recovery.Auto {
		a.autoRecover(record)
	}
}

// autoRecover starts the recovery an offer stands for. When it cannot
// start (no room, no tools) the offer stays, with the reason on its card.
func (a *App) autoRecover(record *RecoveryRecord) {
	a.recordLog(logs.Infof(record.Device, "Recovering the damaged disc automatically"))
	err := a.StartRecovery(record.Device)
	if err == nil {
		return
	}
	a.recordLog(logs.Infof(record.Device, "Automatic recovery did not start: %v", err))
	a.offersMu.Lock()
	record.Error = err.Error()
	a.offersMu.Unlock()
	a.emit("recovery:update", a.recoveryInfo(*record))
}

// StartRecovery recovers the disc in the drive whose rip failed.
func (a *App) StartRecovery(device string) error {
	a.offersMu.Lock()
	record := a.offers[device]
	a.offersMu.Unlock()
	if record == nil {
		return fmt.Errorf("no failed rip to recover in %s", device)
	}
	workDir := a.cfg().Recovery.WorkDir(a.cfg().EncodedDir)
	if err := checkRecoverySpace(workDir, record.TitleSize); err != nil {
		return err
	}
	record.Dir = filepath.Join(workDir, record.ID)
	files := recoveryPaths(record.Dir)
	plan := rescue.Plan{Device: device, Dir: record.Dir, Title: record.Title,
		Playlist: record.Playlist, Output: files.output, MinSegment: rescue.DefaultMinSegment,
		RetrySeconds: a.cfg().Recovery.RetrySeconds(), Progress: files.progress,
		Adaptive: a.cfg().HandBrake.Adaptive}
	if err := a.launchRecovery(record, plan); err != nil {
		return err
	}
	a.offersMu.Lock()
	delete(a.offers, device)
	a.offersMu.Unlock()
	return nil
}

// RetryRecovery starts a failed or cancelled recovery again in its work
// folder; ddrescue goes on from its map and finished segment rips are kept.
// The disc must be in the drive.
func (a *App) RetryRecovery(id string) error {
	record := a.recoveries.get(id)
	if record == nil || (record.Status != recoveryFailed && record.Status != recoveryCancelled) {
		return fmt.Errorf("no failed recovery %s", id)
	}
	plan, err := rescue.LoadPlan(recoveryPaths(record.Dir).plan)
	if err != nil {
		return fmt.Errorf("read the recovery plan: %w", err)
	}
	return a.launchRecovery(record, plan)
}

// launchRecovery starts the recovery process on the plan and follows it.
// The drive is held for it, so no rip starts on the disc meanwhile.
func (a *App) launchRecovery(record *RecoveryRecord, plan rescue.Plan) error {
	files := recoveryPaths(record.Dir)
	if err := os.MkdirAll(record.Dir, 0o755); err != nil {
		return fmt.Errorf("make the recovery folder: %w", err)
	}
	if err := rescue.SavePlan(files.plan, plan); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	job, err := detach.Start(files.log, files.exit, exe, "recover", files.plan)
	if err != nil {
		return err
	}
	job.Kind, job.Ref = recoveryKind, record.ID
	if err := a.jobs().Save(job); err != nil {
		job.Kill()
		return fmt.Errorf("record the recovery: %w", err)
	}
	a.holdDrive(record.Device)
	record.Status, record.Error, record.Started = recoveryRunning, "", time.Now()
	a.recoveries.put(record)
	if err := a.recoveries.save(); err != nil {
		return fmt.Errorf("save the recovery: %w", err)
	}
	a.recordLog(logs.Infof("", "Recovering %s from %s", record.DiscName, record.Device))
	go a.followRecovery(a.runCtx(), record.ID)
	return nil
}

// holdDrive marks a drive busy, and releaseDrive free again.
func (a *App) holdDrive(device string) {
	a.activeDrivesMu.Lock()
	a.activeDrives[device] = true
	a.activeDrivesMu.Unlock()
}

func (a *App) releaseDrive(device string) {
	a.activeDrivesMu.Lock()
	delete(a.activeDrives, device)
	a.activeDrivesMu.Unlock()
}

// checkRecoverySpace fails when the work folder's disk cannot hold the
// recovery of a film of this size.
func checkRecoverySpace(dir string, filmSize int64) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("make the recovery folder: %w", err)
	}
	stat := statDisk(dir, 20*time.Second)
	need := uint64(filmSize)*recoverySpaceFactor + 1<<30
	if stat.ok && stat.free < need {
		return fmt.Errorf("%s has %s free; recovering this disc needs about %s",
			dir, formatSize(int64(stat.free)), formatSize(int64(need)))
	}
	return nil
}

// followRecovery watches a recovery's process and reports its progress,
// then files the film when it ends. When ctx ends first, the process goes on.
func (a *App) followRecovery(ctx context.Context, id string) {
	record := a.recoveries.get(id)
	if record == nil {
		return
	}
	job, err := a.jobs().Load(recoveryKind, id)
	if err != nil {
		a.finishRecovery(id, fmt.Errorf("read the recovery process: %w", err))
		return
	}
	for job.Alive() {
		a.emit("recovery:update", a.recoveryInfo(*a.recoveries.get(id)))
		select {
		case <-ctx.Done():
			return
		case <-time.After(recoveryPoll):
		}
	}
	a.finishRecovery(id, job.Result())
}

// finishRecovery files the recovered film, or records why there is none.
func (a *App) finishRecovery(id string, processErr error) {
	record := a.recoveries.get(id)
	if record == nil {
		return
	}
	if record.Status == recoveryCancelled {
		return
	}
	a.jobs().Remove(recoveryKind, id)
	result, err := a.recoveryResult(record, processErr)
	if err == nil {
		var movie library.Movie
		if movie, err = a.fileRecovered(record, result); err == nil {
			a.recordLog(logs.Infof("", "Recovered %s: %.0f s of the film is lost", movie.ID, result.Gaps.Lost))
			a.setRecovery(id, recoveryFiled, "", movie.ID)
			a.ejectDisc(record.Device)
			a.emit("rips:update", map[string]interface{}{})
			return
		}
	}
	a.recordLog(logs.Errorf("", "Recovery of %s failed: %v", record.DiscName, err))
	a.notifier.SendError("Disc Recovery", err.Error())
	a.setRecovery(id, recoveryFailed, err.Error(), "")
}

// recoveryResult is the finished recovery's result, or why it has none.
func (a *App) recoveryResult(record *RecoveryRecord, processErr error) (*rescue.Result, error) {
	if processErr != nil {
		return nil, fmt.Errorf("recovery: %w", processErr)
	}
	return rescue.LoadResult(record.Dir)
}

// setRecovery records how a recovery ended and tells the page.
func (a *App) setRecovery(id, status, message, movie string) {
	a.recoveries.mu.Lock()
	for _, record := range a.recoveries.records {
		if record.ID == id {
			record.Movie = movie
		}
	}
	a.recoveries.mu.Unlock()
	if err := a.recoveries.setStatus(id, status, message); err != nil {
		a.recordLog(logs.Errorf("", "Could not save the recovery state: %v", err))
	}
	if status != recoveryRunning {
		a.releaseDrive(a.recoveries.get(id).Device)
	}
	a.emit("recovery:update", a.recoveryInfo(*a.recoveries.get(id)))
}

// fileRecovered moves the joined film into the library as the movie's raw
// rip, leaves the recovery report beside it and queues it for encoding.
func (a *App) fileRecovered(record *RecoveryRecord, result *rescue.Result) (library.Movie, error) {
	name := record.Folder
	if name == "" {
		name = library.LabelFolderName(record.DiscName)
	}
	movie, err := a.lib().AddRaw(name, result.Joined, library.Info{
		DiscName:   record.DiscName,
		DiscType:   record.DiscType,
		Drive:      record.Device,
		TitleName:  record.TitleName,
		MovieTitle: record.MovieTitle,
		TMDBID:     record.TMDBID,
		RippedAt:   time.Now(),
		Recovery:   recoveryOf(result),
	}, false)
	if err != nil {
		return library.Movie{}, fmt.Errorf("file the recovered film: %w", err)
	}
	if err := rescue.WriteReports(a.lib().Dir(movie.ID), result); err != nil {
		return movie, err
	}
	a.queueEncode(movie, record.Preset)
	return movie, nil
}

// recoveryOf is what a movie's folder keeps of a recovery's gaps.
func recoveryOf(result *rescue.Result) *library.Recovery {
	recovery := &library.Recovery{Length: result.Gaps.Length, Lost: result.Gaps.Lost}
	for _, gap := range result.Gaps.Gaps {
		recovery.Gaps = append(recovery.Gaps, library.RecoveryGap{
			At: gap.FilmAt, Lost: gap.Lost, Chapter: gap.Chapter})
	}
	return recovery
}

// CancelRecovery stops a running recovery. It is interrupted first, so
// ddrescue saves its map and a later recovery of the disc resumes.
func (a *App) CancelRecovery(id string) error {
	record := a.recoveries.get(id)
	if record == nil || record.Status != recoveryRunning {
		return fmt.Errorf("no running recovery %s", id)
	}
	job, err := a.jobs().Load(recoveryKind, id)
	if err != nil {
		return err
	}
	a.setRecovery(id, recoveryCancelled, "", "")
	if err := job.Interrupt(); err != nil {
		return err
	}
	go func() {
		deadline := time.Now().Add(recoveryStopWait)
		for job.Alive() && time.Now().Before(deadline) {
			time.Sleep(time.Second)
		}
		job.Kill()
	}()
	return nil
}

// DeleteRecoveryFiles deletes the work folder of a recovery that is over:
// the disc image, its extracted files and the segment rips. The film in the
// library stays. Nothing else ever deletes them.
func (a *App) DeleteRecoveryFiles(id string) error {
	record := a.recoveries.get(id)
	if record == nil {
		return fmt.Errorf("no recovery %s", id)
	}
	if record.Status == recoveryRunning {
		return fmt.Errorf("the recovery of %s is still running", record.DiscName)
	}
	if err := os.RemoveAll(record.Dir); err != nil {
		return fmt.Errorf("delete %s: %w", record.Dir, err)
	}
	if err := a.jobs().Remove(recoveryKind, id); err != nil {
		return err
	}
	if err := a.recoveries.remove(id); err != nil {
		return err
	}
	a.emit("recovery:update", map[string]interface{}{"id": id, "removed": true})
	return nil
}

// GetRecoveries lists the recoveries: failed rips waiting for an answer,
// running ones, and those that are over.
func (a *App) GetRecoveries() []RecoveryInfo {
	var infos []RecoveryInfo
	for _, record := range a.recoveries.all() {
		infos = append(infos, a.recoveryInfo(record))
	}
	a.offersMu.Lock()
	for _, offer := range a.offers {
		infos = append(infos, a.recoveryInfo(*offer))
	}
	a.offersMu.Unlock()
	return infos
}

// recoveryInfo adds to a record what its process reports, or its result.
func (a *App) recoveryInfo(record RecoveryRecord) RecoveryInfo {
	info := RecoveryInfo{RecoveryRecord: record}
	if record.Dir == "" {
		return info
	}
	if progress, err := rescue.LoadProgress(recoveryPaths(record.Dir).progress); err == nil {
		info.Phase, info.Fraction = progress.Phase, progress.Fraction
		if progress.Disc != nil {
			info.Rescued = progress.Disc.Rescued()
		}
	}
	if record.Status == recoveryFiled {
		if result, err := rescue.LoadResult(record.Dir); err == nil {
			info.Rescued = result.Disc.Rescued()
			info.Length, info.Lost = result.Gaps.Length, result.Gaps.Lost
			info.Gaps = result.Gaps.Gaps
		}
	}
	return info
}

// resumeRecoveries follows the recoveries an earlier session started.
func (a *App) resumeRecoveries(ctx context.Context) {
	if err := a.recoveries.load(); err != nil {
		a.recordLog(logs.Errorf("", "Could not read the recoveries: %v", err))
		return
	}
	for _, record := range a.recoveries.all() {
		if record.Status == recoveryRunning {
			a.holdDrive(record.Device)
			go a.followRecovery(ctx, record.ID)
		}
	}
}
