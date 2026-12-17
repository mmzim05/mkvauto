package makemkv

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Title struct {
	ID             int
	Duration       time.Duration
	Name           string
	Size           int64 // Size in bytes
	Chapters       int
	SourceFileName string   // e.g. "00800.mpls" — used for tiebreaking
	OutputFileName string   // file MakeMKV writes, e.g. "title_t05.mkv"
	AudioLangs     []string // ISO 639-2 language codes of audio tracks in stream order, e.g. ["eng","spa"]
}

type ScanResult struct {
	Titles   []Title
	DiscName string
	DiscType string // "DVD", "Blu-ray" or "UHD Blu-ray"
	// Messages are MakeMKV's MSG lines, in order. They explain why a scan
	// found no titles (e.g. an unknown AACS volume key).
	Messages []Message
}

// Message is one MakeMKV MSG line.
type Message struct {
	Code int
	Text string
}

// routineMessages are MSG codes MakeMKV prints on every run; they never
// explain a failure.
var routineMessages = map[int]bool{
	1005: true, // "MakeMKV vX started"
	1011: true, // "Using LibreDrive mode"
	3007: true, // "Using direct disc access mode"
	5050: true, // "Evaluation version, N days remaining"
	5085: true, // "Loaded content hash table"
}

// msgVolumeKeyUnknown is MakeMKV's "The volume key is unknown for this
// disc" message: it has no AACS key, so the disc cannot be decrypted.
const msgVolumeKeyUnknown = 3303

// NoTitlesError reports a scan that found no titles, with MakeMKV's reasons.
type NoTitlesError struct {
	Reasons []string
	// KeyUnknown is set when MakeMKV lacks the disc's decryption key, which
	// a KEYDB.cfg with that key fixes.
	KeyUnknown bool
}

func (e *NoTitlesError) Error() string {
	if len(e.Reasons) == 0 {
		return "MakeMKV found no titles on the disc"
	}
	return "MakeMKV found no titles: " + strings.Join(e.Reasons, "; ")
}

// noTitlesError returns the reasons MakeMKV gave for a scan without titles.
func (r *ScanResult) noTitlesError() *NoTitlesError {
	noTitles := &NoTitlesError{Reasons: []string{}}
	for _, msg := range r.Messages {
		if !routineMessages[msg.Code] {
			noTitles.Reasons = append(noTitles.Reasons, msg.Text)
		}
		if msg.Code == msgVolumeKeyUnknown {
			noTitles.KeyUnknown = true
		}
	}
	return noTitles
}

// streamInfo holds per-stream metadata collected while parsing SINFO lines.
type streamInfo struct {
	stype string // e.g. "Video", "Audio", "Subtitles"
	lang  string // ISO 639-2 code, e.g. "eng"
	size  string // video frame size, e.g. "3840x2160"
}

// ParseInfo parses the output of 'makemkvcon info disc:0'
func ParseInfo(output string) (*ScanResult, error) {
	result := &ScanResult{Titles: []Title{}}
	titleMap := make(map[int]*Title)
	// streamMap[titleID][streamID]
	streamMap := make(map[int]map[int]*streamInfo)

	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if msg, ok := ParseMessage(line); ok {
			result.Messages = append(result.Messages, msg)
			continue
		}
		// CINFO:2,0,"Disc Name"
		if strings.HasPrefix(line, "CINFO:2,0,\"") {
			result.DiscName = extractQuotedValue(line)
		}
		result.DiscType = discTypeOf(line, result.DiscType)
		// TINFO:titleID,attributeID,source,"value"
		if strings.HasPrefix(line, "TINFO:") {
			parseTitleInfo(line, titleMap)
		}
		// SINFO:titleID,streamID,attributeID,source,"value"
		if strings.HasPrefix(line, "SINFO:") {
			parseStreamInfo(line, streamMap)
		}
	}

	// MakeMKV reports UHD discs as plain Blu-ray; the 2160-line video
	// stream is what tells them apart.
	if result.DiscType == "Blu-ray" && hasUHDVideo(streamMap) {
		result.DiscType = "UHD Blu-ray"
	}
	// If disc type still not determined, default to DVD
	if result.DiscType == "" {
		result.DiscType = "DVD"
	}
	for titleID, streams := range streamMap {
		if title := titleMap[titleID]; title != nil {
			title.AudioLangs = audioLanguages(streams)
		}
	}
	for _, title := range titleMap {
		if title.Duration > 0 { // Only include titles with valid duration
			result.Titles = append(result.Titles, *title)
		}
	}
	sort.Slice(result.Titles, func(a, b int) bool {
		return result.Titles[a].ID < result.Titles[b].ID
	})
	return result, nil
}

// discTypeOf is the disc type after reading line: any mention of a
// Blu-ray makes it one, a mention of DVD only when nothing was seen yet.
func discTypeOf(line, current string) string {
	lower := strings.ToLower(line)
	switch {
	case strings.Contains(lower, "blu-ray") || strings.Contains(lower, "bd-rom"):
		return "Blu-ray"
	case strings.Contains(lower, "dvd") && current == "":
		return "DVD"
	}
	return current
}

// audioLanguages lists the languages of a title's audio streams in
// stream-ID order.
func audioLanguages(streams map[int]*streamInfo) []string {
	ids := make([]int, 0, len(streams))
	for id := range streams {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	var languages []string
	for _, id := range ids {
		if stream := streams[id]; strings.EqualFold(stream.stype, "audio") &&
			stream.lang != "" {
			languages = append(languages, stream.lang)
		}
	}
	return languages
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
	case 27: // Output file name MakeMKV will write (e.g. "title_t05.mkv")
		title.OutputFileName = value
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
	case 19: // video frame size (e.g. "1920x1080")
		s.size = value
	}
}

// hasUHDVideo reports whether any title has a video stream at least
// 2160 lines tall.
func hasUHDVideo(streamMap map[int]map[int]*streamInfo) bool {
	for _, streams := range streamMap {
		for _, s := range streams {
			if !strings.EqualFold(s.stype, "video") {
				continue
			}
			_, height, ok := strings.Cut(s.size, "x")
			if !ok {
				continue
			}
			if lines, err := strconv.Atoi(height); err == nil && lines >= 2160 {
				return true
			}
		}
	}
	return false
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

// ParseMessage parses a MakeMKV message line:
// MSG:code,flags,count,"text","format",args...
// The text may contain quotes escaped as \".
func ParseMessage(line string) (Message, bool) {
	if !strings.HasPrefix(line, "MSG:") {
		return Message{}, false
	}
	fields := strings.SplitN(line[4:], ",", 4)
	if len(fields) < 4 {
		return Message{}, false
	}
	code, err := strconv.Atoi(fields[0])
	if err != nil {
		return Message{}, false
	}
	quoted := fields[3]
	if !strings.HasPrefix(quoted, "\"") {
		return Message{}, false
	}
	var text strings.Builder
	for i := 1; i < len(quoted); i++ {
		switch ch := quoted[i]; {
		case ch == '\\' && i+1 < len(quoted):
			i++
			text.WriteByte(quoted[i])
		case ch == '"':
			return Message{Code: code, Text: text.String()}, true
		default:
			text.WriteByte(ch)
		}
	}
	return Message{}, false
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

// ripOutcome collects what MakeMKV says about a rip. makemkvcon exits 0 even
// when every title failed, so the messages are the only sign of a disc it
// could not read.
type ripOutcome struct {
	failed     int    // titles reported as failed (MSG 5004)
	readErrors int    // read errors reported at the end (MSG 2023)
	firstFile  string // file of the first read error (MSG 2003)
}

var (
	titlesFailedRe = regexp.MustCompile(`(\d+) titles? saved, (\d+) failed`)
	readErrorsRe   = regexp.MustCompile(`Encountered (\d+) errors of type 'Read Error'`)
	readingFileRe  = regexp.MustCompile(`occurred while reading '(/[^']*)'`)
)

// observe takes one makemkvcon output line.
func (o *ripOutcome) observe(line string) {
	msg, ok := ParseMessage(line)
	if !ok {
		return
	}
	switch msg.Code {
	case 5004:
		if m := titlesFailedRe.FindStringSubmatch(msg.Text); m != nil {
			o.failed, _ = strconv.Atoi(m[2])
		}
	case 2023:
		if m := readErrorsRe.FindStringSubmatch(msg.Text); m != nil {
			o.readErrors, _ = strconv.Atoi(m[1])
		}
	case 2003:
		if m := readingFileRe.FindStringSubmatch(msg.Text); m != nil && o.firstFile == "" {
			o.firstFile = m[1]
		}
	}
}

// err is nil unless MakeMKV reported a failed title.
func (o *ripOutcome) err() error {
	if o.failed == 0 {
		return nil
	}
	if o.readErrors == 0 {
		return fmt.Errorf("MakeMKV could not save %d title(s)", o.failed)
	}
	return &ReadError{Count: o.readErrors, File: o.firstFile}
}

// ReadError means the drive could not read part of the disc. The disc may
// be recoverable with the rescue package.
type ReadError struct {
	// Count is the read errors MakeMKV reported; File the first file with one.
	Count int
	File  string
}

func (e *ReadError) Error() string {
	where := ""
	if e.File != "" {
		where = " (first in " + e.File + ")"
	}
	return fmt.Sprintf("the disc could not be read: %d read errors%s. "+
		"Clean the disc and try again; if it fails in the same place, it is damaged",
		e.Count, where)
}
