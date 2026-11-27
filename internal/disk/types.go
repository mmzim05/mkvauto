package disk

import (
	"strings"
)

type DiscType int

const (
	DiscTypeDVD DiscType = iota
	DiscTypeBluRay
	DiscTypeUHD4K
)

func (dt DiscType) String() string {
	switch dt {
	case DiscTypeDVD:
		return "DVD"
	case DiscTypeBluRay:
		return "Blu-ray"
	case DiscTypeUHD4K:
		return "4K UHD"
	default:
		return "Unknown"
	}
}

type DetectedDisc struct {
	Device   string
	Name     string
	DiscType DiscType
	// Removed reports that the disc left the drive (tray opened or empty)
	// rather than an insertion.
	Removed bool
}

// DiscSelection is the user's per-disc answer: transcode?, and which preset to use.
type DiscSelection struct {
	Type       DiscType
	Transcode  bool   // false = rip only, do not add to encoding queue
	PresetFile string // preset filename chosen by the user (empty = use disc-type default)
}

// DetectDiscTypeFromInfo determines the disc type from MakeMKV scan output.
// Note: when the user manually selects a disc type this function is not used.
func DetectDiscTypeFromInfo(info string) DiscType {
	infoLower := strings.ToLower(info)
	if strings.Contains(infoLower, "uhd") || strings.Contains(infoLower, "4k") {
		return DiscTypeUHD4K
	}
	if strings.Contains(infoLower, "blu-ray") || strings.Contains(infoLower, "bd") {
		return DiscTypeBluRay
	}
	return DiscTypeDVD
}

// ParseDiscName extracts a clean disc name from MakeMKV info
func ParseDiscName(info string) string {
	// This will be implemented based on MakeMKV output format
	// For now, return a placeholder
	lines := strings.Split(info, "\n")
	for _, line := range lines {
		if strings.HasPrefix(line, "CINFO:2,0,\"") {
			// Extract disc name from MakeMKV output
			// Format: CINFO:2,0,"Disc Name"
			start := strings.Index(line, "\"")
			end := strings.LastIndex(line, "\"")
			if start != -1 && end != -1 && start < end {
				return line[start+1 : end]
			}
		}
	}
	return "Unknown_Disc"
}

// SanitizeFilename removes or replaces characters that are problematic in filenames
func SanitizeFilename(name string) string {
	// Replace problematic characters
	replacer := strings.NewReplacer(
		"/", "_",
		"\\", "_",
		":", "_",
		"*", "_",
		"?", "_",
		"\"", "_",
		"<", "_",
		">", "_",
		"|", "_",
		" ", "_",
	)
	sanitized := replacer.Replace(name)

	// Remove any leading/trailing underscores or dots
	sanitized = strings.Trim(sanitized, "_.")

	if sanitized == "" {
		return "Unnamed_Disc"
	}

	return sanitized
}
