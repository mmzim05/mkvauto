package hub

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/wire"
)

// jobFor describes a queue item for a worker.
func (h *Hub) jobFor(item encode.QueueItem) (wire.Job, error) {
	info, err := os.Stat(item.SourcePath)
	if err != nil {
		return wire.Job{}, fmt.Errorf("source is gone: %w", err)
	}
	if item.Analyzing {
		hints := h.DetectHints(item)
		title := item.MovieTitle
		if title == "" {
			title = item.TitleName
		}
		return wire.Job{ID: item.ID, Kind: wire.JobDetect, Title: title,
			SourceName: filepath.Base(item.SourcePath), SourceSize: info.Size(),
			DiscType: item.DiscType, Hints: &hints}, nil
	}
	prof := h.Config().HandBrake.BluRay
	switch item.DiscType {
	case disk.DiscTypeDVD:
		prof = h.Config().HandBrake.DVD
	case disk.DiscTypeUHD4K:
		prof = h.Config().HandBrake.UHD4K
	}
	job := wire.Job{
		ID:         item.ID,
		Title:      item.MovieTitle,
		SourceName: filepath.Base(item.SourcePath),
		SourceSize: info.Size(),
		PresetFile: item.PresetFile,
		DiscType:   item.DiscType,
		OutputExt:  filepath.Ext(item.DestPath),
	}
	if job.Title == "" {
		job.Title = item.TitleName
	}
	if job.Title == "" {
		job.Title = job.SourceName
	}
	job.AudioLangs = prof.AudioLanguages
	job.SubLangs = prof.SubtitleLanguages
	if item.Settings != nil {
		job.Settings = item.Settings
		job.PresetFile = ""
	} else if job.PresetFile == "" {
		job.PresetFile = prof.PresetFile
		job.PresetName = prof.PresetName
	}
	// No preset file means a built-in HandBrake preset (or its default),
	// which every worker has too.
	if job.PresetFile != "" {
		if _, err := os.Stat(h.presetPath(job.PresetFile)); err != nil {
			return wire.Job{}, fmt.Errorf("preset %s is missing: %w", job.PresetFile, err)
		}
	}
	return job, nil
}

// presetPath resolves a preset file the way the local encoder does.
func (h *Hub) presetPath(file string) string {
	if h.Config().HandBrake.PresetsDir == "" {
		return file
	}
	return filepath.Join(h.Config().HandBrake.PresetsDir, file)
}
