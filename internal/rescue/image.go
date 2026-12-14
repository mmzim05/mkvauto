package rescue

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// hashDirs hold the content hash tables, which MakeMKV checks every
// m2ts against; a segment can never match them.
var hashDirs = []string{"AACS", filepath.Join("AACS", "DUPLICATE")}

// retryStall ends a retry pass that has read nothing for this long.
const retryStall = "10m"

// ddrescue and 7z exit with 1 for "finished, with problems".
const problemsExit = 1

// captureKey lets MakeMKV start an encrypted backup of the disc and stops
// it once discatt.dat is written, the file that makes a later rip from the
// backup folder possible. The disc must be in the drive.
func (j *job) captureKey(ctx context.Context) error {
	key := filepath.Join(j.backup(), "discatt.dat")
	if _, err := os.Stat(key); err == nil {
		return nil
	}
	if err := os.MkdirAll(j.backup(), 0o755); err != nil {
		return fmt.Errorf("capture key: %w", err)
	}
	stop, cancel := context.WithCancel(ctx)
	defer cancel()
	go waitForFile(stop, key, cancel)
	_, runErr := j.runner.Run(stop, "makemkvcon", "-r", "backup",
		"dev:"+j.plan.Device, j.backup())
	if _, err := os.Stat(key); err != nil {
		return fmt.Errorf("capture key: MakeMKV wrote no discatt.dat: %w",
			errors.Join(err, runErr))
	}
	return nil
}

// waitForFile calls found once path exists, or returns when ctx ends.
func waitForFile(ctx context.Context, path string, found func()) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := os.Stat(path); err == nil {
				found()
				return
			}
		}
	}
}

// readDisc images the disc: the pass that skips what is hard to read
// first, so the good parts are safe before the drive struggles, then a
// retry of what is left for as long as the plan allows. It resumes from the
// map file, and reports the map's numbers while it runs.
func (j *job) readDisc(ctx context.Context) error {
	stopWatching := j.watchMap()
	defer stopWatching()
	started := time.Now()
	if err := j.ddrescue(ctx, "-n"); err != nil {
		return fmt.Errorf("read disc: %w", err)
	}
	j.result.Passes = append(j.result.Passes,
		Pass{Name: "first pass", Seconds: time.Since(started).Seconds()})
	if err := j.retryBadAreas(ctx); err != nil {
		return err
	}
	stopWatching()
	stats, err := j.readMap()
	if err != nil {
		return err
	}
	j.result.Disc = stats
	j.sample(stats)
	return nil
}

// ddrescue runs one pass of ddrescue; exit 1 is "finished, with problems".
func (j *job) ddrescue(ctx context.Context, mode ...string) error {
	args := append([]string{"-q"}, mode...)
	args = append(args, "-b2048", j.plan.Device, j.image(), j.mapPath())
	_, err := j.runner.Run(ctx, "ddrescue", args...)
	return tolerate(err, problemsExit)
}

// retryBadAreas reads what the first pass could not, again and again, for
// at most plan.RetrySeconds, and stops sooner when nothing was read for
// retryStall. Time running out is not a failure: the map holds what the
// retry got.
func (j *job) retryBadAreas(ctx context.Context) error {
	if j.plan.RetrySeconds <= 0 {
		return nil
	}
	stats, err := j.readMap()
	if err != nil {
		return err
	}
	if stats.Bad+stats.Pending == 0 {
		return nil
	}
	retryCtx, cancel := context.WithTimeout(ctx,
		time.Duration(j.plan.RetrySeconds)*time.Second)
	defer cancel()
	started := time.Now()
	err = j.ddrescue(retryCtx, "-d", "-r1", "-T", retryStall)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	j.result.Passes = append(j.result.Passes,
		Pass{Name: "retry", Seconds: time.Since(started).Seconds()})
	if err != nil && retryCtx.Err() == nil {
		j.result.Warnings = append(j.result.Warnings,
			fmt.Sprintf("the retry pass ended with an error: %v", err))
	}
	return nil
}

// mapInterval is how often the map file is read while ddrescue runs.
var mapInterval = 2 * time.Second

// maxSamples bounds the read history: past it, every other sample goes.
const maxSamples = 400

// watchMap reports the map file's numbers and records them as samples,
// until the function it returns is called (once more is harmless).
func (j *job) watchMap() func() {
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		ticker := time.NewTicker(mapInterval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if stats, err := j.readMap(); err == nil {
					j.progress(PhaseImage, stats.Rescued()/100, &stats)
					j.sample(stats)
				}
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() { close(done) })
		<-finished
	}
}

// sample records how much of the disc is read now.
func (j *job) sample(stats MapStats) {
	j.result.Samples = append(j.result.Samples, Sample{
		Seconds:  time.Since(j.started).Seconds(),
		Finished: stats.Finished,
	})
	if len(j.result.Samples) < maxSamples {
		return
	}
	kept := j.result.Samples[:0]
	for i, sample := range j.result.Samples {
		if i%2 == 0 {
			kept = append(kept, sample)
		}
	}
	j.result.Samples = kept
}

// readMap parses the map file as it is now.
func (j *job) readMap() (MapStats, error) {
	file, err := os.Open(j.mapPath())
	if err != nil {
		return MapStats{}, fmt.Errorf("read map: %w", err)
	}
	defer file.Close()
	return ParseMap(file)
}

// extract unpacks the disc's files from the image into the backup folder
// and moves the content hash tables aside.
func (j *job) extract(ctx context.Context) error {
	_, err := j.runner.Run(ctx, "7z", "x", "-y", "-o"+j.backup(),
		j.image(), "BDMV", "AACS", "CERTIFICATE")
	if err := tolerate(err, problemsExit); err != nil {
		return fmt.Errorf("extract the disc image: %w", err)
	}
	return j.moveHashTablesAside()
}

// moveHashTablesAside keeps the tables in hash-off, in the same folders.
func (j *job) moveHashTablesAside() error {
	for _, dir := range hashDirs {
		tables, err := filepath.Glob(filepath.Join(j.backup(), dir, "ContentHash*.tbl"))
		if err != nil {
			return fmt.Errorf("find hash tables: %w", err)
		}
		aside := filepath.Join(j.plan.Dir, "hash-off", dir)
		if len(tables) > 0 {
			if err := os.MkdirAll(aside, 0o755); err != nil {
				return fmt.Errorf("move hash tables: %w", err)
			}
		}
		for _, table := range tables {
			if err := os.Rename(table, filepath.Join(aside, filepath.Base(table))); err != nil {
				return fmt.Errorf("move hash table: %w", err)
			}
		}
	}
	return nil
}
