package makemkv

import (
	"strconv"
	"strings"
	"time"
)

type Title struct {
	ID             int
	Duration       time.Duration
	Name           string
	Size           int64    // Size in bytes
	Chapters       int
	SourceFileName string   // e.g. "00800.mpls" — used for tiebreaking
	AudioLangs     []string // ISO 639-2 language codes of audio tracks in stream order, e.g. ["eng","spa"]
}

type ScanResult struct {
	Titles   []Title
	DiscName string
	DiscType string // "DVD" or "Blu-ray"
}

// streamInfo holds per-stream metadata collected while parsing SINFO lines.
type streamInfo struct {
	stype string // e.g. "Video", "Audio", "Subtitles"
	lang  string // ISO 639-2 code, e.g. "eng"
}

// ParseInfo parses the output of 'makemkvcon info disc:0'
func ParseInfo(output string) (*ScanResult, error) {
	result := &ScanResult{
		Titles: []Title{},
	}

	lines := strings.Split(output, "\n")
	titleMap := make(map[int]*Title)
	// streamMap[titleID][streamID]
	streamMap := make(map[int]map[int]*streamInfo)

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		// Parse disc info
		// CINFO:2,0,"Disc Name"
		if strings.HasPrefix(line, "CINFO:2,0,\"") {
			result.DiscName = extractQuotedValue(line)
		}

		// Detect disc type
		if strings.Contains(strings.ToLower(line), "blu-ray") || strings.Contains(strings.ToLower(line), "bd-rom") {
			result.DiscType = "Blu-ray"
		} else if strings.Contains(strings.ToLower(line), "dvd") {
			if result.DiscType == "" {
				result.DiscType = "DVD"
			}
		}

		// Parse title info
		// TINFO:titleID,attributeID,source,"value"
		if strings.HasPrefix(line, "TINFO:") {
			parseTitleInfo(line, titleMap)
		}

		// Parse stream info
		// SINFO:titleID,streamID,attributeID,source,"value"
		if strings.HasPrefix(line, "SINFO:") {
			parseStreamInfo(line, streamMap)
		}
	}

	// Attach audio languages to each title in stream-ID order.
	for titleID, streams := range streamMap {
		t := titleMap[titleID]
		if t == nil {
			continue
		}
		maxID := 0
		for id := range streams {
			if id > maxID {
				maxID = id
			}
		}
		for id := 0; id <= maxID; id++ {
			s, ok := streams[id]
			if !ok {
				continue
			}
			if strings.EqualFold(s.stype, "audio") && s.lang != "" {
				t.AudioLangs = append(t.AudioLangs, s.lang)
			}
		}
	}

	// If disc type still not determined, default to DVD
	if result.DiscType == "" {
		result.DiscType = "DVD"
	}

	// Convert map to slice
	for _, title := range titleMap {
		if title.Duration > 0 { // Only include titles with valid duration
			result.Titles = append(result.Titles, *title)
		}
	}

	return result, nil
}

// parseTitleInfo parses TINFO lines
func parseTitleInfo(line string, titleMap map[int]*Title) {
	// Format: TINFO:titleID,attributeID,source,"value"
	parts := strings.SplitN(line[6:], ",", 4) // Skip "TINFO:"
	if len(parts) < 4 {
		return
	}

	titleID, err := strconv.Atoi(parts[0])
	if err != nil {
		return
	}

	attributeID, err := strconv.Atoi(parts[1])
	if err != nil {
		return
	}

	value := extractQuotedValue(parts[3])

	// Initialize title if not exists
	if titleMap[titleID] == nil {
		titleMap[titleID] = &Title{ID: titleID}
	}

	title := titleMap[titleID]

	switch attributeID {
	case 2: // Title name
		title.Name = value
	case 9: // Duration (H:MM:SS)
		title.Duration = parseDuration(value)
	case 11: // Size in bytes (raw integer; attribute 10 is human-readable "44.9 GB")
		size, _ := strconv.ParseInt(value, 10, 64)
		title.Size = size
	case 8: // Chapter count
		chapters, _ := strconv.Atoi(value)
		title.Chapters = chapters
	case 16: // Source playlist file (e.g. "00802.mpls"; attribute 27 is the output filename)
		title.SourceFileName = value
	}
}

// parseStreamInfo parses SINFO lines into streamMap.
// Format: SINFO:titleID,streamID,attributeID,source,"value"
// Attribute 1  = stream type name ("Video", "Audio", "Subtitles")
// Attribute 21 = ISO 639-2 language code (e.g. "eng", "spa")
func parseStreamInfo(line string, streamMap map[int]map[int]*streamInfo) {
	parts := strings.SplitN(line[6:], ",", 5) // Skip "SINFO:"
	if len(parts) < 5 {
		return
	}
	titleID, err := strconv.Atoi(parts[0])
	if err != nil {
		return
	}
	streamID, err := strconv.Atoi(parts[1])
	if err != nil {
		return
	}
	attrID, err := strconv.Atoi(parts[2])
	if err != nil {
		return
	}
	value := extractQuotedValue(parts[4])

	if streamMap[titleID] == nil {
		streamMap[titleID] = make(map[int]*streamInfo)
	}
	if streamMap[titleID][streamID] == nil {
		streamMap[titleID][streamID] = &streamInfo{}
	}
	s := streamMap[titleID][streamID]
	switch attrID {
	case 1: // stream type name ("Video", "Audio", "Subtitles")
		s.stype = value
	case 3: // ISO 639-2 language code (e.g. "eng", "spa")
		s.lang = value
	}
}

// extractQuotedValue extracts value from quoted string
func extractQuotedValue(s string) string {
	start := strings.Index(s, "\"")
	end := strings.LastIndex(s, "\"")
	if start != -1 && end != -1 && start < end {
		return s[start+1 : end]
	}
	return ""
}

// parseDuration parses duration string like "1:45:32" to time.Duration
func parseDuration(s string) time.Duration {
	// Format: "H:MM:SS"
	parts := strings.Split(s, ":")
	if len(parts) != 3 {
		return 0
	}

	hours, _ := strconv.Atoi(parts[0])
	minutes, _ := strconv.Atoi(parts[1])
	seconds, _ := strconv.Atoi(parts[2])

	return time.Duration(hours)*time.Hour +
		time.Duration(minutes)*time.Minute +
		time.Duration(seconds)*time.Second
}

// ParseProgress parses progress output
// PRGV:current,total,max
func ParseProgress(line string) (current, total, max int, ok bool) {
	if !strings.HasPrefix(line, "PRGV:") {
		return 0, 0, 0, false
	}

	parts := strings.Split(line[5:], ",")
	if len(parts) < 3 {
		return 0, 0, 0, false
	}

	current, err1 := strconv.Atoi(parts[0])
	total, err2 := strconv.Atoi(parts[1])
	max, err3 := strconv.Atoi(parts[2])

	if err1 != nil || err2 != nil || err3 != nil {
		return 0, 0, 0, false
	}

	return current, total, max, true
}

// CalculatePercentage calculates percentage from progress values
func CalculatePercentage(current, total, max int) float64 {
	if max == 0 {
		return 0
	}
	return float64(current) / float64(max) * 100.0
}

// ParseStatusMessage parses PRGC/PRGT status messages
// Format: PRGC:code,id,"status message" or PRGT:code,id,"status message"
func ParseStatusMessage(line string) (status string, ok bool) {
	if !strings.HasPrefix(line, "PRGC:") && !strings.HasPrefix(line, "PRGT:") {
		return "", false
	}

	// Extract the quoted status message
	status = extractQuotedValue(line)
	if status == "" {
		return "", false
	}

	return status, true
}
