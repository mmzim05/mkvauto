package profile

import (
	"bufio"
	"encoding/json"
	"os"
	"sort"
	"sync"
	"time"
)

// The size predicted from the trial clips (difficulty.go) is checked against
// the real encode, and the error is kept per film category (the first of
// categoriesOf, else "other"). The next film of that category has its
// prediction, and the size goal the CRF search aims for, corrected by the
// median error of the last calibrationWindow films. Less than
// calibrationMin films of a category change nothing.
const (
	calibrationWindow = 10
	calibrationMin    = 3
	// calibrationClamp bounds the factor, so one odd film never moves a
	// prediction by more than half again.
	calibrationLow, calibrationHigh = 0.67, 1.5
)

// SizeRecord is one finished film: the size the clips predicted (before any
// correction) and the size the encode has.
type SizeRecord struct {
	Category  string  `json:"category"`
	Predicted int64   `json:"predicted"`
	Actual    int64   `json:"actual"`
	Ratio     float64 `json:"ratio"` // actual / predicted
	Date      string  `json:"date"`
}

var (
	calibrationMu   sync.Mutex
	calibrationFile string
)

// SetCalibrationFile says where the records are kept (a JSON lines file).
func SetCalibrationFile(path string) {
	calibrationMu.Lock()
	calibrationFile = path
	calibrationMu.Unlock()
}

// SizeCategory is the category a film's prediction error is kept under.
func SizeCategory(class string) string {
	if c := categoriesOf(class); len(c) > 0 {
		return c[0]
	}
	return "other"
}

// RecordSize keeps how far a prediction was from the real size. A record
// with no prediction or no encode is ignored.
func RecordSize(class string, predicted, actual int64) error {
	if predicted <= 0 || actual <= 0 {
		return nil
	}
	calibrationMu.Lock()
	defer calibrationMu.Unlock()
	if calibrationFile == "" {
		return nil
	}
	data, err := json.Marshal(SizeRecord{Category: SizeCategory(class),
		Predicted: predicted, Actual: actual,
		Ratio: float64(actual) / float64(predicted),
		Date:  time.Now().Format("2006-01-02")})
	if err != nil {
		return err
	}
	file, err := os.OpenFile(calibrationFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = file.Write(append(data, '\n'))
	return err
}

// SizeFactor is what a prediction for a film of class is multiplied by: the
// median error of the last calibrationWindow films of its category, 1 when
// there are fewer than calibrationMin. It also says how many films it rests on.
func SizeFactor(class string) (factor float64, films int) {
	calibrationMu.Lock()
	defer calibrationMu.Unlock()
	if calibrationFile == "" {
		return 1, 0
	}
	file, err := os.Open(calibrationFile)
	if err != nil {
		return 1, 0
	}
	defer file.Close()
	category := SizeCategory(class)
	var ratios []float64
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var r SizeRecord
		if json.Unmarshal(scanner.Bytes(), &r) == nil && r.Category == category && r.Ratio > 0 {
			ratios = append(ratios, r.Ratio)
		}
	}
	if len(ratios) > calibrationWindow {
		ratios = ratios[len(ratios)-calibrationWindow:]
	}
	if len(ratios) < calibrationMin {
		return 1, len(ratios)
	}
	sort.Float64s(ratios)
	return min(max(median(ratios), calibrationLow), calibrationHigh), len(ratios)
}
