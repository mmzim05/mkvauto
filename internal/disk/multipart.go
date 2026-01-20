package disk

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// MultiDiscInfo contains information about a multi-disc set
type MultiDiscInfo struct {
	BaseName    string // Movie name without disc number
	DiscNumber  int    // Current disc number (1, 2, etc.)
	TotalDiscs  int    // Total number of discs (set by user)
	IsMultiDisc bool   // Whether this appears to be a multi-disc set
}

// Common multi-disc patterns
var multiDiscPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)^(.+?)[\s_-]*[dD](\d+)$`),           // MOVIE_D1, MOVIE D2
	regexp.MustCompile(`(?i)^(.+?)[\s_-]*[dD]isc[\s_-]*(\d+)$`), // MOVIE_Disc_1, MOVIE Disc 2
	regexp.MustCompile(`(?i)^(.+?)[\s_-]*[pP]art[\s_-]*(\d+)$`), // MOVIE_Part_1, MOVIE Part 2
	regexp.MustCompile(`(?i)^(.+?)[\s_-]*[cC][dD](\d+)$`),       // MOVIE_CD1, MOVIE CD2
}

// DetectMultiDisc checks if a disc name suggests it's part of a multi-disc set
func DetectMultiDisc(discName string) *MultiDiscInfo {
	for _, pattern := range multiDiscPatterns {
		matches := pattern.FindStringSubmatch(discName)
		if len(matches) >= 3 {
			discNum, err := strconv.Atoi(matches[2])
			if err != nil {
				continue
			}
			return &MultiDiscInfo{
				BaseName:    strings.TrimSpace(matches[1]),
				DiscNumber:  discNum,
				IsMultiDisc: true,
			}
		}
	}

	return &MultiDiscInfo{
		BaseName:    discName,
		DiscNumber:  0,
		IsMultiDisc: false,
	}
}

// MultiDiscSet tracks a set of discs that need to be merged
type MultiDiscSet struct {
	BaseName   string            // Base movie name
	TotalDiscs int               // Expected number of discs
	RippedFiles map[int][]string // Map of disc number -> ripped file paths
}

// NewMultiDiscSet creates a new multi-disc set tracker
func NewMultiDiscSet(baseName string, totalDiscs int) *MultiDiscSet {
	return &MultiDiscSet{
		BaseName:    baseName,
		TotalDiscs:  totalDiscs,
		RippedFiles: make(map[int][]string),
	}
}

// AddRippedFile adds a ripped file for a specific disc number
func (m *MultiDiscSet) AddRippedFile(discNumber int, filePath string) {
	m.RippedFiles[discNumber] = append(m.RippedFiles[discNumber], filePath)
}

// IsComplete returns true if all discs have been ripped
func (m *MultiDiscSet) IsComplete() bool {
	for i := 1; i <= m.TotalDiscs; i++ {
		if len(m.RippedFiles[i]) == 0 {
			return false
		}
	}
	return true
}

// GetMissingDiscs returns a list of disc numbers that haven't been ripped yet
func (m *MultiDiscSet) GetMissingDiscs() []int {
	var missing []int
	for i := 1; i <= m.TotalDiscs; i++ {
		if len(m.RippedFiles[i]) == 0 {
			missing = append(missing, i)
		}
	}
	return missing
}

// GetOrderedFiles returns all ripped files in disc order
func (m *MultiDiscSet) GetOrderedFiles() []string {
	var files []string
	for i := 1; i <= m.TotalDiscs; i++ {
		// Sort files within each disc by name
		discFiles := m.RippedFiles[i]
		sort.Strings(discFiles)
		files = append(files, discFiles...)
	}
	return files
}

// MergeMKVFiles merges multiple MKV files into one using mkvmerge
func MergeMKVFiles(inputFiles []string, outputPath string) error {
	if len(inputFiles) == 0 {
		return fmt.Errorf("no input files provided")
	}

	if len(inputFiles) == 1 {
		// Nothing to merge, just return
		return nil
	}

	// Build mkvmerge command: mkvmerge -o output.mkv file1.mkv + file2.mkv + ...
	args := []string{"-o", outputPath, inputFiles[0]}
	for _, file := range inputFiles[1:] {
		args = append(args, "+", file)
	}

	cmd := exec.Command("mkvmerge", args...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("mkvmerge failed: %w\nOutput: %s", err, string(output))
	}

	return nil
}

// GetMergedOutputPath returns the output path for a merged file
func GetMergedOutputPath(rawFolder, baseName string) string {
	return filepath.Join(rawFolder, SanitizeFilename(baseName)+"_merged.mkv")
}
