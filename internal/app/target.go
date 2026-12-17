package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/library"
	"github.com/mmzim/mkvauto/internal/logs"
	"github.com/mmzim/mkvauto/internal/model"
	"github.com/mmzim/mkvauto/internal/network"
	"github.com/mmzim/mkvauto/internal/tasks"
	"github.com/mmzim/mkvauto/internal/tmdb"
)

// TargetStatus is what the network storage card shows.
type TargetStatus struct {
	config.TargetConfig
	Online bool         `json:"online"`
	Error  string       `json:"error,omitempty"`
	Total  uint64       `json:"total"`
	Free   uint64       `json:"free"`
	Tasks  []tasks.Task `json:"tasks"`
}

// targetRoot is the local path of the target drive folder; a network
// address is mounted first (GVFS, network.Resolve).
func (a *App) targetRoot() (string, error) {
	dir := a.cfg().Target.Dir
	if dir == "" {
		return "", errors.New("no target drive is set")
	}
	if network.IsRemote(dir) {
		return network.Resolve(dir)
	}
	return dir, nil
}

func (a *App) target() (*library.Target, error) {
	root, err := a.targetRoot()
	if err != nil {
		return nil, err
	}
	var times library.ModTimes
	if dir := a.cfg().Target.Dir; network.IsRemote(dir) {
		times = func() (map[string]time.Time, error) { return network.ModTimes(dir) }
	}
	return library.NewTarget(root, a.targetIndex, times), nil
}

// GetArchiveStatus reports the network storage settings, its space and the
// movie tasks.
func (a *App) GetArchiveStatus() TargetStatus {
	status := TargetStatus{TargetConfig: a.cfg().Target, Tasks: a.tasks.List()}
	if status.Dir == "" {
		return status
	}
	root, err := a.targetRoot()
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

// UpdateTarget saves the network storage settings.
func (a *App) UpdateTarget(settings config.TargetConfig) error {
	settings.Dir = strings.TrimSpace(settings.Dir)
	// A new folder on a local drive is made, one level only: a missing
	// parent may be a drive that is not plugged in.
	if settings.Dir != "" && !network.IsRemote(settings.Dir) {
		err := os.Mkdir(settings.Dir, 0755)
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("create %s: %w", settings.Dir, err)
		}
	}
	if err := config.WriteTarget(a.configPath, settings); err != nil {
		return err
	}
	a.UpdateConfig(func(c *config.Config) { c.Target = settings })
	a.emitTarget()
	return nil
}

// SetTargetFolder sets the target drive folder, keeping the other
// settings.
func (a *App) SetTargetFolder(dir string) error {
	settings := a.cfg().Target
	settings.Dir = dir
	return a.UpdateTarget(settings)
}

// SetAutoSend turns sending each movie to the target drive once it is
// encoded on or off.
func (a *App) SetAutoSend(on bool) error {
	settings := a.cfg().Target
	settings.AutoSend = on
	return a.UpdateTarget(settings)
}

// SetOverwriteTarget turns sending over the same film already on the
// target drive without asking on or off.
func (a *App) SetOverwriteTarget(on bool) error {
	settings := a.cfg().Target
	settings.Overwrite = on
	return a.UpdateTarget(settings)
}

// SetDeleteRaw turns deleting each raw rip once its encode checks out on
// or off. It works with or without a target drive.
func (a *App) SetDeleteRaw(on bool) error {
	settings := a.cfg().Target
	settings.DeleteRaw = on
	return a.UpdateTarget(settings)
}

// GetArchive lists the movies on the network storage.
func (a *App) GetArchive() ([]library.TargetMovie, error) {
	target, err := a.target()
	if err != nil {
		return nil, err
	}
	movies, err := target.Movies()
	if err == nil {
		a.fillTargetArtwork(movies)
	}
	return movies, err
}

// GetArchive also starts fetching artwork for movies that have none.
// targetArt keeps that to one run at a time and each folder to one try
// per session, so a title TMDB does not know is not looked up again.
type targetArt struct {
	mu      sync.Mutex
	running bool
	tried   map[string]bool
}

// folderTitle reads "Title (Year)" from a movie folder name; a folder
// with " [tmdbid-N]" or other text after the year still reads. Folder
// names stand in ":" with "_", as in "Avengers_ Infinity War (2018)".
var folderTitle = regexp.MustCompile(`^(.+?)\s*\((\d{4})\)`)

// fillTargetArtwork saves TMDB artwork (cover, backdrop, logo) into each
// target drive movie folder that has none, found by the folder's title and
// year. Folders are never renamed: that stays the user's choice (Edit).
func (a *App) fillTargetArtwork(movies []library.TargetMovie) {
	client := a.tmdbClient
	if client == nil {
		return
	}
	art := &a.targetArt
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
		target, err := a.target()
		if err != nil {
			return
		}
		saved := 0
		for _, id := range todo {
			if err := a.targetArtwork(client, target, id); err != nil {
				a.recordLog(logs.Infof("", "No artwork for %s: %v", id, err))
				continue
			}
			saved++
		}
		a.recordLog(logs.Infof("", "Artwork saved for %d of %d target drive movies that had none", saved, len(todo)))
		if saved > 0 {
			a.emit("archive:changed", map[string]interface{}{})
		}
	}()
}

// targetArtwork finds the movie folder id on TMDB by its title and year
// and saves its top voted artwork there.
func (a *App) targetArtwork(client *tmdb.Client, target *library.Target, id string) error {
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
	_, err = client.DownloadArtwork(info, target.Dir(id), cover, backdrop)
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
	target, err := a.target()
	if err != nil {
		return err
	}
	a.renameMu.Lock()
	defer a.renameMu.Unlock()
	current, err := target.Get(id)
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
	renamed, err := target.Rename(current.ID,
		library.FolderName(info.Title, info.Year, info.ID), meta)
	if err != nil {
		return err
	}
	if _, err := client.DownloadArtwork(info, target.Dir(renamed.ID), cover,
		backdrop); err != nil {
		a.recordLog(logs.Errorf("", "Some artwork for %s failed: %v", renamed.ID, err))
	}
	a.emit("archive:changed", map[string]interface{}{})
	return nil
}

func (a *App) emitTarget() {
	a.emit("archive:update", a.GetArchiveStatus())
}
