package profile

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// QualityFile is a movie's saved quality data, beside its report.
const QualityFile = ".mkvauto-quality.json"

// QualityThumbs is the folder in a movie's folder that holds the pictures
// of its worst sections (raw and encode side by side).
const QualityThumbs = ".mkvauto-quality"

// qualityVersion is the layout of QualityFile; a file of a newer version
// is not read.
const qualityVersion = 1

// BucketSeconds is how long a stretch of the film a bitrate point covers.
const BucketSeconds = 30

// Spot is a place of the film the settings selector worked on: the busiest
// places it trial-encodes for detail ("busy") and the places it measures
// and trial-encodes the grain on ("grain"). Settings keep them so the
// quality check later measures the same places.
type Spot struct {
	At   float64 `json:"at"`
	Kind string  `json:"kind"`
	// Weight is the share of the film (0 to 1) a trial clip stands for;
	// Kind is then its difficulty: easy, typical or hard.
	Weight float64 `json:"weight,omitempty"`
}

// Quality is what the check of an encode against its raw found, saved as
// JSON for the page's charts. It covers the short sections the selector
// used, never the whole film.
type Quality struct {
	Version  int       `json:"version"`
	Measured time.Time `json:"measured"`
	Duration float64   `json:"duration"`
	// Raw and Encoded are the two files' sizes and where they go.
	Raw     MediaSize `json:"raw"`
	Encoded MediaSize `json:"encoded"`
	// Sections are the measured places, in film order.
	Sections []Section `json:"sections"`
}

// MediaSize is a file's size and its parts, from the container.
type MediaSize struct {
	Bytes   int64        `json:"bytes"`
	Streams []StreamSize `json:"streams"`
	// Bitrate is the video's kilobits a second in each BucketSeconds of
	// the film, from the packet sizes.
	Bitrate []float64 `json:"bitrate"`
}

// StreamSize is the bytes one stream takes.
type StreamSize struct {
	Index    int    `json:"index"`
	Type     string `json:"type"`
	Codec    string `json:"codec"`
	Language string `json:"language,omitempty"`
	Bytes    int64  `json:"bytes"`
}

// Section is one measured place: Seconds long from At. The picture scores
// compare the encode with the raw frame by frame (libvmaf): VMAF mean and
// worst frame, PSNR of the luma in dB, SSIM; Detail is the detail score
// of the report (1 = identical once the grain is smoothed away); the
// grain fields are the fine and coarse grain of the raw and of the encode
// where the section has a dark plain area to measure it in.
type Section struct {
	At      float64 `json:"at"`
	Seconds float64 `json:"seconds"`
	Kind    string  `json:"kind"`

	VMAF    float64 `json:"vmaf"`
	VMAFMin float64 `json:"vmaf_min"`
	PSNR    float64 `json:"psnr"`
	SSIM    float64 `json:"ssim"`
	// XPSNR is the extended perceptually weighted PSNR in dB (xpsnr.go).
	XPSNR float64 `json:"xpsnr,omitempty"`

	Detail    float64 `json:"detail,omitempty"`
	HasDetail bool    `json:"has_detail,omitempty"`

	HasGrain      bool    `json:"has_grain,omitempty"`
	RawFine       float64 `json:"raw_fine,omitempty"`
	EncodedFine   float64 `json:"encoded_fine,omitempty"`
	RawCoarse     float64 `json:"raw_coarse,omitempty"`
	EncodedCoarse float64 `json:"encoded_coarse,omitempty"`

	// Verdict is what the owner saw in the section (verdict.go), "" until
	// they say.
	Verdict string `json:"verdict,omitempty"`

	// Thumb is the picture of the section in QualityThumbs, kept for the
	// worst few.
	Thumb string `json:"thumb,omitempty"`
}

// LoadQuality reads the quality data in a movie folder. A movie checked
// before it was saved, or by a newer version, has none: (nil, nil).
func LoadQuality(dir string) (*Quality, error) {
	data, err := os.ReadFile(filepath.Join(dir, QualityFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var quality Quality
	if err := json.Unmarshal(data, &quality); err != nil {
		return nil, fmt.Errorf("read %s: %w", QualityFile, err)
	}
	if quality.Version != qualityVersion {
		return nil, nil
	}
	return &quality, nil
}

// SaveQuality writes the quality data into a movie folder.
func SaveQuality(dir string, quality *Quality) error {
	quality.Version = qualityVersion
	data, err := json.MarshalIndent(quality, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, QualityFile)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", QualityFile, err)
	}
	return os.Rename(tmp, path)
}

// sectionSpots are the places to measure: the ones the settings kept, else
// the ones of the last check, else reportSpots evenly spread places. At
// most maxSections, kept apart from each other.
func sectionSpots(settings *Settings, previous *Quality, duration float64) []Spot {
	var spots []Spot
	switch {
	case settings != nil && len(settings.Spots) > 0:
		spots = append(spots, settings.Spots...)
	case previous != nil && len(previous.Sections) > 0:
		for _, section := range previous.Sections {
			spots = append(spots, Spot{At: section.At, Kind: section.Kind})
		}
	default:
		for index := range reportSpots {
			at := duration * (0.05 + 0.85*(float64(index)+0.5)/reportSpots)
			spots = append(spots, Spot{At: at, Kind: "spread"})
		}
	}
	return thinSpots(spots, duration)
}

// maxSections bounds how many places a check measures.
const maxSections = 16

// thinSpots drops places that would be measured twice (closer than the
// section's length), keeps at most maxSections and puts them in film
// order. A place the film is too short for is dropped; with more than
// maxSections, every few are kept so the whole film stays covered.
func thinSpots(spots []Spot, duration float64) []Spot {
	sort.SliceStable(spots, func(i, j int) bool { return spots[i].At < spots[j].At })
	var kept []Spot
	for _, spot := range spots {
		if spot.At < 0 || spot.At+sampleSeconds > duration {
			continue
		}
		if n := len(kept); n > 0 && spot.At-kept[n-1].At < sampleSeconds {
			continue
		}
		kept = append(kept, spot)
	}
	if len(kept) > maxSections {
		// Every few, so the whole film stays covered.
		thinned := make([]Spot, 0, maxSections)
		for i := range maxSections {
			thinned = append(thinned, kept[i*len(kept)/maxSections])
		}
		kept = thinned
	}
	return kept
}
