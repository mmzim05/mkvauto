package ui

// PresetEntry represents a HandBrake preset available for assignment.
type PresetEntry struct {
	Name      string `json:"name"`
	File      string `json:"file"`
	IsBuiltin bool   `json:"isBuiltin"`
}

// PresetData holds available preset lists returned to the frontend.
type PresetData struct {
	Custom  []PresetEntry `json:"custom"`
	Builtin []PresetEntry `json:"builtin"`
}

// ConfigInfo holds config fields exposed to the frontend.
type ConfigInfo struct {
	DriveCount       int      `json:"driveCount"`
	Drives           []string `json:"drives"`
	RawDir           string   `json:"rawDir"`
	EncodedDir       string   `json:"encodedDir"`
	SkipPrompt       bool     `json:"skipPrompt"`
	DefaultTranscode bool     `json:"defaultTranscode"`
}
