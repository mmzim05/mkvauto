package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/library"
	"github.com/mmzim/mkvauto/internal/model"
	"github.com/mmzim/mkvauto/internal/tmdb"
)

// queueEncode adds a movie's raw rip to the encode queue; the encode is
// written next to it as "<name> - Encoded.mkv".
func (a *App) queueEncode(movie library.Movie, presetFile string) {
	auto := a.useAutoProfile(movie.DiscType, presetFile)
	item := &encode.QueueItem{
		ID:          uuid.New().String(),
		SourcePath:  movie.Path,
		DestPath:    a.lib().EncodedPath(movie.ID),
		DiscType:    movie.DiscType,
		DiscName:    movie.DiscName,
		TitleName:   movie.TitleName,
		PresetFile:  presetFile,
		PresetLabel: strings.TrimSuffix(presetFile, ".json"),
		Status:      encode.StatusQueued,
		CreatedAt:   time.Now(),
		Artwork:     movie.Artwork,
		MovieTitle:  movie.MovieTitle,
	}
	if auto {
		// The profile selector chooses the settings; the item waits until
		// the movie has been inspected.
		item.PresetFile, item.PresetLabel, item.Analyzing = "", "Auto", true
	}
	a.queue.Add(item)
	a.emit("queue:update", map[string]interface{}{})
}

// QueueFile queues any video file for encoding with profile-selected
// settings. The encode goes to outputDir as "<name> - Encoded.mkv"; the
// source is never changed. It is how loose files (clips, home videos) go
// through the same pipeline as ripped discs.
func (a *App) QueueFile(path, outputDir string) error {
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("cannot read %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a file", path)
	}
	if outputDir == "" {
		outputDir = filepath.Dir(path)
	}
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return err
	}
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	dest := filepath.Join(outputDir, name+" - Encoded.mkv")
	if _, err := os.Stat(dest); err == nil {
		return fmt.Errorf("%s already exists", dest)
	}
	if a.queue.HasActiveSource(path) {
		return fmt.Errorf("%s is already in the encode queue", filepath.Base(path))
	}
	item := &encode.QueueItem{
		ID:          uuid.New().String(),
		SourcePath:  path,
		DestPath:    dest,
		DiscType:    disk.DiscTypeBluRay,
		DiscName:    "File",
		TitleName:   name,
		PresetLabel: "Auto",
		Status:      encode.StatusQueued,
		Analyzing:   true,
		Clip:        true,
		CreatedAt:   time.Now(),
	}
	if err := a.queue.Add(item); err != nil {
		return err
	}
	a.emit("queue:update", map[string]interface{}{})
	return nil
}

// useAutoProfile reports whether a movie gets settings from the profile
// selector: when auto_profile is on, or when no preset is set for its disc
// type.
func (a *App) useAutoProfile(discType disk.DiscType, presetFile string) bool {
	if a.config.HandBrake.AutoProfile {
		return true
	}
	return presetFile == "" && a.profileFor(discType).PresetName == ""
}

// profileFor returns the HandBrake settings for a disc type.
func (a *App) profileFor(discType disk.DiscType) config.HandBrakeProfile {
	switch discType {
	case disk.DiscTypeDVD:
		return a.config.HandBrake.DVD
	case disk.DiscTypeUHD4K:
		return a.config.HandBrake.UHD4K
	default:
		return a.config.HandBrake.BluRay
	}
}

// presetFor returns the preset file set for a disc type ("" if none).
func (a *App) presetFor(discType disk.DiscType) string {
	return a.profileFor(discType).PresetFile
}

// EncodeRip queues a ripped movie for encoding with its disc type's preset.
func (a *App) EncodeRip(id string) error {
	movie, err := a.lib().Get(id)
	if err != nil {
		return err
	}
	if movie.EncodedPath != "" || movie.ArchivedTo != "" {
		return fmt.Errorf("%s is already encoded", movie.ID)
	}
	if a.queue.HasActiveSource(movie.Path) {
		return fmt.Errorf("%s is already in the encode queue", movie.ID)
	}
	a.queueEncode(movie, a.presetFor(movie.DiscType))
	a.emit("rips:update", map[string]interface{}{})
	return nil
}

// ArtworkOptions returns the covers and banners offered for a TMDB movie,
// for choosing artwork after a rip.
func (a *App) ArtworkOptions(movieID int) (map[string]interface{}, error) {
	client := a.tmdbClient
	if client == nil {
		return nil, fmt.Errorf("TMDB is not enabled")
	}
	movie, err := client.MovieByID(movieID)
	if err != nil {
		return nil, err
	}
	info, err := client.MovieInfoFor(movie)
	if err != nil {
		return nil, err
	}
	return map[string]interface{}{
		"title":     movieTitle(info.Title, info.Year),
		"posters":   artworkOptions(client, info.Posters, "w342"),
		"backdrops": artworkOptions(client, info.Backdrops, "w300"),
	}, nil
}

// resolveArtwork fetches a TMDB movie and turns the user's artwork choice
// into what to save: an offered TMDB image or an upload, else the top one.
func (a *App) resolveArtwork(client *tmdb.Client, movieID int,
	choice model.ArtworkChoice) (*tmdb.MovieInfo, tmdb.Artwork, tmdb.Artwork,
	error) {
	var none tmdb.Artwork
	movie, err := client.MovieByID(movieID)
	if err != nil {
		return nil, none, none, err
	}
	info, err := client.MovieInfoFor(movie)
	if err != nil {
		return nil, none, none, err
	}
	posters := artworkOptions(client, info.Posters, "w342")
	backdrops := artworkOptions(client, info.Backdrops, "w300")
	var defaultCover, defaultBackdrop tmdb.Artwork
	if len(posters) > 0 {
		defaultCover.Path = posters[0].Path
	}
	if len(backdrops) > 0 {
		defaultBackdrop.Path = backdrops[0].Path
	}
	cover, err := chosenArtwork(posters, choice.Poster, choice.PosterUpload,
		defaultCover)
	if err != nil {
		return nil, none, none, fmt.Errorf("cover: %w", err)
	}
	backdrop, err := chosenArtwork(backdrops, choice.Backdrop,
		choice.BackdropUpload, defaultBackdrop)
	if err != nil {
		return nil, none, none, fmt.Errorf("banner: %w", err)
	}
	return info, cover, backdrop, nil
}

// SetRipMovie names a ripped movie after a TMDB movie: its folder and files
// are renamed to "Title (Year) [tmdbid-N]", the chosen artwork is saved and
// its queue items follow the new paths.
func (a *App) SetRipMovie(id string, movieID int,
	choice model.ArtworkChoice) error {
	_, err := a.setRipMovie(id, movieID, choice)
	return err
}

// setRipMovie is SetRipMovie returning the movie's new folder name.
func (a *App) setRipMovie(id string, movieID int,
	choice model.ArtworkChoice) (library.Movie, error) {
	client := a.tmdbClient
	if client == nil {
		return library.Movie{}, fmt.Errorf("TMDB is not enabled")
	}
	a.renameMu.Lock()
	defer a.renameMu.Unlock()
	current, err := a.lib().Get(id)
	if errors.Is(err, fs.ErrNotExist) {
		return library.Movie{}, fmt.Errorf(
			"%s was renamed or removed meanwhile; edit it again from the list", id)
	}
	if err != nil {
		return library.Movie{}, err
	}
	if a.queue.IsEncoding(current.Path) {
		return library.Movie{}, fmt.Errorf(
			"%s is encoding right now; try again when it is done", current.ID)
	}
	info, cover, backdrop, err := a.resolveArtwork(client, movieID, choice)
	if err != nil {
		return library.Movie{}, err
	}

	meta := current.Info
	meta.MovieTitle = movieTitle(info.Title, info.Year)
	meta.TMDBID = info.ID
	renamed, err := a.lib().Rename(current.ID,
		library.FolderName(info.Title, info.Year, info.ID), meta)
	if err != nil {
		return library.Movie{}, err
	}
	if _, err := client.DownloadArtwork(info, a.lib().Dir(renamed.ID), cover,
		backdrop); err != nil {
		a.recordLog(fmt.Sprintf("Some artwork for %s failed: %v", renamed.ID, err))
	}
	renamed, err = a.lib().Get(renamed.ID)
	if err != nil {
		return library.Movie{}, err
	}
	if err := a.queue.Relocate(current.Path, renamed.Path,
		a.lib().EncodedPath(renamed.ID), meta.MovieTitle,
		renamed.Artwork); err != nil {
		return library.Movie{}, err
	}
	a.emit("rips:update", map[string]interface{}{})
	a.emit("queue:update", map[string]interface{}{})
	return renamed, nil
}

// moviesMissingEncodes lists library movies with no encode that are not
// queued yet.
func (a *App) moviesMissingEncodes() ([]library.Movie, error) {
	movies, err := a.lib().Movies()
	if err != nil {
		return nil, err
	}
	missing := []library.Movie{}
	for _, movie := range movies {
		if movie.EncodedPath == "" && movie.ArchivedTo == "" && movie.Path != "" &&
			!a.queue.HasSourcePath(movie.Path) {
			if _, err := os.Stat(movie.Path); err == nil {
				missing = append(missing, movie)
			}
		}
	}
	return missing, nil
}
