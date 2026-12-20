package encode

import (
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mmzim/mkvauto/internal/detach"
	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/profile"
)

type ItemStatus int

const (
	StatusQueued ItemStatus = iota
	StatusEncoding
	StatusPaused
	StatusComplete
	StatusFailed
)

// String is the status's name.
func (s ItemStatus) String() string {
	switch s {
	case StatusQueued:
		return "Queued"
	case StatusEncoding:
		return "Encoding"
	case StatusPaused:
		return "Paused"
	case StatusComplete:
		return "Complete"
	case StatusFailed:
		return "Failed"
	default:
		return "Unknown"
	}
}

type QueueItem struct {
	ID          string        `json:"id"`
	SourcePath  string        `json:"source_path"`
	DestPath    string        `json:"dest_path"`
	DiscType    disk.DiscType `json:"disc_type"`
	DiscName    string        `json:"disc_name"`
	TitleName   string        `json:"title_name"`
	PresetFile  string        `json:"preset_file,omitempty"`  // user-chosen preset filename
	PresetLabel string        `json:"preset_label,omitempty"` // display name (filename without .json)
	Status      ItemStatus    `json:"status"`
	Progress    float64       `json:"progress"`
	CreatedAt   time.Time     `json:"created_at"`
	StartedAt   *time.Time    `json:"started_at,omitempty"`
	CompletedAt *time.Time    `json:"completed_at,omitempty"`
	Error       string        `json:"error,omitempty"`
	// Artwork is the movie's artwork folder under encoded_dir, if any.
	Artwork string `json:"artwork,omitempty"`
	// MovieTitle is the TMDB movie ("Title (Year)"), if one was matched.
	MovieTitle string `json:"movie_title,omitempty"`
	// Worker is the remote encode worker holding the item (its ID and
	// name), empty when this machine encodes it. LeaseUntil is when the
	// item goes back to the queue unless the worker checks in again. While
	// the item is Analyzing, Worker is the worker detecting its settings
	// (this machine's included) and empty until one claims it.
	Worker     string     `json:"worker,omitempty"`
	WorkerName string     `json:"worker_name,omitempty"`
	LeaseUntil *time.Time `json:"lease_until,omitempty"`
	// Settings are the encoder settings the profile selector chose for
	// this movie; nil means the configured HandBrake preset is used.
	// Analyzing is true while the movie is being inspected: the item
	// cannot be claimed until its settings are in. AnalysisStep says what
	// the inspection is doing, for the card.
	Settings     *profile.Settings `json:"profile,omitempty"`
	Analyzing    bool              `json:"analyzing,omitempty"`
	AnalysisStep string            `json:"analysis_step,omitempty"`
	// Clip marks a loose file queued with QueueFile (not a ripped movie).
	Clip bool `json:"clip,omitempty"`
	// Stage is what a remote worker is doing: "downloading", "detecting",
	// "encoding" or "uploading". Progress is the percentage within that stage.
	Stage string `json:"stage,omitempty"`
	// Extra marks the encode of one of a disc's other titles: Movie is the
	// library folder of the film it belongs to, TitleName the extra's own
	// name. Extras wait behind every film (byPriority).
	Extra bool   `json:"extra,omitempty"`
	Movie string `json:"movie,omitempty"`
	// Tuned marks a film the tuned pipeline encodes (profile.RunTuning and
	// RunFinal): only this machine runs it, never a remote worker, and no
	// profile detection comes first.
	Tuned bool `json:"tuned,omitempty"`
	// Held keeps a waiting item from being processed further: no worker
	// detects its settings or encodes it until it is released.
	Held bool `json:"held,omitempty"`
}

// ErrBusy is returned when an item a worker holds would be held back.
var ErrBusy = errors.New("a worker is processing it; stop it first")

// ErrNotYours is returned when a worker reports on an item it no longer
// holds (it was stopped, removed, or handed to someone else).
var ErrNotYours = errors.New("this job is no longer assigned to you")

type Queue struct {
	items       []*QueueItem
	mu          sync.RWMutex
	persistence *StatePersistence
	// jobs records this machine's running encode (HandBrake.Jobs), beside
	// the queue's file.
	jobs *detach.Registry
	// oldRunFile is where versions before the job registry recorded it.
	oldRunFile string
}

// Jobs is the registry of the detached processes of this machine.
func (q *Queue) Jobs() *detach.Registry {
	return q.jobs
}

// NewQueue is a queue saved in the file at statePath.
func NewQueue(statePath string) *Queue {
	return &Queue{
		items:       make([]*QueueItem, 0),
		persistence: NewStatePersistence(statePath),
		jobs:        detach.NewRegistry(filepath.Join(filepath.Dir(statePath), "jobs")),
		oldRunFile:  filepath.Join(filepath.Dir(statePath), "encoding.json"),
	}
}

// LocalWorker is the worker id of this machine's settings detection.
const LocalWorker = "local"

// RestartGrace is how long a remote worker's lease lasts after a restart
// of this server, for its heartbeats to come back.
const RestartGrace = 5 * time.Minute

// LoadState loads the queue from disk
func (q *Queue) LoadState() error {
	q.mu.Lock()
	defer q.mu.Unlock()

	items, err := q.persistence.Load()
	if err != nil {
		// If file doesn't exist, that's okay, start with empty queue
		return nil
	}

	q.items = items

	// Work goes on through a restart (an update): remote workers keep
	// their jobs, and an encode this machine left running is followed by
	// the encode worker (HandBrake.Adopt). Anything else that was running
	// starts over, settings detection on this machine included.
	if err := ImportEncodeRun(q.jobs, q.oldRunFile); err != nil {
		log.Printf("could not import the encode an earlier version left running: %v", err)
	}
	running := RunningItem(q.jobs)
	for _, item := range q.items {
		active := item.Status == StatusEncoding || item.Analyzing
		switch {
		case active && item.Worker != "" && item.Worker != LocalWorker:
			until := time.Now().Add(RestartGrace)
			item.LeaseUntil = &until
		case item.Status == StatusEncoding && item.Worker == "" &&
			item.ID == running:
		case active:
			item.requeue()
		}
	}

	// Save the cleaned state
	q.persistence.Save(q.items)

	return nil
}

// SaveState saves the queue to disk
func (q *Queue) SaveState() error {
	q.mu.RLock()
	defer q.mu.RUnlock()

	return q.persistence.Save(q.items)
}

// Add adds a new item to the queue
func (q *Queue) Add(item *QueueItem) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	q.items = append(q.items, item)

	// Save to disk
	return q.persistence.Save(q.items)
}

// Relocate points the queue items made from oldSource at a renamed movie
// (new raw and encode paths, movie title and artwork folder). It refuses
// while such an item is encoding, since HandBrake has the files open.
func (q *Queue) Relocate(oldSource, newSource, newDest, movieTitle,
	artwork string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, item := range q.items {
		if item.SourcePath == oldSource && item.Status == StatusEncoding {
			return fmt.Errorf("%s is encoding right now; try again when it is done",
				item.TitleName)
		}
	}
	for _, item := range q.items {
		if item.SourcePath == oldSource {
			item.SourcePath = newSource
			item.DestPath = newDest
			item.MovieTitle = movieTitle
			item.Artwork = artwork
		}
	}
	return q.persistence.Save(q.items)
}

// byPriority is the items in the order they are handed out: the films in
// their queue order, then the extras, so a film never waits for an extra.
// The caller holds the lock.
func (q *Queue) byPriority() []*QueueItem {
	ordered := make([]*QueueItem, 0, len(q.items))
	for _, extra := range []bool{false, true} {
		for _, item := range q.items {
			if item.Extra == extra {
				ordered = append(ordered, item)
			}
		}
	}
	return ordered
}

// RelocateExtras points the queue items of the extras of movie oldMovie at
// its renamed folder (oldDir to newDir in their raw and encode paths, and
// the movie, its title and artwork). It refuses while one of them is
// encoding, since HandBrake has its files open.
func (q *Queue) RelocateExtras(oldMovie, newMovie, oldDir, newDir, movieTitle,
	artwork string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, item := range q.items {
		if item.Extra && item.Movie == oldMovie && item.Status == StatusEncoding {
			return fmt.Errorf("%s is encoding right now; try again when it is done",
				item.TitleName)
		}
	}
	for _, item := range q.items {
		if !item.Extra || item.Movie != oldMovie {
			continue
		}
		item.Movie = newMovie
		item.SourcePath = newDir + strings.TrimPrefix(item.SourcePath, oldDir)
		item.DestPath = newDir + strings.TrimPrefix(item.DestPath, oldDir)
		item.MovieTitle = movieTitle
		item.Artwork = artwork
	}
	return q.persistence.Save(q.items)
}

// ExtrasPending reports whether an extra of the movie is still to be
// encoded: waiting, encoding or paused (failed and finished ones are not).
func (q *Queue) ExtrasPending(movie string) bool {
	q.mu.RLock()
	defer q.mu.RUnlock()
	for _, item := range q.items {
		if item.Extra && item.Movie == movie &&
			item.Status != StatusComplete && item.Status != StatusFailed {
			return true
		}
	}
	return false
}

// ExtraEncoding reports whether an extra of the movie is encoding.
func (q *Queue) ExtraEncoding(movie string) bool {
	q.mu.RLock()
	defer q.mu.RUnlock()
	for _, item := range q.items {
		if item.Extra && item.Movie == movie && item.Status == StatusEncoding {
			return true
		}
	}
	return false
}

// RemoveExtras drops the queue items of the movie's extras, finished ones
// too (their files go with the movie's folder). It refuses while one is
// encoding.
func (q *Queue) RemoveExtras(movie string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	kept := make([]*QueueItem, 0, len(q.items))
	for _, item := range q.items {
		if !item.Extra || item.Movie != movie {
			kept = append(kept, item)
		} else if item.Status == StatusEncoding {
			return fmt.Errorf("%s is encoding right now; stop it first", item.TitleName)
		}
	}
	q.items = kept
	return q.persistence.Save(q.items)
}

// IsEncoding reports whether an item made from sourcePath is encoding.
func (q *Queue) IsEncoding(sourcePath string) bool {
	q.mu.RLock()
	defer q.mu.RUnlock()
	for _, item := range q.items {
		if item.SourcePath == sourcePath && item.Status == StatusEncoding {
			return true
		}
	}
	return false
}

// HasActiveSource reports whether a queued, encoding or paused item has
// this source. Finished and failed items do not count, so a movie whose
// encode was deleted or failed can be queued again.
func (q *Queue) HasActiveSource(sourcePath string) bool {
	q.mu.RLock()
	defer q.mu.RUnlock()
	for _, item := range q.items {
		if item.SourcePath == sourcePath &&
			item.Status != StatusComplete && item.Status != StatusFailed {
			return true
		}
	}
	return false
}

// HasSourcePath checks if an item with the given source path already exists in the queue
func (q *Queue) HasSourcePath(sourcePath string) bool {
	q.mu.RLock()
	defer q.mu.RUnlock()

	for _, item := range q.items {
		if item.SourcePath == sourcePath {
			return true
		}
	}
	return false
}

// SetAnalysisStep records what the inspection of an item is doing. It is
// shown on the card only, so it is not saved to disk.
// progress is how much of the detection is done (0 to 100); it reports
// whether the step changed.
func (q *Queue) SetAnalysisStep(id, step string, progress float64) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, item := range q.items {
		if item.ID == id {
			changed := item.AnalysisStep != step
			item.AnalysisStep = step
			item.Progress = progress
			return changed
		}
	}
	return false
}

// SetProfile stores the settings a worker detected for an item it holds
// and lets the item be claimed for encoding.
func (q *Queue) SetProfile(id, worker string, s *profile.Settings) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	item := q.heldBy(id, worker)
	if item == nil || !item.Analyzing {
		return ErrNotYours
	}
	item.Settings = s
	item.Analyzing = false
	item.Progress = 0
	item.AnalysisStep = ""
	item.clearWorker()
	if s != nil {
		item.PresetLabel = s.Class
	}
	return q.persistence.Save(q.items)
}

// GetNext returns the next queued item, or nil if none available
func (q *Queue) GetNext() *QueueItem {
	return q.Claim("", "", 0)
}

// Claim hands the first queued item to an encoder and marks it encoding in
// one step, so two encoders never get the same item. worker is "" for this
// machine; a remote worker gets a lease it must renew with Heartbeat.
func (q *Queue) Claim(worker, workerName string, lease time.Duration) *QueueItem {
	return q.claim("", worker, workerName, lease)
}

// ClaimItem is Claim for one item only: a worker that already has the
// item's source (it detected its settings) encodes it next.
func (q *Queue) ClaimItem(id, worker, workerName string, lease time.Duration) *QueueItem {
	if id == "" {
		return nil
	}
	return q.claim(id, worker, workerName, lease)
}

func (q *Queue) claim(id, worker, workerName string, lease time.Duration) *QueueItem {
	q.mu.Lock()
	defer q.mu.Unlock()

	for _, item := range q.byPriority() {
		if item.Status != StatusQueued || item.Analyzing || item.Held ||
			id != "" && item.ID != id || item.Tuned && worker != "" {
			continue
		}
		now := time.Now()
		item.Status = StatusEncoding
		item.StartedAt = &now
		item.Progress = 0
		item.Error = ""
		item.Worker = worker
		item.WorkerName = workerName
		if worker != "" {
			until := now.Add(lease)
			item.LeaseUntil = &until
			item.Stage = "downloading"
		}
		q.persistence.Save(q.items)
		copied := *item
		return &copied
	}
	return nil
}

// ClaimAnalysis hands the first movie waiting for its settings to a
// worker (never ""), so two workers never inspect the same movie. A lease
// of 0 (this machine) never runs out.
func (q *Queue) ClaimAnalysis(worker, workerName string, lease time.Duration) *QueueItem {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, item := range q.byPriority() {
		if item.Status != StatusQueued || !item.Analyzing || item.Held ||
			item.Worker != "" {
			continue
		}
		item.Worker = worker
		item.WorkerName = workerName
		item.Progress = 0
		item.AnalysisStep = ""
		item.Stage = "detecting"
		if lease > 0 {
			until := time.Now().Add(lease)
			item.LeaseUntil = &until
			item.Stage = "downloading"
		}
		copied := *item
		return &copied
	}
	return nil
}

// Heartbeat renews a remote worker's lease on an item and records its
// progress. It returns ErrNotYours if the worker no longer holds the item.
func (q *Queue) Heartbeat(id, worker, stage string, progress float64,
	lease time.Duration) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	item := q.heldBy(id, worker)
	if item == nil {
		return ErrNotYours
	}
	until := time.Now().Add(lease)
	item.LeaseUntil = &until
	if stage != "" {
		item.Stage = stage
	}
	if progress >= 0 {
		item.Progress = progress
	}
	return nil
}

// Holds reports whether a remote worker still holds an item.
func (q *Queue) Holds(id, worker string) bool {
	q.mu.RLock()
	defer q.mu.RUnlock()
	return q.heldBy(id, worker) != nil
}

// FinishRemote ends a remote worker's item: complete when err is nil,
// failed otherwise.
func (q *Queue) FinishRemote(id, worker string, err error) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	item := q.heldBy(id, worker)
	if item == nil {
		return ErrNotYours
	}
	now := time.Now()
	item.CompletedAt = &now
	item.LeaseUntil = nil
	if err != nil {
		item.Status = StatusFailed
		item.Error = err.Error()
	} else {
		item.Status = StatusComplete
		item.Progress = 100
	}
	return q.persistence.Save(q.items)
}

// Release puts a remote worker's item back in the queue (the worker is
// shutting down or gave up before finishing).
func (q *Queue) Release(id, worker string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	item := q.heldBy(id, worker)
	if item == nil {
		return ErrNotYours
	}
	item.requeue()
	return q.persistence.Save(q.items)
}

// ReapExpired puts items whose remote worker stopped checking in back in
// the queue and returns them.
func (q *Queue) ReapExpired(now time.Time) []QueueItem {
	q.mu.Lock()
	defer q.mu.Unlock()
	var reaped []QueueItem
	for _, item := range q.items {
		if (item.Status == StatusEncoding || item.Analyzing) && item.Worker != "" &&
			item.LeaseUntil != nil && now.After(*item.LeaseUntil) {
			reaped = append(reaped, *item)
			item.requeue()
		}
	}
	if len(reaped) > 0 {
		q.persistence.Save(q.items)
	}
	return reaped
}

// Get returns a copy of an item.
func (q *Queue) Get(id string) (QueueItem, bool) {
	q.mu.RLock()
	defer q.mu.RUnlock()
	for _, item := range q.items {
		if item.ID == id {
			return *item, true
		}
	}
	return QueueItem{}, false
}

// heldBy returns the item if that worker (never "") is encoding it or
// detecting its settings. The caller holds q.mu.
func (q *Queue) heldBy(id, worker string) *QueueItem {
	for _, item := range q.items {
		if item.ID == id && (item.Status == StatusEncoding || item.Analyzing) &&
			worker != "" && item.Worker == worker {
			return item
		}
	}
	return nil
}

// RemoveFinished takes the finished items of source off the queue: once
// the raw rip is deleted or the movie sent away, the library is its
// record.
func (q *Queue) RemoveFinished(source string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	kept := q.items[:0:0]
	for _, item := range q.items {
		if item.SourcePath != source || item.Status != StatusComplete {
			kept = append(kept, item)
		}
	}
	q.items = kept
	return q.persistence.Save(q.items)
}

// Stop puts an encode the user stopped back in the queue, held so that no
// worker starts it again until the user releases it. A remote worker
// holding it learns on its next heartbeat that the job was taken back.
func (q *Queue) Stop(id string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, item := range q.items {
		if item.ID != id {
			continue
		}
		if item.Status != StatusEncoding && item.Status != StatusPaused {
			return errors.New("only a running encode can be stopped")
		}
		item.requeue()
		item.Held = true
		return q.persistence.Save(q.items)
	}
	return fmt.Errorf("no queue item %s", id)
}

// requeue makes item wait in the queue again from the start.
func (item *QueueItem) requeue() {
	item.Status = StatusQueued
	item.Progress = 0
	item.Error = ""
	item.StartedAt = nil
	item.CompletedAt = nil
	item.AnalysisStep = ""
	item.clearWorker()
}

func (item *QueueItem) clearWorker() {
	item.Worker = ""
	item.WorkerName = ""
	item.LeaseUntil = nil
	item.Stage = ""
}

// UpdateProgress updates the progress of an item
func (q *Queue) UpdateProgress(id string, progress float64) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	for _, item := range q.items {
		if item.ID == id {
			item.Progress = progress
			return q.persistence.Save(q.items)
		}
	}

	return nil
}

// SetStatus sets the status of an item
func (q *Queue) SetStatus(id string, status ItemStatus) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	for _, item := range q.items {
		if item.ID == id {
			item.Status = status

			now := time.Now()
			switch status {
			case StatusEncoding:
				item.StartedAt = &now
			case StatusComplete, StatusFailed:
				item.CompletedAt = &now
			}

			return q.persistence.Save(q.items)
		}
	}

	return nil
}

// Complete marks an item as complete
func (q *Queue) Complete(id string) error {
	return q.SetStatus(id, StatusComplete)
}

// Fail marks an item as failed
func (q *Queue) Fail(id string, err error) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	for _, item := range q.items {
		if item.ID == id {
			item.Status = StatusFailed
			item.Error = err.Error()
			now := time.Now()
			item.CompletedAt = &now
			return q.persistence.Save(q.items)
		}
	}

	return nil
}

// Pause pauses an encoding item
func (q *Queue) Pause(id string) error {
	return q.SetStatus(id, StatusPaused)
}

// Resume resumes a paused item
func (q *Queue) Resume(id string) error {
	return q.SetStatus(id, StatusQueued)
}

// GetAll returns all items (for UI display)
func (q *Queue) GetAll() []*QueueItem {
	q.mu.RLock()
	defer q.mu.RUnlock()

	// Return a copy
	items := make([]*QueueItem, len(q.items))
	copy(items, q.items)
	return items
}

// GetCurrent returns the currently encoding item, if any
func (q *Queue) GetCurrent() *QueueItem {
	q.mu.RLock()
	defer q.mu.RUnlock()

	for _, item := range q.items {
		// Remote workers' items are reported through their heartbeats.
		if item.Status == StatusEncoding && item.Worker == "" {
			return item
		}
	}

	return nil
}

// ClearCompleted removes completed and failed items from the queue
func (q *Queue) ClearCompleted() error {
	q.mu.Lock()
	defer q.mu.Unlock()

	filtered := make([]*QueueItem, 0)
	for _, item := range q.items {
		if item.Status != StatusComplete && item.Status != StatusFailed {
			filtered = append(filtered, item)
		}
	}

	q.items = filtered
	return q.persistence.Save(q.items)
}

// Requeue puts a running item back in the queue from the start (an
// encode that a restart could not follow).
func (q *Queue) Requeue(id string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, item := range q.items {
		if item.ID == id {
			item.requeue()
			return q.persistence.Save(q.items)
		}
	}
	return fmt.Errorf("no queue item %s", id)
}

// RetryFailed resets all failed and stuck encoding items to queued status for retry
func (q *Queue) RetryFailed() error {
	q.mu.Lock()
	defer q.mu.Unlock()

	for _, item := range q.items {
		// Reset failed items and stuck encoding items (from interrupted sessions)
		if item.Status == StatusFailed || item.Status == StatusEncoding {
			item.requeue()
		}
	}

	return q.persistence.Save(q.items)
}

// Retry puts a failed (or stopped) item back in the queue, keeping its
// place and its detected settings.
func (q *Queue) Retry(id string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, item := range q.items {
		if item.ID != id {
			continue
		}
		if item.Status != StatusFailed {
			return errors.New("only a failed or stopped encode can be retried")
		}
		item.requeue()
		return q.persistence.Save(q.items)
	}
	return fmt.Errorf("no queue item %s", id)
}

// Move puts a waiting item just before the item before, or last when
// before is "". Workers take detections and encodes in queue order, so
// this sets which movie is processed next.
func (q *Queue) Move(id, before string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	from := slices.IndexFunc(q.items, func(item *QueueItem) bool {
		return item.ID == id
	})
	if from < 0 {
		return fmt.Errorf("no queue item %s", id)
	}
	item := q.items[from]
	if item.Status != StatusQueued || item.Worker != "" {
		return errors.New("only a movie waiting to be processed can be moved")
	}
	items := slices.Delete(slices.Clone(q.items), from, from+1)
	to := len(items)
	if before != "" {
		to = slices.IndexFunc(items, func(other *QueueItem) bool {
			return other.ID == before
		})
		if to < 0 {
			return fmt.Errorf("no queue item %s", before)
		}
	}
	q.items = slices.Insert(items, to, item)
	return q.persistence.Save(q.items)
}

// Remove removes an item from the queue by ID
func (q *Queue) Remove(id string) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	filtered := make([]*QueueItem, 0)
	for _, item := range q.items {
		if item.ID != id {
			filtered = append(filtered, item)
		}
	}

	q.items = filtered
	return q.persistence.Save(q.items)
}

// SetHeld holds a waiting item back from processing, or releases it. An
// item a worker is detecting or encoding cannot be held.
func (q *Queue) SetHeld(id string, held bool) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, item := range q.items {
		if item.ID != id {
			continue
		}
		if item.Status != StatusQueued {
			return errors.New("only a movie waiting to be processed can be held")
		}
		if held && item.Worker != "" {
			return ErrBusy
		}
		item.Held = held
		return q.persistence.Save(q.items)
	}
	return fmt.Errorf("no queue item %s", id)
}
