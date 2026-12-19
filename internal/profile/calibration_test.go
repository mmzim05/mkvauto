package profile

import (
	"math"
	"path/filepath"
	"testing"
)

func TestThePredictionIsCorrectedByTheMedianErrorOfItsCategory(t *testing.T) {
	SetCalibrationFile(filepath.Join(t.TempDir(), "cal.jsonl"))
	defer SetCalibrationFile("")
	grainy := "HD, live action, heavy grain"
	if f, n := SizeFactor(grainy); f != 1 || n != 0 {
		t.Fatalf("no films: factor %v from %d", f, n)
	}
	// Two films are too few to change anything.
	RecordSize(grainy, 100, 120)
	RecordSize(grainy, 100, 130)
	if f, n := SizeFactor(grainy); f != 1 || n != 2 {
		t.Errorf("two films: factor %v from %d, want 1", f, n)
	}
	RecordSize(grainy, 100, 110)
	if f, n := SizeFactor(grainy); math.Abs(f-1.2) > 1e-9 || n != 3 {
		t.Errorf("three films: factor %v from %d, want the median 1.2", f, n)
	}
	// Another category is not affected.
	if f, _ := SizeFactor("HD, animation"); f != 1 {
		t.Errorf("animation factor %v, want 1", f)
	}
}

func TestOneOddFilmCannotMoveThePredictionBeyondTheClamp(t *testing.T) {
	SetCalibrationFile(filepath.Join(t.TempDir(), "cal.jsonl"))
	defer SetCalibrationFile("")
	for range 3 {
		RecordSize("HD, animation", 100, 400)
	}
	if f, _ := SizeFactor("HD, animation"); f != calibrationHigh {
		t.Errorf("factor %v, want the clamp %v", f, calibrationHigh)
	}
}

func TestOnlyTheLastFilmsCount(t *testing.T) {
	SetCalibrationFile(filepath.Join(t.TempDir(), "cal.jsonl"))
	defer SetCalibrationFile("")
	for range calibrationWindow {
		RecordSize("HD, animation", 100, 150)
	}
	for range calibrationWindow {
		RecordSize("HD, animation", 100, 100)
	}
	if f, n := SizeFactor("HD, animation"); f != 1 || n != calibrationWindow {
		t.Errorf("factor %v from %d, want 1 from the last %d", f, n, calibrationWindow)
	}
}

func TestNoPredictionOrNoEncodeIsNotRecorded(t *testing.T) {
	SetCalibrationFile(filepath.Join(t.TempDir(), "cal.jsonl"))
	defer SetCalibrationFile("")
	RecordSize("HD, animation", 0, 100)
	RecordSize("HD, animation", 100, 0)
	if _, n := SizeFactor("HD, animation"); n != 0 {
		t.Errorf("%d records kept", n)
	}
}
