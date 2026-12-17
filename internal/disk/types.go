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

// String is the disc type's name.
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
