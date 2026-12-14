package rescue

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// ResultFile is where a finished recovery leaves its Result, in the work
// folder.
const ResultFile = "result.json"

// LoadPlan reads a plan file.
func LoadPlan(path string) (Plan, error) {
	var plan Plan
	if err := readJSON(path, &plan); err != nil {
		return Plan{}, err
	}
	return plan, nil
}

// SavePlan writes the plan file a recovery process is started with.
func SavePlan(path string, plan Plan) error { return writeJSON(path, plan) }

// SaveProgress writes what the running recovery reports, for the app.
func SaveProgress(path string, progress Progress) error {
	return writeJSON(path, progress)
}

// LoadProgress reads what SaveProgress wrote.
func LoadProgress(path string) (Progress, error) {
	var progress Progress
	err := readJSON(path, &progress)
	return progress, err
}

// SaveResult writes the finished recovery's result into its work folder.
func SaveResult(dir string, result *Result) error {
	return writeJSON(filepath.Join(dir, ResultFile), result)
}

// LoadResult reads the result a finished recovery left in dir.
func LoadResult(dir string) (*Result, error) {
	result := &Result{}
	if err := readJSON(filepath.Join(dir, ResultFile), result); err != nil {
		return nil, err
	}
	return result, nil
}

func readJSON(path string, into any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, into); err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	return nil
}

// writeJSON writes through a temporary file, so a reader never sees half
// of it.
func writeJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	temp := path + ".tmp"
	if err := os.WriteFile(temp, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := os.Rename(temp, path); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// Report file names, in a movie's folder.
const (
	ReportJSON = ".mkvauto-recovery.json"
	ReportText = ".mkvauto-recovery.txt"
)

// WriteReports leaves the recovery's result and its readable report in
// dir, the movie's folder.
func WriteReports(dir string, result *Result) error {
	if err := writeJSON(filepath.Join(dir, ReportJSON), result); err != nil {
		return err
	}
	path := filepath.Join(dir, ReportText)
	if err := os.WriteFile(path, []byte(result.Text()), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}
